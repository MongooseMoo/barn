package store

import (
	"github.com/MongooseMoo/barn/types"
)

// MarkLiveMutated records that the owning task has mutated the live Store directly,
// outside this transaction (create/recycle/chparent/move/add_verb/...). Callers adopt
// the specific live object facets changed by their own mutation; unrelated read-set
// versions must remain at the original snapshot so concurrent changes still conflict.
func (tx *StoreTxn) MarkLiveMutated() {
	if tx != nil && !tx.direct {
		// The live op has already moved the memos' shape clocks, so their clock
		// checks can no longer tell this txn's own change from a concurrent one.
		// Callers reach PrepareLiveMutation first; this is the safety net.
		tx.materializeMemoMarks()
		// The coarse path's live-mutation bookkeeping adopts, renumbers and
		// forgets whole slots; keyed dependencies become whole reads first.
		tx.degradeMapKeysVia(DegradeLiveMutation)
		tx.liveMutated = true
		// The task mutated the store outside this txn; anything memoized from
		// the pre-mutation view must not be replayed.
		tx.invalidateResolveCaches()
	}
}

func (tx *StoreTxn) AdoptLiveObject(objID types.ObjID) types.ErrorCode {
	if tx == nil || tx.direct {
		return types.E_NONE
	}
	// Replaces the txn's binding for objID without marking it owned.
	tx.invalidateResolveCaches()
	if tx.store == nil {
		tx.objects.set(objID, nil)
		return types.E_INVIND
	}
	tx.store.mu.RLock()
	defer tx.store.mu.RUnlock()

	// liveObjectLocked falls back to s.anonObjects, so a freshly-created anonymous
	// object (create(parent, 1) -> this) is adopted, not just numbered objects.
	live := tx.store.liveObjectLocked(objID)
	if !validLiveObject(live) {
		tx.objects.set(objID, nil)
		return types.E_INVIND
	}
	tx.objects.set(objID, cloneObjectForReadTxn(live))
	// A coarse create, recreate, or renumber can fill an id this task observed
	// as absent. Carry that dependency against the image it just installed.
	if tx.scalarReads.value(objID) == absentObjectRead {
		tx.scalarReads.set(objID, live.scalarVersion)
	}
	// An anonymous identity is not a numbered id, so it moves neither
	// max_object() nor the numbered high-water mark; mirror that here.
	if !live.anonymous && objID > tx.maxObjID {
		tx.maxObjID = objID
	}
	if !live.anonymous && objID > tx.highWaterID {
		tx.highWaterID = objID
	}
	return types.E_NONE
}

func (tx *StoreTxn) AdoptLiveVerbs(objID types.ObjID) types.ErrorCode {
	if tx == nil || tx.direct {
		return types.E_NONE
	}
	tx.invalidateResolveCaches()
	// obj.verbList is replaced below, so obj must be a txn-private
	// copy. mutableObject is called BEFORE the store.mu.RLock, so its own RLock does
	// not nest.
	obj := tx.mutableObject(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	if tx.store == nil {
		return types.E_INVARG
	}

	tx.store.mu.RLock()
	defer tx.store.mu.RUnlock()

	// Resolve through liveObjectLocked for symmetry with the other tx resolvers so
	// an anonymous definer is found out-of-band (anon carry no local verbList, so
	// this is defensive — add_verb on an anon is rejected at the builtin).
	live := tx.store.liveObjectLocked(objID)
	if !validLiveObject(live) {
		tx.objects.set(objID, nil)
		return types.E_INVIND
	}

	// The view shares live's list, which is immutable once published, until a
	// write takes its own copy (ownFacets).
	obj.verbList = live.verbList
	obj.verbIdx = live.verbIdx
	tx.owned[objID] &^= facetVerbs
	if tx.staged != nil {
		for key, write := range tx.staged.verbWrites {
			if key.objID != objID {
				continue
			}
			index := obj.verbPosition(key.id)
			if index < 0 {
				continue
			}
			tx.ownFacets(objID, obj, facetVerbs)
			verb := ownVerbAt(obj, index)
			verb.setCodeCopy(write.code)
			verb.install = write.install
		}
	}
	obj.verbVersion = live.verbVersion
	tx.verbScans.set(objID, live.verbVersion)
	for key := range tx.verbReads.all {
		if key.objID != objID {
			continue
		}
		if verb := live.verbByID(key.id); verb != nil {
			tx.verbReads.set(key, verb.version)
			continue
		}
		tx.verbReads.remove(key)
	}
	return types.E_NONE
}

func (tx *StoreTxn) AdoptLiveRelationships(objIDs ...types.ObjID) types.ErrorCode {
	if tx == nil || tx.direct {
		return types.E_NONE
	}
	tx.invalidateResolveCaches()
	if tx.store == nil {
		return types.E_INVARG
	}

	tx.store.mu.RLock()
	defer tx.store.mu.RUnlock()

	for _, objID := range objIDs {
		if objID == types.ObjNothing {
			continue
		}
		// Resolve through liveObjectLocked so an anonymous relative (which lives
		// out-of-band in s.anonObjects, not the numbered slot map) is adopted, not
		// just numbered objects. This mirrors objectLocked's anonymous resolution
		// and the non-tx liveObjectLocked path.
		live := tx.store.liveObjectLocked(objID)
		if live == nil {
			tx.objects.set(objID, nil)
			return types.E_INVIND
		}
		// obj's relationship facets are overwritten in place below. It must be a
		// txn-private copy: clone from live when nothing is cached, else privatize the
		// cached alias. privatizeCached is lock-free, so it is safe under the RLock
		// held above (mutableObject must NOT be used here — it would nest the RLock).
		obj := tx.objects.value(objID)
		if obj == nil {
			obj = tx.privatizeCached(objID, live)
		} else if tx.owned[objID] == 0 {
			obj = tx.privatizeCached(objID, obj)
		}
		// A published image's parents, children, contents and child sets are
		// immutable: writers replace them whole (orderedEdges.edit and
		// applyContentsDeltas copy, attachChildToParentsLocked and ChangeParents
		// clone chparentChildren) or edit a clone (renumber), so the view
		// shares live's instead of copying them.
		obj.location = live.location
		obj.parents = live.parents
		obj.children = live.children
		obj.contents = live.contents
		obj.anonymousChildren = live.anonymousChildren
		obj.chparentChildren = live.chparentChildren
		obj.relationshipVersion = live.relationshipVersion
		obj.parentsVersion = live.parentsVersion
		obj.childrenVersion = live.childrenVersion
		tx.relationshipReads.set(objID, live.relationshipVersion)
		if _, read := tx.parentsReads.get(objID); read {
			tx.parentsReads.set(objID, live.parentsVersion)
		}
		if _, read := tx.locationReads.get(objID); read {
			tx.locationReads.set(objID, readLocation(live))
		}
		if _, read := tx.childrenReads.get(objID); read {
			tx.childrenReads.set(objID, live.childrenVersion)
		}
	}
	return types.E_NONE
}

func (tx *StoreTxn) ForgetObject(objID types.ObjID) {
	if tx == nil || tx.direct {
		return
	}
	// Rebinds tx.objects[objID] and drops read marks without marking it owned.
	tx.invalidateResolveCaches()
	tx.objects.set(objID, nil)
	tx.scalarReads.remove(objID)
	tx.existenceReads.remove(objID)
	tx.relationshipReads.remove(objID)
	tx.parentsReads.remove(objID)
	tx.locationReads.remove(objID)
	tx.childrenReads.remove(objID)
	tx.propertyScans.remove(objID)
	tx.propertyShapeScans.remove(objID)
	tx.verbScans.remove(objID)
	for key := range tx.propertyReads.all {
		if key.objID == objID {
			tx.propertyReads.remove(key)
		}
	}
	for key := range tx.accessReads.all {
		if key.objID == objID {
			tx.accessReads.remove(key)
		}
	}
	for key := range tx.propertyWrites {
		if key.objID == objID {
			delete(tx.propertyWrites, key)
		}
	}
	for key := range tx.verbReads.all {
		if key.objID == objID {
			tx.verbReads.remove(key)
		}
	}
	if st := tx.staged; st != nil {
		delete(st.scalarWrites, objID)
		delete(st.relationshipWrites, objID)
		for key := range st.propertyDefines {
			if key.objID == objID {
				delete(st.propertyDefines, key)
			}
		}
		for key := range st.propertyDefinitionDeletes {
			if key.objID == objID {
				delete(st.propertyDefinitionDeletes, key)
			}
		}
		for key := range st.propertyRenames {
			if key.objID == objID {
				delete(st.propertyRenames, key)
			}
		}
		for key := range st.propertyDeletes {
			if key.objID == objID {
				delete(st.propertyDeletes, key)
			}
		}
		for key := range st.verbWrites {
			if key.objID == objID {
				delete(st.verbWrites, key)
			}
		}
		keptDeletes := st.verbDeletes[:0]
		for _, deletion := range st.verbDeletes {
			if deletion.objID != objID {
				keptDeletes = append(keptDeletes, deletion)
			}
		}
		st.verbDeletes = keptDeletes
	}
}

// MoveStagedObjectWrites transfers the object's pending non-topology writes
// before ForgetObject drops its old identity. Renumber has already published
// the live topology, so those writes must follow the adopted object.
func (tx *StoreTxn) MoveStagedObjectWrites(oldID, newID types.ObjID) {
	if tx == nil || tx.direct || oldID == newID {
		return
	}
	tx.invalidateResolveCaches()
	for key, write := range tx.propertyWrites {
		owner := renumberOwner(write.prop.owner, oldID, newID)
		if write.hasOrig {
			write.orig.owner = renumberOwner(write.orig.owner, oldID, newID)
		}
		if owner != write.prop.owner {
			write.prop.owner = owner
			tx.rewriteStagedPropertyOwner(key, owner)
		}
	}
	// Move keys after rewriting owners. A key inserted during a map range
	// may be visited again, and rewriting a moved owner twice clears it.
	for key, write := range tx.propertyWrites {
		if key.objID != oldID {
			continue
		}
		delete(tx.propertyWrites, key)
		key.objID = newID
		lazySet(&tx.propertyWrites, key, write)
	}
	if st := tx.staged; st != nil {
		for id, write := range st.scalarWrites {
			if owner := renumberOwner(write.owner, oldID, newID); write.ownerSet && owner != write.owner {
				write.owner = owner
				st.scalarWrites[id] = write
				if view := tx.objects.value(id); view != nil {
					view.owner = owner
				}
			}
		}
		if write, ok := st.scalarWrites[oldID]; ok {
			delete(st.scalarWrites, oldID)
			st.scalarWrites[newID] = write
		}
		for key, write := range st.verbWrites {
			if key.objID != oldID {
				continue
			}
			delete(st.verbWrites, key)
			key.objID = newID
			lazySet(&st.verbWrites, key, write)
		}
		for key, prop := range st.propertyDefines {
			if owner := renumberOwner(prop.prop.owner, oldID, newID); owner != prop.prop.owner {
				prop.prop.owner = owner
				st.propertyDefines[key] = prop
				tx.rewriteStagedPropertyOwner(key, owner)
			}
		}
		for key, prop := range st.propertyDefines {
			if key.objID != oldID {
				continue
			}
			delete(st.propertyDefines, key)
			key.objID = newID
			lazySet(&st.propertyDefines, key, prop)
		}
		for key, actualName := range st.propertyDefinitionDeletes {
			if key.objID != oldID {
				continue
			}
			delete(st.propertyDefinitionDeletes, key)
			key.objID = newID
			lazySet(&st.propertyDefinitionDeletes, key, actualName)
		}
		for key, rename := range st.propertyRenames {
			if key.objID != oldID {
				continue
			}
			delete(st.propertyRenames, key)
			key.objID = newID
			lazySet(&st.propertyRenames, key, rename)
		}
		for key, actualName := range st.propertyDeletes {
			if key.objID != oldID {
				continue
			}
			delete(st.propertyDeletes, key)
			key.objID = newID
			lazySet(&st.propertyDeletes, key, actualName)
		}
	}
}

func (tx *StoreTxn) rewriteStagedPropertyOwner(key propertyWriteKey, owner types.ObjID) {
	// Staging already made the slots private. A forgotten binding is restored
	// from the amended write set when the moved object is adopted.
	if view := tx.objects.value(key.objID); view != nil {
		if prop, ok := view.properties.lookup(key.name); ok {
			prop.owner = owner
			view.properties.put(key.name, prop)
		}
	}
}

// adoptRenumberVersion carries only dependencies on the version that renumber
// replaced. A prior concurrent change must still invalidate this transaction.
func adoptRenumberVersion[K comparable](reads *flatReads[K, uint64], key K, view, before, after uint64) uint64 {
	if view != before {
		return view
	}
	if version, read := reads.get(key); read {
		if version != before {
			return view
		}
		reads.set(key, after)
	}
	return after
}

// adoptRenumberOwnersLocked overlays only the owners changed by this operation.
// Keep the snapshot's values, code, and unrelated facets, including staged
// values and code. Staged owners are rewritten separately from their write set.
func (tx *StoreTxn) adoptRenumberOwnersLocked(live *Object, rewrite func(types.ObjID) types.ObjID, ts uint64) {
	if tx.live() {
		return
	}
	id := live.id
	var view *Object
	bindView := func() bool {
		if view != nil {
			return true
		}
		base, cached := tx.objects.get(id)
		if !cached {
			base = tx.objectLocked(id)
		}
		if !validLiveObject(base) {
			return false
		}
		view = cloneObjectForReadTxn(base)
		tx.objects.set(id, view)
		lazySet(&tx.owned, id, facetsAll)
		return true
	}
	if owner := rewrite(live.owner); owner != live.owner {
		if !bindView() {
			return
		}
		if st := tx.staged; st == nil || !st.scalarWrites[id].ownerSet {
			view.owner = rewrite(view.owner)
		}
		view.scalarVersion = adoptRenumberVersion(&tx.scalarReads, id, view.scalarVersion, live.scalarVersion, ts)
	}
	for index, verb := range live.verbList {
		owner := rewrite(verb.owner)
		if owner == verb.owner {
			continue
		}
		if !bindView() {
			return
		}
		view.verbVersion = adoptRenumberVersion(&tx.verbScans, id, view.verbVersion, live.verbVersion, ts)
		var local *Verb
		if index < len(view.verbList) && view.verbList[index].id == verb.id {
			local = view.verbList[index]
		} else {
			local = view.verbByID(verb.id)
		}
		if local != nil {
			local.owner = rewrite(local.owner)
			key := verbKey{objID: id, id: verb.id}
			local.version = adoptRenumberVersion(&tx.verbReads, key, local.version, verb.version, ts)
		}
	}
	for name, prop := range live.properties.all() {
		owner := rewrite(prop.owner)
		if owner == prop.owner {
			continue
		}
		if !bindView() {
			return
		}
		view.propertyVersion = adoptRenumberVersion(&tx.propertyScans, id, view.propertyVersion, live.propertyVersion, ts)
		if local, ok := view.properties.lookup(name); ok {
			if tx.propertyWrites[propertyWriteKey{objID: id, name: name}] == nil {
				local.owner = rewrite(local.owner)
			}
			key := propertyReadKey{objID: id, name: name}
			local.version = adoptRenumberVersion(&tx.propertyReads, key, local.version, prop.version, ts)
			view.properties.put(name, local)
			if read, ok := tx.accessReads.get(key); ok && read.owner == prop.owner {
				read.owner = owner
				tx.accessReads.set(key, read)
			}
		}
	}
}

// ApplyStagedObjectWrites restores read-your-writes after adopting a live image:
// it replays the object's staged writes on the txn's private view with the
// commit's applier. The view keeps the object versions it adopted, because later
// reads record those and the commit validates them against the live image. The
// verb versions the replay stamps are never recorded: a read of a staged verb
// records no version (markVerbRead).
func (tx *StoreTxn) ApplyStagedObjectWrites(objID types.ObjID) {
	if tx == nil || tx.direct {
		return
	}
	tx.invalidateResolveCaches()
	obj := tx.objects.value(objID)
	if !validLiveObject(obj) {
		return
	}
	writes := tx.writesByObject()
	w := writes.get(objID)
	if w == nil {
		return
	}
	// The replay writes every facet of the view in place; privatize first so an
	// aliased shared image is never written. Lock-free: no store.mu held here.
	if tx.owned[objID] == 0 {
		obj = tx.privatizeCached(objID, obj)
	}
	tx.ownFacets(objID, obj, facetsAll)
	adopted := *obj
	applyHeadWrites(obj, w, tx.renamesOf(objID), tx.readTS)
	tx.replayTailWrites(obj, w)
	obj.scalarVersion = adopted.scalarVersion
	obj.relationshipVersion = adopted.relationshipVersion
	obj.parentsVersion = adopted.parentsVersion
	obj.childrenVersion = adopted.childrenVersion
	obj.propertyVersion = adopted.propertyVersion
	obj.propertyShapeVersion = adopted.propertyShapeVersion
	obj.verbVersion = adopted.verbVersion
}

// replayTailWrites replays w on obj, a private view holding the live property
// slots. Each slot keeps its live version, and becomes its write's orig: a
// later write that restores orig is dropped (stagePropertySlot), and a read of
// the slot then records that version.
func (tx *StoreTxn) replayTailWrites(obj *Object, w *objectWrites) {
	for _, key := range w.props {
		write := tx.propertyWrites[key]
		write.orig, write.hasOrig = obj.properties.lookup(key.name)
	}
	tx.applyTailWrites(obj, w, tx.readTS, true)
	for _, key := range w.props {
		if write := tx.propertyWrites[key]; write.hasOrig {
			slot, _ := obj.properties.lookup(key.name)
			slot.version = write.orig.version
			obj.properties.put(key.name, slot)
		}
	}
}

// FlushStagedToLive applies this txn's staged decentralized writes to the LIVE store
// immediately and clears them, so a subsequent COARSE builtin that reads/mutates the
// live store mid-task (renumber/chparent/add_verb) sees them instead of stale live
// state. It also drops the object read set: the task has now mutated the live store, so it is
// non-isolated (Toast-like) and its eventual coarse commit must not conflict on reads
// taken against the pre-flush snapshot. Transactions with WAIF dependencies first
// validate their complete read set; other coarse flushes retain their established
// immediate-mutation semantics. WAIF dependencies survive with own writes rebased.
// The complete operation
// footprint is still preflighted before any publication, including allocated-id
// occupancy. Exact verb deletion is rejected because it must cross a validating
// CommitAndRenew boundary. No-op if nothing is staged.
func (tx *StoreTxn) FlushStagedToLive() types.ErrorCode {
	if tx.RequireReadTracking() {
		return types.E_INVARG
	}
	if tx == nil || tx.direct {
		return types.E_NONE
	}
	if tx.terminalErr != types.E_NONE {
		return tx.terminalErr
	}
	if !tx.hasStagedWrites() {
		return types.E_NONE
	}
	if tx.staged != nil && len(tx.staged.verbDeletes) > 0 {
		// Exact verb deletion depends on scalar and ordered-list generations.
		// Its coarse boundary must use CommitAndRenew so the ordinary commit path
		// validates the complete read set before publishing anything.
		return tx.markTerminal(types.E_INVARG)
	}
	tx.validationFail = false
	// A flush publishes the staged values as they are; a keyed write publishes
	// its whole view, as any staged write does here.
	tx.degradeMapKeysVia(DegradeFlush)
	// This path publishes staged WAIF images without replaying deltas.
	for _, image := range tx.waifs {
		for name := range image.projection {
			image.observe(name)
		}
	}
	writes := tx.writesByObject()
	tx.store.mu.Lock()
	errCode := types.E_NONE
	if len(tx.waifs) != 0 || tx.hasRecycledReads() {
		errCode = tx.validateReadsLocked()
	} else {
		if tx.meta != nil {
			tx.meta.conflicts = tx.meta.conflicts[:0]
		}
		tx.validatePlayerReadLocked(&errCode)
	}
	if errCode != types.E_NONE {
		tx.lostValidation()
		tx.store.mu.Unlock()
		return errCode
	}
	if errCode := tx.preflightStagedToLiveLocked(&writes); errCode != types.E_NONE {
		tx.store.mu.Unlock()
		return tx.markTerminal(errCode)
	}
	// Only a successful preflight may discard the old memo/view bookkeeping.
	// A failure must leave the task's complete private view available to its
	// builtin error handler.
	tx.invalidateResolveCaches()
	var recycledByFlush map[types.ObjID]bool
	if tx.staged != nil && len(tx.staged.recycleWrites) > 0 {
		recycledByFlush = make(map[types.ObjID]bool, len(tx.staged.recycleWrites))
		for id := range tx.staged.recycleWrites {
			recycledByFlush[id] = true
		}
	}
	ts := tx.store.clock.Load() + 1
	tx.adoptPlayerSetChange(ts)
	tx.publishStagedLocked(&writes, ts, true, nil)
	tx.store.recordPublished(&writes, nil, nil)
	tx.store.mu.Unlock()

	// Drop pre-flush dependencies together. Subsequent reads allocate only the
	// maps they need through lazySet.
	clear(tx.propertyReads.small)
	clear(tx.accessReads.small)
	tx.objectReadSet = objectReadSet{}
	if tx.meta != nil {
		tx.meta.verbMemoSeen = nil
		tx.meta.recycledReads = nil
	}

	// Drop the object cache too: the flush advanced live (a staged property define bumped
	// the definer's version), but the cache still holds the pre-flush images. A post-flush
	// read served from the stale cache would record the OLD version, and the eventual coarse
	// commit would then validate that stale read against advanced live and self-conflict
	// (E_INVARG) forever. Re-fetching from live keeps post-flush reads coherent with the
	// state the task just installed. Staged writes are already applied, so no private
	// mutation is lost; tx.owned resets with it.
	// Refresh the object cache from CURRENT live (NOT the readTS snapshot). The flush
	// advanced live past this txn's readTS: a staged create/define is published at the
	// flush timestamp, which exceeds readTS. Two failures follow if the cache is left as
	// is or merely cleared:
	//   - Left as is, a post-flush read is served the pre-flush image and records the OLD
	//     version; the coarse commit then validates that stale read against advanced live
	//     and self-conflicts (E_INVARG) forever.
	//   - Cleared, a post-flush read re-resolves through objectLocked's readTS gate
	//     (objectVersion(live) <= readTS), which now MISSES the just-created object — so a
	//     freshly-created object reads back as invalid mid-task (E_INVIND).
	// Re-cloning each cached object from current live fixes both: created/written objects
	// stay visible at their new version, non-flushed objects re-clone at their unchanged
	// version. The task is already liveMutated (non-isolated), so seeing live as of the
	// flush is the correct Toast-like semantics. Staged writes are already applied, so no
	// private mutation is lost; owned resets with the fresh (unowned) copies.
	tx.store.mu.RLock()
	for id, cached := range tx.objects.all {
		// An anonymous object has no numbered slot. Refresh it from the anonymous
		// table only if this flush published writes to it, so a subsequent read
		// records the new version without adopting unrelated live changes.
		if cached != nil && cached.anonymous {
			if writes.get(id) != nil {
				tx.objects.set(id, cloneObjectForReadTxn(tx.store.liveObjectLocked(id)))
			}
			continue
		}
		if live := tx.store.load(id); live != nil {
			// A recycled tombstone is cached as such on purpose: dropping the entry
			// would let the next read re-resolve through the readTS gate, which
			// still sees the object as it was before this flush recycled it, and a
			// coarse builtin that then treats the resurrected object as valid dies
			// with E_INVIND deep inside its own reads instead of returning E_INVARG.
			tx.objects.set(id, cloneObjectForReadTxn(live))
		} else {
			tx.objects.remove(id)
		}
	}
	for id := range recycledByFlush {
		if _, cached := tx.objects.get(id); cached {
			continue
		}
		if live := tx.store.load(id); live != nil {
			tx.objects.set(id, cloneObjectForReadTxn(live))
		}
	}
	tx.store.mu.RUnlock()
	tx.owned = make(map[types.ObjID]objectFacets)
	return types.E_NONE
}
