package store

import (
	"log/slog"
	"maps"
	"time"

	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// writesTouchAnon reports whether any staged write targets an anonymous object
// (one that lives out-of-band in s.anonObjects). Commit uses it to keep an anon
// write off the decentralized fast path and onto the coarse exclusive path (anon
// has no COW slot). Every object in s.anonObjects has an id at or above
// AnonymousIdentityBase (AddAnonymous enforces it), so a write set with no such
// id answers false without a lock. Otherwise it takes store.mu.RLock for the
// membership scan and releases it (deferred) before the caller takes the coarse
// store.mu.Lock — the RWMutex is not upgradable, so the scan must complete and
// unlock first.
func (tx *StoreTxn) writesTouchAnon(writes *writeSet) bool {
	first := 0
	for first < len(writes.entries) && writes.entries[first].id < AnonymousIdentityBase {
		first++
	}
	if first == len(writes.entries) {
		return false
	}
	tx.store.mu.RLock()
	defer tx.store.mu.RUnlock()
	for i := first; i < len(writes.entries); i++ {
		if tx.store.anonObjects[writes.entries[i].id] != nil {
			return true
		}
	}
	return false
}

// CommitAndRenewCarryingReads is the boundary operation for a task slice that
// continues after it: the runtime's irreversible-effect boundary, taken while
// the runtime holds the escalation gate exclusively. It first validates every
// read recorded so far (a plain CommitAndRenew validates only when there are
// writes to publish), then publishes the staged writes and replaces the
// transaction with one at the current clock, so later reads cannot be served a
// version that a commit before the gate already superseded. The reads recorded
// so far stay on the renewed transaction (those on objects this commit itself
// republished at the versions it just gave them), so the slice's final commit
// still validates everything the slice read. Keyed map reads are validated per
// entry and carried per entry, re-based to the map the boundary published
// (boundaryMapKeys). A validation loss returns E_INVARG with ValidationFailed()
// set and leaves this transaction intact.
// An external epoch is carried only when the caller has no exclusive grant.
func (tx *StoreTxn) CommitAndRenewCarryingReads() (next *StoreTxn, publishedWrites bool, errCode types.ErrorCode) {
	if tx == nil || tx.store == nil {
		return tx, false, types.E_INVARG
	}
	if tx.direct {
		return tx, false, types.E_NONE
	}
	if tx.terminalErr != types.E_NONE {
		return tx, false, tx.terminalErr
	}
	mapKeys := tx.boundaryMapKeys()
	if errCode := tx.validateReads(); errCode != types.E_NONE {
		tx.lostValidation()
		return tx, false, errCode
	}
	// Preserve memoized ancestry dependencies as ordinary scan marks before
	// renewal drops the memo and before any coarse mutation changes its clock.
	tx.materializeMemoMarks()

	footprint := tx.writesByObject()
	scalarReads := make(map[types.ObjID]uint64, len(tx.scalarReads))
	for id, version := range tx.scalarReads {
		scalarReads[id] = version
	}
	relationshipReads := make(map[types.ObjID]uint64, len(tx.relationshipReads))
	for id, version := range tx.relationshipReads {
		relationshipReads[id] = version
	}
	childrenReads := maps.Clone(tx.childrenReads)
	locationReads := maps.Clone(tx.locationReads)
	propertyReads := make(map[propertyReadKey]uint64, len(tx.propertyReads))
	for key, version := range tx.propertyReads {
		propertyReads[key] = version
	}
	propertyScans := make(map[types.ObjID]uint64, len(tx.propertyScans))
	for id, version := range tx.propertyScans {
		propertyScans[id] = version
	}
	propertyShapeScans := make(map[types.ObjID]uint64, len(tx.propertyShapeScans))
	for id, version := range tx.propertyShapeScans {
		propertyShapeScans[id] = version
	}
	verbReads := make(map[verbKey]uint64, len(tx.verbReads))
	for key, version := range tx.verbReads {
		verbReads[key] = version
	}
	verbScans := make(map[types.ObjID]uint64, len(tx.verbScans))
	for id, version := range tx.verbScans {
		verbScans[id] = version
	}

	var taskReads map[int64]TaskRow
	var externalEpoch uint64
	if tx.meta != nil {
		taskReads = maps.Clone(tx.meta.taskReads)
		externalEpoch = tx.meta.externalEpoch
	}
	// The exclusive boundary orders earlier external reads before the effect.
	// That effect may itself write externally and move the epoch.
	externalRead := tx.externalRead && !tx.gateExempt
	next, publishedWrites, errCode = tx.commitAndRenew(taskReads)
	if errCode != types.E_NONE {
		return next, publishedWrites, errCode
	}

	// The objects just republished carry the versions this commit gave them, so
	// the renewed transaction validates them against its own publication rather
	// than conflicting with it, while a later live mutation still shows up. A
	// property or verb this commit removed, or an object it recycled, no longer
	// has a version to check and drops out of the read set.
	if footprint.len() > 0 {
		store := next.store
		store.mu.RLock()
		for i := range footprint.entries {
			id := footprint.entries[i].id
			live := store.liveObjectLocked(id)
			if !validLiveObject(live) {
				delete(scalarReads, id)
				delete(relationshipReads, id)
				delete(locationReads, id)
				delete(childrenReads, id)
				delete(propertyScans, id)
				delete(propertyShapeScans, id)
				delete(verbScans, id)
				for key := range propertyReads {
					if key.objID == id {
						delete(propertyReads, key)
					}
				}
				for key := range verbReads {
					if key.objID == id {
						delete(verbReads, key)
					}
				}
				continue
			}
			if _, ok := scalarReads[id]; ok {
				scalarReads[id] = live.scalarVersion
			}
			if _, ok := relationshipReads[id]; ok {
				relationshipReads[id] = live.relationshipVersion
			}
			if _, ok := childrenReads[id]; ok {
				childrenReads[id] = live.childrenVersion
			}
			if _, ok := locationReads[id]; ok {
				locationReads[id] = readLocation(live)
			}
			if _, ok := propertyScans[id]; ok {
				propertyScans[id] = live.propertyVersion
			}
			if _, ok := propertyShapeScans[id]; ok {
				propertyShapeScans[id] = live.propertyShapeVersion
			}
			if _, ok := verbScans[id]; ok {
				verbScans[id] = live.verbVersion
			}
			for key := range propertyReads {
				if key.objID != id {
					continue
				}
				if prop, ok := live.properties.lookup(key.name); ok {
					propertyReads[key] = prop.version
					if tx.diag != nil {
						if _, seen := tx.diag.readValues[key]; seen {
							tx.diag.readValues[key] = conflictReadValue{value: prop.value, clear: prop.clear}
						}
					}
				} else {
					delete(propertyReads, key)
				}
			}
			for key := range verbReads {
				if key.objID != id {
					continue
				}
				if verb := live.verbByID(key.id); verb != nil {
					verbReads[key] = verb.version
				} else {
					delete(verbReads, key)
				}
			}
		}
		store.mu.RUnlock()
	}

	next.carriedReads = true
	next.scalarReads = scalarReads
	next.readPlayers = tx.readPlayers
	next.relationshipReads = relationshipReads
	next.locationReads = locationReads
	next.childrenReads = childrenReads
	next.propertyReads = propertyReads
	next.propertyScans = propertyScans
	next.propertyShapeScans = propertyShapeScans
	next.verbReads = verbReads
	next.verbScans = verbScans
	if len(taskReads) > 0 {
		next.ensureMeta().taskReads = taskReads
	}
	if externalRead {
		next.NoteExternalRead(externalEpoch)
	}
	next.carryBoundaryMapKeys(mapKeys)
	next.waifs = tx.waifs
	tx.carryConflictDiag(next, true)
	return next, publishedWrites, types.E_NONE
}

// CommitAndRenew publishes this transaction's staged writes through the ordinary
// validated commit path, then replaces it with a fresh transaction at the store's
// current clock. It is used at coarse runtime boundaries that must expose all prior
// task writes to a live-store operation and give subsequent callbacks a current
// read view. A failed commit leaves this transaction, its writes, and its read view
// intact. The replacement preserves an escalation-gate exemption held by the
// caller's current runtime attempt.
func (tx *StoreTxn) CommitAndRenew() (next *StoreTxn, publishedWrites bool, errCode types.ErrorCode) {
	return tx.commitAndRenew(nil)
}

func (tx *StoreTxn) commitAndRenew(taskReads map[int64]TaskRow) (next *StoreTxn, publishedWrites bool, errCode types.ErrorCode) {
	if tx == nil || tx.store == nil {
		return tx, false, types.E_INVARG
	}
	if tx.direct {
		return tx, false, types.E_NONE
	}
	if tx.terminalErr != types.E_NONE {
		return tx, false, tx.terminalErr
	}

	publishedWrites = tx.hasStagedWrites()
	if tx.HasWrites() {
		if tx.diag != nil && tx.diag.point == CommitFinal {
			// A coarse builtin's renewal; the boundary marks its own point.
			tx.diag.point = CommitCoarse
		}
		if errCode := tx.commit(taskReads); errCode != types.E_NONE {
			return tx, false, errCode
		}
	}

	store := tx.store
	gateExempt := tx.gateExempt
	control := tx.commitControl
	var grant *commitgate.Grant
	var gateWait func(time.Duration, bool)
	meta := tx.meta
	if meta != nil {
		grant, gateWait = meta.exclusiveGrant, meta.gateWait
	}
	tx.Release()
	next = store.BeginSnapshot(0)
	next.commitControl = control
	if gateWait != nil {
		next.SetCommitWaitObserver(gateWait)
	}
	if meta != nil {
		if meta.commitContext != nil {
			next.SetCommitContext(meta.commitContext)
		}
		if meta.conflictLabel.Obj != types.ObjNothing || meta.conflictLabel.Verb != "" {
			next.ensureMeta().conflictLabel = meta.conflictLabel
		}
	}
	tx.carryConflictDiag(next, false)
	if gateExempt {
		next.BindExclusiveGrant(grant)
	}
	return next, publishedWrites, types.E_NONE
}

// acquireSharedCommitGate accounts both object and task-row commit waits before
// either path acquires publication locks.
func (tx *StoreTxn) acquireSharedCommitGate(storage *commitgate.Grant) (*commitgate.Grant, error) {
	observeWait := tx.commitWaitObserver()
	var started time.Time
	if tx.diag != nil || observeWait != nil {
		started = time.Now()
	}
	var grant *commitgate.Grant
	var err error
	if tx.diag != nil {
		// Tracking: the grant records whether it queued behind Exclusive.
		grant, err = tx.store.commitGate.AcquireTracked(tx.commitContextOrBackground(), commitgate.Shared, nil)
	} else {
		grant, err = tx.store.commitGate.AcquireSharedInto(tx.commitContextOrBackground(), storage)
	}
	if err != nil {
		return nil, err
	}
	waited := grant.QueuedSharedWait()
	if !started.IsZero() {
		waited = time.Since(started)
	}
	tx.store.sharedGateWaits.Add(1)
	if waited != 0 {
		tx.store.sharedGateWaitNS.Add(int64(waited))
	}
	if tx.diag != nil {
		if grant.Blocked() {
			tx.store.sharedGateBlocked.Add(1)
			tx.store.sharedGateBlockedNS.Add(int64(waited))
		}
		tx.diag.noteSharedGateWait(waited)
	}
	if observeWait != nil {
		observeWait(waited, grant.Blocked())
	}
	return grant, nil
}

func (tx *StoreTxn) Commit() types.ErrorCode {
	return tx.commit(nil)
}

func (tx *StoreTxn) commit(carryTaskReads map[int64]TaskRow) (commitErr types.ErrorCode) {
	if tx == nil {
		return types.E_NONE
	}
	if tx.direct {
		return types.E_NONE
	}
	if tx.terminalErr != types.E_NONE {
		return tx.terminalErr
	}
	if !tx.hasStagedWrites() && !tx.mustValidateReads() {
		return types.E_NONE
	}
	if tx.store == nil {
		return tx.markTerminal(types.E_INVARG)
	}
	// The task rows this commit publishes go to the observer once every lock
	// below is released: registered first, this runs last.
	var published []PublishedTaskRow
	defer func() {
		// A row this commit published is the transaction's own write: it is
		// serialized before any later writer of that row, so its earlier read is
		// subsumed and no longer carried. Rows read but not written stay carried.
		for _, row := range published {
			delete(carryTaskReads, row.ID)
		}
		tx.store.notifyTaskRows(published)
	}()
	if !tx.hasObjectWrites() {
		tx.store.commitAttempts.Add(1)
		published, commitErr = tx.commitTaskRowsOnly()
		if commitErr == types.E_NONE {
			tx.store.commitSuccesses.Add(1)
		} else if tx.validationFail {
			tx.store.commitConflicts.Add(1)
		}
		return commitErr
	}
	// Belt and braces: staged writes already disabled the memo (they privatize),
	// but publishing them changes the world the memo described.
	tx.invalidateResolveCaches()
	// Ordinary commits hold the escalation gate shared for the whole
	// validate+apply window; an escalated attempt's txn (gateExempt) skips it
	// because its runtime already holds the gate exclusively. Outermost by
	// design: lock order is commitGate, then store locks.
	if !tx.gateExempt {
		var storage commitgate.Grant
		grant, err := tx.acquireSharedCommitGate(&storage)
		if err != nil {
			return tx.markTerminal(types.E_INTRPT)
		}
		defer grant.Release()
	} else if tx.meta == nil || !tx.meta.exclusiveGrant.Owns(&tx.store.commitGate, commitgate.Exclusive) {
		panic("commit with released exclusive grant")
	}
	tx.validationFail = false

	// Observability: count exactly one attempt per real commit (writes
	// staged, store present), and account the outcome once via a deferred closure
	// over the named return value — regardless of which return site fires. A
	// non-E_NONE return is a
	// conflict ONLY when tx.validationFail is set (a read-set validation failure);
	// non-conflict apply failures (E_INVIND/E_VERBNF/E_PROPNF) leave it false and
	// are not counted as conflicts. Observation-only: no control flow changes.
	tx.store.commitAttempts.Add(1)
	var debugPropKeys []propertyWriteKey
	if debugValidation {
		for key := range tx.propertyWrites {
			debugPropKeys = append(debugPropKeys, key)
		}
	}
	defer func() {
		if commitErr == types.E_NONE {
			for _, key := range debugPropKeys {
				slog.Warn("DEBUG-PROPWRITE",
					slog.Int64("obj", int64(key.objID)), slog.String("name", key.name))
			}
			tx.store.commitSuccesses.Add(1)
		} else if tx.validationFail {
			tx.store.commitConflicts.Add(1)
		}
	}()

	// Every commit validates, preflights and publishes the same way; the route
	// decides only which lock it holds. A commit normally runs under
	// store.mu.RLock, so readers proceed beside it, plus commitMu from validation
	// through publication, so two commits that each read what the other writes
	// cannot both validate against images the other is about to replace. It takes
	// store.mu.Lock instead when the task has mutated the live store directly, or
	// when it writes an anonymous object: those live out-of-band in s.anonObjects
	// with no slot and no history and are changed in place, which only the
	// exclusive lock keeps away from readers. writesTouchAnon takes store.mu.RLock
	// only when a write has an anonymous-range id, and releases it before that
	// Lock (RWMutex is not upgradable).
	writes := tx.writesByObject()
	exclusive := tx.liveMutated || tx.writesTouchAnon(&writes)
	s := tx.store
	if exclusive {
		s.mu.Lock()
		defer s.mu.Unlock()
	} else {
		shard := ptrShard(tx)
		s.mu.RLockShard(shard)
		defer s.mu.RUnlockShard(shard)
		// The commit-exclusion fault drops commitMu, so two commits that each read
		// what the other writes can both validate before either publishes.
		if !isolationprobe.Fault("commit-exclusion") {
			s.commitMu.Lock()
			defer s.commitMu.Unlock()
		}
	}

	if errCode := tx.validateReadsLocked(); errCode != types.E_NONE {
		tx.lostValidation()
		return errCode
	}
	if errCode := tx.preflightStagedToLiveLocked(&writes); errCode != types.E_NONE {
		return tx.markTerminal(errCode)
	}
	if errCode := tx.rebaseMapKeyWritesLocked(); errCode != types.E_NONE {
		tx.lostValidation()
		return errCode
	}
	// The Elle workload holds commits at these points while other tasks begin
	// snapshots, which needs store.mu.RLock; only a shared-lock commit can wait.
	if !exclusive {
		isolationprobe.Pause("commit/validated")
	}
	// Reserve the timestamp without moving the clock. A snapshot reads at the
	// clock, so it must not be able to reach this timestamp until every image
	// stamped with it is published; until then it resolves these objects to
	// their previous images. Nothing else moves the clock meanwhile: every other
	// bump runs under store.mu.Lock, which either lock held here excludes.
	ts := s.clock.Load() + 1
	if !exclusive {
		isolationprobe.Pause("commit/timestamped")
	}
	// Task rows are validated and published under their own leaf lock, held
	// from their validation through publication. It covers only that span, so
	// it orders this commit against other task-row commits and adds no
	// exclusion to the object commit above. Nothing is published yet, so a lost
	// row validation here leaves no trace.
	hasTaskReads := tx.meta != nil && len(tx.meta.taskReads) > 0
	hasTaskWrites := tx.staged != nil && len(tx.staged.taskWrites) > 0
	if hasTaskReads || hasTaskWrites {
		s.tasks.mu.Lock()
		defer s.tasks.mu.Unlock()
		rowErr := types.E_NONE
		tx.validateTaskReadsLocked(&rowErr)
		if rowErr != types.E_NONE {
			tx.lostValidation()
			return rowErr
		}
	}
	// Only the exclusive route walks a definer's live children (see
	// publishStagedLocked). On the shared route, staging recorded a relationship
	// read on every object it walked, so validation fails if a child joined since.
	tx.publishStagedLocked(&writes, ts, exclusive)
	published = tx.publishTaskRowsLocked()
	if exclusive {
		isolationprobe.Note("exclusive")
	} else {
		isolationprobe.Note("parallel")
	}
	if tx.gateExempt {
		isolationprobe.Note("exclusive_gate")
	}
	tx.externalRead, tx.overlapsHold = false, false
	return types.E_NONE
}

// preflightStagedToLiveLocked validates the complete staged operation footprint
// before a publication timestamp is allocated or any live image is changed. It is
// shared by coarse Commit, the legacy unvalidated FlushStagedToLive boundary, and
// the decentralized committer. The caller holds store.mu for reading or writing;
// decentralized callers additionally hold commitMu.
func (tx *StoreTxn) preflightStagedToLiveLocked(writes *writeSet) types.ErrorCode {
	s := tx.store
	st := tx.staged

	// A concurrently occupied allocated id is a retryable allocation conflict: a
	// fresh attempt allocates another id. This is the one preflight failure that
	// deliberately participates in the validation-conflict retry contract.
	if st != nil {
		for id := range st.createdObjects {
			if s.load(id) != st.createdOver[id] || s.ids.anonymousIssued(id) {
				m := tx.ensureMeta()
				m.conflicts = append(m.conflicts[:0], ReadConflict{Kind: ConflictObjectID, ObjID: id})
				tx.lostValidation()
				return types.E_INVARG
			}
		}
	}

	for i := range writes.entries {
		if w := &writes.entries[i]; w.created == nil && !validLiveObject(s.liveObjectLocked(w.id)) {
			return types.E_INVIND
		}
	}

	if st == nil {
		return types.E_NONE
	}
	baseObject := func(id types.ObjID) *Object {
		if created := st.createdObjects[id]; created != nil {
			return created
		}
		return s.liveObjectLocked(id)
	}
	for key := range st.verbWrites {
		if baseObject(key.objID).verbByID(key.id) == nil {
			return types.E_VERBNF
		}
	}
	if errCode := tx.validateVerbDeleteTargetsLocked(); errCode != types.E_NONE {
		return errCode
	}
	for key := range st.propertyDefines {
		live := baseObject(key.objID)
		if _, _, exists := live.properties.find(key.name); exists {
			if _, replacing := st.propertyDefinitionDeletes[key]; !replacing && !tx.renamedAway(key) {
				return types.E_INVARG
			}
		}
	}
	for key, actualName := range st.propertyDefinitionDeletes {
		live := baseObject(key.objID)
		_, prop, ok := live.properties.find(actualName)
		if !ok || !prop.defined {
			return types.E_PROPNF
		}
	}
	for key, rename := range st.propertyRenames {
		_, prop, ok := baseObject(key.objID).properties.find(rename.from)
		if !ok || !prop.defined {
			return types.E_PROPNF
		}
	}
	return types.E_NONE
}

// clearStagedWrites runs only after successful publication. Read dependencies,
// cached/owned objects, memo state, gate exemption and terminal state belong to
// their callers' lifecycle boundaries and must survive this bookkeeping step.
// The maps are emptied, not dropped, so a transaction that stages again (or the
// store's reused writeNow writer) does not allocate them again.
func (tx *StoreTxn) clearStagedWrites() {
	clear(tx.propertyWrites)
	tx.clearLastPropWrite()
	if tx.staged != nil {
		tx.staged.clear()
	}
}
