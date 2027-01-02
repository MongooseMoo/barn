package store

import (
	"os"
	"slices"
	"strings"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// debugValidation gates temporary conflict-diagnosis logging (BARN_DEBUG_RETRY).
var debugValidation = os.Getenv("BARN_DEBUG_RETRY") != ""

// validateReads runs the commit validators without applying anything or marking
// the transaction terminal. The read shard excludes coarse writers and commitMu
// excludes publishers that also hold a read shard.
func (tx *StoreTxn) validateReads() types.ErrorCode {
	s := tx.store
	shard := ptrShard(tx)
	s.mu.RLockShard(shard)
	defer s.mu.RUnlockShard(shard)
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	errCode := tx.validateReadsLocked()
	mask := tx.lockTaskRows()
	defer s.tasks.unlock(mask)
	tx.validateTaskReadsLocked(&errCode)
	return errCode
}

// Standalone validation has a final outcome as soon as the checks return.
// A publishing commit can still serialize earlier, so it scores only its
// final validation loss.
func (tx *StoreTxn) validateReadsLocked() types.ErrorCode {
	ec := tx.checkReadsLocked()
	tx.scoreValidationLoss(ec)
	return ec
}

// Score only a first failure on a property value. E_INVARG excludes a
// missing object, whose lookup returns E_INVIND.
func (tx *StoreTxn) scoreValidationLoss(ec types.ErrorCode) {
	if ec != types.E_INVARG || tx.meta == nil || len(tx.meta.conflicts) == 0 {
		return
	}
	if c := &tx.meta.conflicts[0]; c.Kind == ConflictProperty {
		tx.store.noteHotProperty(propertyReadKey{objID: c.ObjID, name: c.Name})
	}
}

// checkReadsLocked runs every stage -- scalar, relationship, property, verb,
// then WAIF -- recording each stale read in tx.conflicts, and returns the first
// error code met in that order. The caller holds store.mu exclusively, or holds
// store.mu.RLock and commitMu. Callers own lock acquisition (commitGate ->
// store.mu -> commitMu) and failure classification; this helper neither marks a
// conflict nor makes tx terminal.
func (tx *StoreTxn) checkReadsLocked() types.ErrorCode {
	if tx.meta != nil {
		tx.meta.conflicts = tx.meta.conflicts[:0]
	}
	errCode := types.E_NONE
	// reset_max_object can shorten the range without moving the clock.
	if tx.hasRecycledReads() {
		tx.validateRecycledReadsLocked(&errCode)
	}
	if tx.snapshotStillCurrentLocked() {
		// Nothing has been published since the snapshot, so no object, property,
		// verb, memo shape or player read can be stale. WAIF images, keyed map
		// reads and external state are checked as always.
		tx.validateMapKeysLocked(&errCode)
		if !isolationprobe.Fault("waif-reads") {
			tx.validateWaifsLocked(&errCode)
		}
		tx.validateExternalReadLocked(&errCode)
		return errCode
	}
	if !isolationprobe.Fault("scalar-reads") {
		tx.validateObjectReadsLocked(&errCode, ConflictScalar, &tx.scalarReads)
		tx.validateExistenceReadsLocked(&errCode)
	}
	if !isolationprobe.Fault("relationship-reads") {
		tx.validateObjectReadsLocked(&errCode, ConflictRelationship, &tx.relationshipReads)
		tx.validateObjectReadsLocked(&errCode, ConflictParents, &tx.parentsReads)
		tx.validateLocationReadsLocked(&errCode)
		tx.validateObjectReadsLocked(&errCode, ConflictChildren, &tx.childrenReads)
	}
	if tx.hasDirectoryScans() {
		tx.validateDirectoryScansLocked(&errCode)
	}
	tx.validatePropertyReadsLocked(&errCode)
	tx.validateMapKeysLocked(&errCode)
	if tx.usedPropMemo && !tx.liveMutated {
		if changed := tx.store.props.shapeChangeTS.Load(); changed > tx.readTS {
			if id, stale := tx.changedPropMemo(tx.store.liveObjectLocked); stale {
				tx.noteConflict(&errCode, types.E_INVARG, ReadConflict{Kind: ConflictPropertyMemoShape, ObjID: id, Read: tx.readTS, Live: changed})
			}
		}
	}
	if !isolationprobe.Fault("verb-reads") {
		tx.validateVerbReadsLocked(&errCode)
	}
	if !isolationprobe.Fault("waif-reads") {
		tx.validateWaifsLocked(&errCode)
	}
	tx.validateExternalReadLocked(&errCode)
	tx.validatePlayerReadLocked(&errCode)
	return errCode
}

// snapshotStillCurrentLocked reports whether the store clock is still at this
// transaction's snapshot. Every publication moves the clock once its images
// are in place (publishStagedLocked, bumpClock). Object validators exclude
// publications in flight. An own-row finish holds the row lock and orders
// itself before any object-only publication still in flight. A
// transaction whose snapshot may hold part of an exclusive attempt
// (overlapsHold), that mutated the live store itself, or that carries reads
// made on an earlier snapshot is always checked in full.
func (tx *StoreTxn) snapshotStillCurrentLocked() bool {
	return tx.singleSnapshot() && tx.store.clock.Load() == tx.readTS
}

func (tx *StoreTxn) singleSnapshot() bool {
	return !tx.overlapsHold && !tx.liveMutated && !tx.carriedReads && tx.readTS != 0
}

func (tx *StoreTxn) validatePlayerReadLocked(errCode *types.ErrorCode) {
	if tx.readPlayers && !isolationprobe.Fault("players-read") {
		read := max(tx.readTS, tx.playersReadThroughVal())
		if changed := tx.store.playersChangeTS.Load(); changed > read {
			tx.noteConflict(errCode, types.E_INVARG, ReadConflict{Kind: ConflictPlayers, ObjID: types.ObjNothing, Read: read, Live: changed})
		}
	}
}

// adoptPlayerSetChange advances the player's membership dependency only when
// the store had no intervening membership change outside this transaction.
// The caller holds the publication lock and has yet to stamp the new image.
func (tx *StoreTxn) adoptPlayerSetChange(ts uint64) {
	if !tx.live() && tx.store.playersChangeTS.Load() <= max(tx.readTS, tx.playersReadThroughVal()) {
		tx.ensureMeta().playersReadThrough = ts
	}
}

// noteConflict records one stale read and keeps the first error code met.
func (tx *StoreTxn) noteConflict(first *types.ErrorCode, errCode types.ErrorCode, c ReadConflict) {
	m := tx.ensureMeta()
	m.conflicts = append(m.conflicts, c)
	if *first == types.E_NONE {
		*first = errCode
	}
}

// objectReadVersion is the version of obj that a read of kind depends on.
func objectReadVersion(kind ConflictKind, obj *Object) uint64 {
	switch kind {
	case ConflictScalar:
		return obj.scalarVersion
	case ConflictRelationship:
		return obj.relationshipVersion
	case ConflictParents:
		return obj.parentsVersion
	case ConflictChildren:
		return obj.childrenVersion
	case ConflictPropertyScan:
		return obj.propertyVersion
	case ConflictPropertyShape:
		return obj.propertyShapeVersion
	default:
		return obj.verbVersion
	}
}

// validateObjectReadsLocked checks the reads of one per-object version.
func (tx *StoreTxn) validateObjectReadsLocked(first *types.ErrorCode, kind ConflictKind, reads *flatReads[types.ObjID, uint64]) {
	for objID, version := range reads.all {
		if tx.createdObject(objID) != nil {
			continue // reads of this txn's own new object are always consistent
		}
		live := tx.store.liveObjectLocked(objID)
		if version == absentObjectRead && kind == ConflictScalar {
			if validLiveObject(live) {
				tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: kind, ObjID: objID, Live: live.scalarVersion})
			}
			continue
		}
		if !validLiveObject(live) {
			tx.noteConflict(first, types.E_INVIND, ReadConflict{Kind: kind, ObjID: objID, Read: version, Missing: true})
			continue
		}
		if liveVersion := objectReadVersion(kind, live); liveVersion != version {
			tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: kind, ObjID: objID, Read: version, Live: liveVersion})
		}
	}
}

func (tx *StoreTxn) validateExistenceReadsLocked(first *types.ErrorCode) {
	for id, version := range tx.existenceReads.all {
		if tx.createdObject(id) == nil && !validLiveObject(tx.store.liveObjectLocked(id)) {
			tx.noteConflict(first, types.E_INVIND, ReadConflict{Kind: ConflictScalar, ObjID: id, Read: version, Missing: true})
		}
	}
}

func (tx *StoreTxn) validateLocationReadsLocked(first *types.ErrorCode) {
	for id, read := range tx.locationReads.all {
		if tx.createdObject(id) != nil {
			continue
		}
		live := tx.store.liveObjectLocked(id)
		c := ReadConflict{Kind: ConflictRelationship, ObjID: id, Read: read.version}
		if !validLiveObject(live) {
			c.Missing = true
			tx.noteConflict(first, types.E_INVIND, c)
		} else if live.location != read.location {
			c.Live = live.relationshipVersion
			tx.noteConflict(first, types.E_INVARG, c)
		}
	}
}

// holdsReadValue reports whether live, a slot rewritten since the transaction
// read key at version, still holds what was read: a flag set again, or changed
// and put back. A clear slot's version also stands for what the walk above it
// finds, so its value alone proves nothing. The comparison is limited to values
// that are compared in constant time.
func (tx *StoreTxn) holdsReadValue(key propertyReadKey, version uint64, live Property) bool {
	if live.clear {
		return false
	}
	switch live.value.Type() {
	case types.TYPE_INT, types.TYPE_FLOAT, types.TYPE_OBJ, types.TYPE_ERR, types.TYPE_BOOL:
	default:
		return false
	}
	var read Property
	if write := tx.propertyWrites[propertyWriteKey(key)]; write != nil && write.hasOrig {
		read = write.orig
	} else if obj := tx.objects.value(key.objID); obj != nil {
		read, _ = obj.properties.lookup(key.name)
	}
	if read.version != version || !samePropertySlot(read, live) {
		return false
	}
	lazySet(&tx.ensureMeta().heldVersions, key, live.version)
	return true
}

// overwritesUnread reports whether the transaction replaces the value of a slot
// it recorded no read of.
func (tx *StoreTxn) overwritesUnread(key propertyReadKey) bool {
	if tx.propertyWrites[propertyWriteKey(key)] == nil {
		return false
	}
	_, read := tx.propertyReads.get(key)
	return !read
}

func (tx *StoreTxn) validatePropertyReadsLocked(first *types.ErrorCode) {
	for key, version := range tx.propertyReads.all {
		if isolationprobe.Fault("mocc-skip-locked-validation") && tx.commitControl != nil && tx.commitControl.Retry != nil {
			if slices.ContainsFunc(tx.commitControl.predicted, retryProperty(propertyWriteKey(key)).overlaps) {
				isolationprobe.Fired("mocc-skip-locked-validation")
				continue
			}
		}
		if isolationprobe.Fault("property-reads") {
			break
		}
		if isolationprobe.Fault("ring-reads") && strings.HasPrefix(key.name, "elle_ring_") {
			continue // isolate the held four-transaction ring from the other waves
		}
		if tx.createdObject(key.objID) != nil {
			continue
		}
		c := ReadConflict{Kind: ConflictProperty, ObjID: key.objID, Name: key.name, Read: version}
		errCode := types.E_INVARG
		var liveProp Property
		livePresent := false
		if live := tx.store.liveObjectLocked(key.objID); !validLiveObject(live) {
			c.Missing, errCode = true, types.E_INVIND
		} else if prop, ok := live.properties.lookup(key.name); !ok {
			c.Missing = true
		} else if prop.version != version && !tx.holdsReadValue(key, version, prop) {
			c.Live = prop.version
			liveProp, livePresent = prop, true
		} else {
			continue
		}
		c.staleAtRead, c.readTimingKnown = tx.propertyWasStaleAtRead(key, version)
		if tx.diag != nil {
			tx.diagnosePropertyConflictLocked(&c, key, version, liveProp, livePresent)
		}
		tx.noteConflict(first, errCode, c)
	}
	for key, read := range tx.accessReads.all {
		if tx.createdObject(key.objID) != nil {
			continue
		}
		c := ReadConflict{Kind: ConflictProperty, ObjID: key.objID, Name: key.name, Read: read.version}
		if live := tx.store.liveObjectLocked(key.objID); !validLiveObject(live) {
			c.Missing = true
			tx.noteConflict(first, types.E_INVIND, c)
		} else if prop, ok := live.properties.lookup(key.name); !ok {
			c.Missing = true
			tx.noteConflict(first, types.E_INVARG, c)
		} else if !read.holds(prop) || tx.overwritesUnread(key) && prop.value.MayHoldFinalizable() {
			// Nothing would release the reference now in the slot.
			c.Live = prop.version
			tx.noteConflict(first, types.E_INVARG, c)
		}
	}
	if !isolationprobe.Fault("property-scans") {
		tx.validateObjectReadsLocked(first, ConflictPropertyScan, &tx.propertyScans)
	}
	if !isolationprobe.Fault("property-shapes") {
		tx.validateObjectReadsLocked(first, ConflictPropertyShape, &tx.propertyShapeScans)
	}
}

// Dispatch dependencies survive local and shared cache eviction. Renewal
// checks the same paths on its new snapshot before advancing readTS.
func (tx *StoreTxn) changedVerbMemo(object func(types.ObjID) *Object) (types.ObjID, bool) {
	if tx.meta == nil || len(tx.meta.verbMemoSeen) == 0 {
		return types.ObjNothing, true
	}
	for entry, state := range tx.meta.verbMemoSeen {
		if state != verbMemoNoted {
			continue // A writer already holds explicit scan marks.
		}
		if id, changed := entry.changedAncestor(tx.readTS, object, false); changed {
			if isolationprobe.Fault("per-chain-shape") {
				isolationprobe.Fired("per-chain-shape")
				continue
			}
			return id, true
		}
	}
	return types.ObjNothing, false
}

func (tx *StoreTxn) changedPropMemo(object func(types.ObjID) *Object) (types.ObjID, bool) {
	if tx.meta == nil || len(tx.meta.propMemoHits) == 0 {
		return types.ObjNothing, true
	}
	for _, hit := range tx.meta.propMemoHits {
		if id, changed := hit.entry.changedAncestor(hit.key.name, tx.readTS, object); changed {
			return id, true
		}
	}
	return types.ObjNothing, false
}

func (tx *StoreTxn) validateVerbReadsLocked(first *types.ErrorCode) {
	if tx.usedVerbMemo && !tx.liveMutated && !isolationprobe.Fault("verb-memo") {
		if changed := tx.store.dispatch.shapeChangeTS.Load(); changed > tx.readTS {
			if id, stale := tx.changedVerbMemo(tx.store.liveObjectLocked); stale {
				tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: ConflictVerbShape, ObjID: id, Read: tx.readTS, Live: changed})
			}
		}
	}
	for key, version := range tx.verbReads.all {
		if tx.createdObject(key.objID) != nil {
			continue
		}
		c := ReadConflict{Kind: ConflictVerb, ObjID: key.objID, Read: version}
		errCode := types.E_INVARG
		if live := tx.store.liveObjectLocked(key.objID); !validLiveObject(live) {
			c.Missing, errCode = true, types.E_INVIND
		} else if verb := live.verbByID(key.id); verb == nil {
			c.Missing = true
		} else if verb.version != version {
			c.Live = verb.version
		} else {
			continue
		}
		c.Name = tx.verbConflictName(key)
		tx.noteConflict(first, errCode, c)
	}
	if !isolationprobe.Fault("verb-scans") {
		tx.validateObjectReadsLocked(first, ConflictVerbScan, &tx.verbScans)
	}
}

// verbConflictName names a conflicting verb read for the census by the first
// alias of the transaction's own view of that verb, or "" when the view no
// longer has it.
func (tx *StoreTxn) verbConflictName(key verbKey) string {
	if obj := tx.objects.value(key.objID); obj != nil {
		if verb := obj.verbByID(key.id); verb != nil && len(verb.names) > 0 {
			return verb.names[0]
		}
	}
	return ""
}

func (tx *StoreTxn) validateVerbEditsLocked() types.ErrorCode {
	if tx.staged == nil || len(tx.staged.verbEdits) == 0 {
		return types.E_NONE
	}
	lengths := make(map[types.ObjID]int)
	for _, edit := range tx.staged.verbEdits {
		length, ok := lengths[edit.objID]
		if !ok {
			live := tx.createdObject(edit.objID)
			if live == nil {
				live = tx.store.liveObjectLocked(edit.objID)
			}
			if !validLiveObject(live) {
				return types.E_INVIND
			}
			length = len(live.verbList)
		}
		switch {
		case edit.added != nil:
			length++
		case edit.index < 0 || edit.index >= length:
			return types.E_VERBNF
		default:
			length--
		}
		lengths[edit.objID] = length
	}
	return types.E_NONE
}
