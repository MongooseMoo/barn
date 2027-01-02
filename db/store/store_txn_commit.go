package store

import (
	"log/slog"
	"time"

	"github.com/MongooseMoo/barn/internal/changecheck"
	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// CommitPrefix serializes even a read-only prefix at the effect boundary.
// The caller releases the snapshot before I/O and opens another on return.
func (tx *StoreTxn) CommitPrefix() types.ErrorCode {
	if tx.RequireReadTracking() {
		return types.E_INVARG
	}
	tx.ioPrefix = true
	if isolationprobe.Fault("split-slice-prefix-unvalidated") {
		clear(tx.propertyReads.small)
		tx.propertyReads = flatReads[propertyReadKey, uint64]{} // discard pre-I/O observations in the held pair
	}
	return tx.Commit()
}

// A previous slice can leave empty storage behind for reuse. Renewed
// transactions create it lazily if they actually read one of those keys.
func cloneBoundaryReads[K comparable, V any](reads flatReads[K, V]) map[K]V {
	if reads.len() == 0 {
		return nil
	}
	return reads.cloneMap()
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
	if tx.RequireReadTracking() {
		return tx, false, types.E_INVARG
	}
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
	scalarReads := cloneBoundaryReads(tx.scalarReads)
	existenceReads := cloneBoundaryReads(tx.existenceReads)
	relationshipReads := cloneBoundaryReads(tx.relationshipReads)
	parentsReads := cloneBoundaryReads(tx.parentsReads)
	childrenReads := cloneBoundaryReads(tx.childrenReads)
	locationReads := cloneBoundaryReads(tx.locationReads)
	propertyReads := cloneBoundaryReads(tx.propertyReads)
	if tx.meta != nil {
		// The renewed transaction sees these slots as validation found them.
		for key, version := range tx.meta.heldVersions {
			if _, read := propertyReads[key]; read {
				propertyReads[key] = version
			}
		}
	}
	accessReads := cloneBoundaryReads(tx.accessReads)
	propertyScans := cloneBoundaryReads(tx.propertyScans)
	propertyShapeScans := cloneBoundaryReads(tx.propertyShapeScans)
	verbReads := cloneBoundaryReads(tx.verbReads)
	verbScans := cloneBoundaryReads(tx.verbScans)

	var taskReads taskRowSet
	// A published row subsumes its earlier read. Build the carry set
	// before commit consumes the writes, and use it only on success.
	for id, row := range tx.taskReads.all {
		if _, written := tx.StagedTaskRow(id); !written {
			taskReads.set(id, row)
		}
	}
	var externalEpoch externalEpochs
	if tx.meta != nil {
		externalEpoch = tx.meta.externalEpoch
	}
	// The exclusive boundary orders earlier external reads before the effect.
	// That effect may itself write externally and move the epoch.
	externalRead := tx.externalRead && !tx.gateExempt
	next, publishedWrites, errCode = tx.CommitAndRenew()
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
				delete(existenceReads, id)
				delete(relationshipReads, id)
				delete(parentsReads, id)
				delete(locationReads, id)
				delete(childrenReads, id)
				delete(propertyScans, id)
				delete(propertyShapeScans, id)
				delete(verbScans, id)
				continue
			}
			footprint.entries[i].img = live
			if _, ok := scalarReads[id]; ok {
				scalarReads[id] = live.scalarVersion
			}
			if _, ok := relationshipReads[id]; ok {
				relationshipReads[id] = live.relationshipVersion
			}
			if _, ok := parentsReads[id]; ok {
				parentsReads[id] = live.parentsVersion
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
		}
		// The private footprint already indexes large write sets. A missing
		// entry means untouched, a nil image means recycled or invalid.
		for key := range propertyReads {
			w := footprint.get(key.objID)
			if w == nil {
				continue
			}
			if w.img == nil {
				delete(propertyReads, key)
				continue
			}
			prop, ok := w.img.properties.lookup(key.name)
			if !ok {
				delete(propertyReads, key)
				continue
			}
			propertyReads[key] = prop.version
			if tx.diag != nil {
				if _, seen := tx.diag.readValues[key]; seen {
					tx.diag.readValues[key] = conflictReadValue{value: prop.value, clear: prop.clear}
				}
			}
		}
		for key := range accessReads {
			if w := footprint.get(key.objID); w != nil {
				delete(accessReads, key)
				if w.img != nil {
					if prop, ok := w.img.properties.lookup(key.name); ok && prop.clear {
						// This commit cleared the slot, so what it shows is now
						// inherited: an ordinary read.
						lazySet(&propertyReads, key, prop.version)
					} else if ok {
						accessReads[key] = accessOf(prop)
					}
				}
			}
		}
		for key := range verbReads {
			w := footprint.get(key.objID)
			if w == nil {
				continue
			}
			if w.img != nil {
				if verb := w.img.verbByID(key.id); verb != nil {
					verbReads[key] = verb.version
					continue
				}
			}
			delete(verbReads, key)
		}
		store.mu.RUnlock()
	}

	next.carriedReads = true
	next.scalarReads.more = scalarReads
	next.existenceReads.more = existenceReads
	next.readPlayers = tx.readPlayers
	next.relationshipReads.more = relationshipReads
	next.parentsReads.more = parentsReads
	next.locationReads.more = locationReads
	next.childrenReads.more = childrenReads
	next.propertyReads.more = propertyReads
	next.accessReads.more = accessReads
	next.propertyScans.more = propertyScans
	next.propertyShapeScans.more = propertyShapeScans
	next.verbReads.more = verbReads
	next.verbScans.more = verbScans
	next.taskReads = taskReads
	if externalRead {
		next.externalRead = true
		next.ensureMeta().externalEpoch = externalEpoch
	}
	next.carryBoundaryMapKeys(mapKeys)
	next.waifs = tx.waifs
	for _, image := range next.waifs {
		// Another commit may have changed a field this transaction has not
		// read, or another entry of a map it read an entry of. Later reads
		// must see that change and depend on its version.
		if live, ok := image.value.WaifImageAt(next.store.waifs.domain, next.readTS); ok {
			if _, stale := image.fieldConflict(live, true); stale == "" {
				image.base = live
			}
		}
		for name := range image.projection {
			image.observe(name)
		}
	}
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
	if tx.RequireReadTracking() {
		return tx, false, types.E_INVARG
	}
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
		if errCode := tx.Commit(); errCode != types.E_NONE {
			return tx, false, errCode
		}
	}

	gateExempt := tx.gateExempt
	control := tx.commitControl
	var grant *commitgate.Grant
	var gateWait func(time.Duration, bool)
	meta := tx.meta
	if meta != nil {
		grant, gateWait = meta.exclusiveGrant, meta.gateWait
	}
	tx.Release()
	next = tx.BeginSliceRenewal()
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

func (tx *StoreTxn) Commit() (commitErr types.ErrorCode) {
	if tx == nil {
		return types.E_NONE
	}
	if tx.direct {
		return types.E_NONE
	}
	if tx.terminalErr != types.E_NONE {
		return tx.terminalErr
	}
	if tx.readOnlyMode {
		// Only the private staging area was touched. Never publish against
		// missing dependencies, even for writes without a mutable object.
		if tx.hasObjectWrites() && isolationprobe.Fault("readonly-allow-write") {
			tx.readOnlyMode = false
		} else if tx.readOnlyEscalated || tx.hasObjectWrites() || tx.externalRead {
			tx.RequireReadTracking()
			return types.E_INVARG
		}
	}
	if !tx.hasStagedWrites() && !tx.mustValidateReads() {
		return types.E_NONE
	}
	if tx.store == nil {
		return tx.markTerminal(types.E_INVARG)
	}
	if changecheck.Enabled {
		defer tx.store.checkChanges()
	}
	// The task rows this commit publishes go to the observer once every lock
	// below is released: registered first, this runs last.
	var published taskRowPublication
	defer published.notify()
	if !tx.hasObjectWrites() {
		published, commitErr = tx.commitTaskRowsOnly()
		if commitErr == types.E_NONE && (tx.taskStates != nil || tx.recycled != nil) {
			tx.RecordStaged()
		}
		if tx.readOnlyEscalated {
			return commitErr
		}
		tx.store.commitAttempts.Add(1)
		if commitErr == types.E_NONE {
			tx.store.commitSuccesses.Add(1)
		} else if tx.validationFail {
			tx.store.commitConflicts.Add(1)
		}
		return commitErr
	}
	// Publishing staged writes changes the world the memo described.
	tx.invalidateResolveCaches()
	// Wait before taking the gate. The retry can itself reach an effect
	// boundary and need the gate exclusively.
	if err := tx.waitForRetryKeys(); err != nil {
		return tx.markTerminal(types.E_INTRPT)
	}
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
			tx.scoreValidationLoss(commitErr)
		}
	}()

	// The same validators and applier serve all routes. Each protects both
	// sides of a possible write skew from validation through publication.
	writes := tx.writesByObject()
	exclusive := tx.liveMutated
	s := tx.store
	var trimHistory, didPublish bool
	var parallel []slotClaim
	earlier := tx.tryEarlierCut()
	if exclusive {
		s.mu.Lock()
		defer s.mu.Unlock()
	} else if earlier {
		exclusive = true
		defer s.mu.Unlock()
	} else {
		// Registered before the publication locks so it runs after their
		// release, including the task row lock, on a successful publication.
		defer func() {
			if didPublish {
				tx.pruneAfterPublication(&writes, trimHistory)
			}
		}()
		shard := ptrShard(tx)
		s.mu.RLockShard(shard)
		defer s.mu.RUnlockShard(shard)
		// The fault omits both forms of commit exclusion for the held pair.
		if !isolationprobe.Fault("commit-exclusion") {
			var inline [8]slotClaim
			if claims := tx.claimValues(inline[:0]); claims != nil {
				parallel = claims
				defer s.commitMu.RUnlock()
				defer releaseValues(claims)
				if len(tx.waifs) != 0 && !isolationprobe.Fault("waif-exclusion") {
					all, writes := tx.claimWaifs()
					defer s.waifs.releaseValues(all, writes)
				}
			} else {
				s.commitMu.Lock()
				defer s.commitMu.Unlock()
			}
		}
	}

	if errCode := tx.checkReadsLocked(); errCode != types.E_NONE {
		if !earlier || !tx.onlyLaterValueConflicts() {
			tx.lostValidation()
			return errCode
		}
	} else {
		earlier = false
	}
	if errCode := tx.preflightStagedToLiveLocked(&writes); errCode != types.E_NONE {
		return tx.markTerminal(errCode)
	}
	if errCode := tx.rebaseMapKeyWritesLocked(&writes); errCode != types.E_NONE {
		tx.lostValidation()
		return errCode
	}
	if !tx.rebaseWaifProjectionsLocked() {
		tx.lostValidation()
		return types.E_INVARG
	}
	// The Elle workload holds commits at these points while other tasks begin
	// snapshots, which needs store.mu.RLock; only a shared-lock commit can wait.
	if !exclusive {
		isolationprobe.Pause("commit/validated")
	}
	// Sample the earliest possible publication time. Keep the held snapshot
	// schedule outside the row lock so the reader can start its second slice.
	ts := s.clock.Load() + 1
	if !exclusive {
		isolationprobe.Pause("commit/timestamped")
	}
	// Take all affected row shards before installing any images, keeping
	// them until both object and row changes are visible. Nothing is
	// published yet, so a lost row validation here leaves no trace.
	if tx.taskReads.have || tx.taskWrites.have {
		mask := tx.lockTaskRows()
		defer s.tasks.unlock(mask)
		rowErr := types.E_NONE
		tx.validateTaskReadsLocked(&rowErr)
		if earlier && !tx.unobservedRowLocked() {
			tx.noteConflict(&rowErr, types.E_INVARG, ReadConflict{Kind: ConflictTask, ObjID: types.ObjNothing})
		}
		if rowErr != types.E_NONE {
			tx.lostValidation()
			return rowErr
		}
	}
	// All fallible checks precede installation.
	if earlier {
		tx.meta.conflicts = tx.meta.conflicts[:0]
		isolationprobe.Note("earlier_value_cut")
	}
	// Only the exclusive route walks a definer's live children (see
	// publishStagedLocked). On the shared route, staging recorded a relationship
	// read on every object it walked, so validation fails if a child joined since.
	trimHistory = tx.publishStagedLocked(&writes, ts, exclusive, parallel)
	didPublish = true
	published = tx.publishTaskRowsLocked()
	s.recordPublished(&writes, published.recorded, tx)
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
	for key, write := range st.verbWrites {
		if !write.added && baseObject(key.objID).verbByID(key.id) == nil {
			return types.E_VERBNF
		}
	}
	if errCode := tx.validateVerbEditsLocked(); errCode != types.E_NONE {
		return errCode
	}
	for key := range st.propertyDefines {
		live := baseObject(key.objID)
		if _, prop, exists := live.properties.find(key.name); exists {
			// The name is free if this txn took its definition away: from this
			// object, or, for an inherited slot, from an ancestor. A change of
			// parents rebuilt the inherited slots, and the define checked those.
			_, replacing := st.propertyDefinitionDeletes[key]
			if !prop.defined {
				_, replacing = st.propertyDeletes[key]
				replacing = replacing || st.reseeded[key.objID]
			}
			if !replacing && !tx.renamedAway(key) {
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
	tx.slotSources = false
	tx.clearLastPropWrite()
	if tx.staged != nil {
		tx.staged.clear()
	}
}
