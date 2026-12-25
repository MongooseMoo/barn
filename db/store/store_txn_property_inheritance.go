package store

import (
	"strings"

	"github.com/MongooseMoo/barn/types"
)

func (tx *StoreTxn) HasDuplicateDefinedPropertyAmong(ids []types.ObjID) (bool, types.ErrorCode) {
	seen := make(map[string]bool)
	for _, id := range ids {
		obj := tx.object(id)
		if !validLiveObject(obj) {
			return false, types.E_INVARG
		}
		tx.markPropertyScan(id, obj)
		for name, prop := range obj.properties.all() {
			if !prop.defined {
				continue
			}
			key := propertyNameKey(name)
			if seen[key] {
				return true, types.E_NONE
			}
			seen[key] = true
		}
	}
	return false, types.E_NONE
}

func (tx *StoreTxn) DefinedPropertyNamesInAncestry(objID types.ObjID) (map[string]bool, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	return tx.definedPropertyNamesInAncestry([]types.ObjID{objID}), types.E_NONE
}

func (tx *StoreTxn) definedPropertyNamesInAncestry(start []types.ObjID) map[string]bool {
	names := make(map[string]bool)
	visited := make(map[types.ObjID]bool)
	queue := append([]types.ObjID(nil), start...)

	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		if visited[currentID] || currentID == types.ObjNothing {
			continue
		}
		visited[currentID] = true

		current := tx.object(currentID)
		if !validLiveObject(current) {
			continue
		}
		tx.markPropertyScan(currentID, current)
		tx.markObjectParentsRead(currentID, current)
		for name, prop := range current.properties.all() {
			if prop.defined {
				names[propertyNameKey(name)] = true
			}
		}
		queue = append(queue, current.parents...)
	}

	return names
}

func (tx *StoreTxn) HasDefinedPropertyConflictWithAncestry(objID types.ObjID, parentIDs []types.ObjID) (bool, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return false, types.E_INVIND
	}
	tx.markPropertyScan(objID, obj)
	for _, parentID := range parentIDs {
		if !validLiveObject(tx.object(parentID)) {
			return false, types.E_INVARG
		}
	}

	ancestorNames := tx.definedPropertyNamesInAncestry(parentIDs)
	for name, prop := range obj.properties.all() {
		if prop.defined && ancestorNames[propertyNameKey(name)] {
			return true, types.E_NONE
		}
	}
	return false, types.E_NONE
}

// HasChparentPropertyConflict reports whether objID, or an object in its
// numbered or anonymous subtree, defines a property that parentIDs or their
// ancestors define: chparent's and chparents' property conflict (E_INVARG).
// It walks the new ancestry once for both the object and its descendants,
// recording the reads HasDefinedPropertyConflictWithAncestry,
// DefinedPropertyNamesInAncestry and HasChparentDescendantPropertyConflict
// would record together.
func (tx *StoreTxn) HasChparentPropertyConflict(objID types.ObjID, parentIDs []types.ObjID) (bool, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return false, types.E_INVIND
	}
	tx.markPropertyScan(objID, obj)
	for _, parentID := range parentIDs {
		if !validLiveObject(tx.object(parentID)) {
			return false, types.E_INVARG
		}
	}
	names := tx.definedPropertyNamesInAncestry(parentIDs)
	for name, prop := range obj.properties.all() {
		if prop.defined && names[propertyNameKey(name)] {
			return true, types.E_NONE
		}
	}
	return tx.HasChparentDescendantPropertyConflict(objID, names)
}

func (tx *StoreTxn) HasChparentDescendantPropertyConflict(objID types.ObjID, names map[string]bool) (bool, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return false, types.E_INVIND
	}
	if len(names) == 0 {
		return false, types.E_NONE
	}

	definesConflictingProperty := func(current *Object) bool {
		tx.markPropertyScan(current.id, current)
		for name, prop := range current.properties.all() {
			if prop.defined && names[propertyNameKey(name)] {
				return true
			}
		}
		return false
	}

	visited := make(map[types.ObjID]bool)
	var check func(*Object) bool
	check = func(current *Object) bool {
		if visited[current.id] {
			return false
		}
		visited[current.id] = true
		if current != obj && definesConflictingProperty(current) {
			return true
		}
		tx.markObjectRelationshipRead(current.id, current)
		for _, childID := range current.children.ids() {
			child := tx.object(childID)
			if validLiveObject(child) && check(child) {
				return true
			}
		}
		return false
	}

	if check(obj) {
		return true, types.E_NONE
	}
	// Toast checks the numbered subtree and the moved object's anonymous
	// children separately. Only definitions participate, including for anon.
	anonymousChildren, errCode := tx.AnonymousChildren(objID)
	if errCode != types.E_NONE {
		return false, errCode
	}
	for _, childID := range anonymousChildren {
		if child := tx.object(childID); validLiveObject(child) && definesConflictingProperty(child) {
			return true, types.E_NONE
		}
	}
	return false, types.E_NONE
}

// ReseedInheritedProperties brings the txn's view of objID, whose parents were
// oldParents, and of every descendant of objID up to the live reseed that
// Store.ChangeParents has done. Each takes its live property table, and the
// slots this txn wrote or deleted are replayed on it where the reseed kept
// them; the rest are dropped. The commit publishes only those.
func (tx *StoreTxn) ReseedInheritedProperties(objID types.ObjID, oldParents []types.ObjID) types.ErrorCode {
	if tx.direct {
		return types.E_NONE
	}
	if tx.store == nil {
		return types.E_INVARG
	}
	tx.invalidateResolveCaches()
	object := func(id types.ObjID) *Object {
		if o := tx.object(id); validLiveObject(o) {
			return o
		}
		return nil
	}
	// The subtree the live reseed rewrote, walked without caching it in the txn.
	tx.store.mu.RLock()
	subtree, inSubtree := inheritanceSubtree(objID, func(id types.ObjID) *Object {
		if o := tx.store.liveObjectLocked(id); validLiveObject(o) {
			return o
		}
		return nil
	})
	tx.store.mu.RUnlock()
	staged := make(map[types.ObjID]*objectWrites)
	at := func(id types.ObjID) *objectWrites {
		if staged[id] == nil {
			staged[id] = &objectWrites{}
		}
		return staged[id]
	}
	for key := range tx.propertyReads.all {
		if inSubtree.has(key.objID) {
			tx.propertyReads.remove(key)
		}
	}
	for key := range tx.propertyWrites {
		if inSubtree.has(key.objID) {
			at(key.objID).props = append(at(key.objID).props, key)
		}
	}
	if tx.staged != nil {
		for key, actualName := range tx.staged.propertyDeletes {
			if inSubtree.has(key.objID) {
				at(key.objID).propDeletes = append(at(key.objID).propDeletes, actualName)
			}
		}
	}

	for _, id := range subtree {
		tx.store.mu.RLock()
		live := tx.store.liveObjectLocked(id)
		if !validLiveObject(live) {
			tx.store.mu.RUnlock()
			return types.E_INVIND
		}
		obj, cached := tx.objects.get(id)
		if staged[id] != nil || (cached && obj != nil && (tx.owned[id] != 0 || !sameOutsideProperties(obj, live))) {
			// The txn's view of an object it has read keeps its other facets
			// and takes the live slots; its staged writes are replayed below,
			// and they change only the properties.
			if obj == nil {
				obj = tx.privatizeCached(id, live)
			} else if tx.owned[id] == 0 {
				obj = tx.privatizeCached(id, obj)
			}
			obj.properties = live.properties.clone()
			tx.owned[id] |= facetProperties
			obj.propertyVersion = live.propertyVersion
			obj.propertyShapeVersion = live.propertyShapeVersion
		} else {
			// Published images are immutable, so the txn reads the live one
			// directly, as objectLocked does. A view it had read differs from
			// it only in its properties.
			obj = live
			tx.objects.set(id, obj)
		}
		tx.store.mu.RUnlock()
		tx.propertyScans.set(id, obj.propertyVersion)
		tx.propertyShapeScans.set(id, obj.propertyShapeVersion)

		w := staged[id]
		if w == nil {
			continue
		}
		tx.dropStagedSlotsNotKept(obj, w, objID, oldParents, object)
		// The replay stamps versions a read of a staged slot never records; the
		// view keeps the live ones it adopted (as ApplyStagedObjectWrites does).
		version, shapeVersion := obj.propertyVersion, obj.propertyShapeVersion
		applyPropertyDeletes(obj, w, tx.readTS)
		tx.applyTailWrites(obj, w, tx.readTS, true)
		obj.propertyVersion, obj.propertyShapeVersion = version, shapeVersion
	}
	return types.E_NONE
}

// sameOutsideProperties reports whether a and b are the same image of an object
// apart from its properties.
func sameOutsideProperties(a, b *Object) bool {
	return a.scalarVersion == b.scalarVersion && a.relationshipVersion == b.relationshipVersion && a.verbVersion == b.verbVersion
}

// dropStagedSlotsNotKept removes from w, and from the txn, the staged writes and
// deletes of obj's slots that the reseed did not keep: obj keeps the slots it
// defines and those of ancestors in both its old and new ancestry.
func (tx *StoreTxn) dropStagedSlotsNotKept(obj *Object, w *objectWrites, moved types.ObjID, movedOldParents []types.ObjID, object func(types.ObjID) *Object) {
	kept := keptInheritedNames(obj.id, moved, movedOldParents, object)
	keeps := func(key string) bool {
		if prop, ok := obj.properties.lookup(key); ok && prop.defined {
			return true
		}
		return kept[key]
	}
	props := w.props[:0]
	for _, key := range w.props {
		if keeps(key.name) {
			props = append(props, key)
		} else {
			delete(tx.propertyWrites, key)
		}
	}
	w.props = props
	deletes := w.propDeletes[:0]
	for _, actualName := range w.propDeletes {
		key := propertyWriteKey{objID: obj.id, name: propertyNameKey(actualName)}
		if keeps(key.name) {
			deletes = append(deletes, actualName)
		} else if tx.staged != nil {
			delete(tx.staged.propertyDeletes, key)
		}
	}
	w.propDeletes = deletes
}

func (tx *StoreTxn) copyInheritedProperties(parents []types.ObjID, owner types.ObjID) propTable {
	return tx.store.copyInheritedProperties(parents, owner, func(id types.ObjID) *Object {
		current := tx.object(id)
		if validLiveObject(current) {
			tx.markPropertyScan(id, current)
		}
		return current
	})
}

// walkPropertyDescendants visits each reachable numbered child once, and visits
// its anonymous children when the operation also affects their inherited slots.
func (tx *StoreTxn) walkPropertyDescendants(objID types.ObjID, anonymous bool, visit func(types.ObjID, *Object) bool) bool {
	var scratch *plainScratch
	if tx.direct {
		scratch = directPlainScratch.Get().(*plainScratch)
		defer directPlainScratch.Put(scratch)
	} else {
		scratch = &tx.walkScratch().descendants
		if scratch.inUse {
			scratch = new(plainScratch)
		}
	}
	scratch.inUse = true
	defer func() { scratch.inUse = false }()
	scratch.visited.reset()
	scratch.visited.add(objID)
	scratch.stack = append(scratch.stack[:0], objID)
	for head := 0; head < len(scratch.stack); head++ {
		id := scratch.stack[head]
		obj := tx.object(id)
		if !validLiveObject(obj) {
			continue
		}
		tx.markObjectRelationshipRead(id, obj)
		for _, childID := range obj.children.ids() {
			if !scratch.visited.add(childID) {
				continue
			}
			if child := tx.object(childID); validLiveObject(child) {
				if visit(childID, child) {
					return true
				}
				scratch.stack = append(scratch.stack, childID)
			}
		}
		if anonymous {
			for _, anonID := range obj.anonymousChildren.ids() {
				if !scratch.visited.add(anonID) {
					continue
				}
				if anon := tx.object(anonID); validLiveObject(anon) && visit(anonID, anon) {
					return true
				}
			}
		}
	}
	return false
}

// propagateDefinedProperty stages the inherited slot and updates the task's
// private descendant views. The direct writer leaves propagation to publication.
func (tx *StoreTxn) propagateDefinedProperty(objID types.ObjID, name string, prop Property) {
	if tx.locked {
		return
	}
	canonical := propertyNameKey(name)
	tx.walkPropertyDescendants(objID, true, func(id types.ObjID, child *Object) bool {
		if old, exists := child.properties.lookup(canonical); exists {
			tx.markPropertyReadKey(id, canonical, old)
			if old.defined {
				return false
			}
		} else {
			tx.markPropertyScan(id, child)
		}
		override := inheritedSlot(prop, child.owner)
		child = tx.mutableFacetsOf(id, child, facetProperties)
		child.properties.put(canonical, override)
		key := propertyWriteKey{objID: id, name: canonical}
		if write := tx.propertyWrites[key]; write != nil {
			*write = propertyWrite{name: name, prop: override}
		} else {
			lazySet(&tx.propertyWrites, key, &propertyWrite{name: name, prop: override})
		}
		return false
	})
}

func (tx *StoreTxn) HasDefinedPropertyInDescendants(objID types.ObjID, name string) bool {
	canonical := propertyNameKey(name)
	return tx.walkPropertyDescendants(objID, false, func(id types.ObjID, child *Object) bool {
		if prop, exists := child.properties.lookup(canonical); exists {
			tx.markPropertyReadKey(id, canonical, prop)
			return prop.defined
		}
		tx.markPropertyScan(id, child)
		return false
	})
}

func (tx *StoreTxn) DeleteDefinedProperty(objID types.ObjID, name string) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.DeleteDefinedProperty(objID, name) })
	}
	tx.clearLastPropWrite()
	obj := tx.mutableFacets(objID, facetProperties)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	actualName, prop, ok := obj.properties.find(name)
	if !ok {
		tx.markPropertyScan(objID, obj)
		return types.E_PROPNF
	}
	tx.markPropertyRead(objID, actualName, prop)
	if !prop.defined {
		return types.E_PROPNF
	}

	obj.properties.remove(actualName)
	obj.propOrder = removeStringFold(obj.propOrder, actualName)
	if strings.HasPrefix(actualName, ":") {
		tx.invalidateWaifClasses()
	}
	if obj.propDefsCount > 0 {
		obj.propDefsCount--
	}

	key := propertyWriteKey{objID: objID, name: propertyNameKey(actualName)}
	st := tx.ensureStage()
	_, stagedDefine := st.propertyDefines[key]
	delete(st.propertyDefines, key)
	delete(tx.propertyWrites, key)
	if !stagedDefine {
		// A property this txn renamed is deleted under its published name.
		published, publishedKey := actualName, key
		if rename, renamed := st.propertyRenames[key]; renamed {
			delete(st.propertyRenames, key)
			published = rename.from
			publishedKey = propertyWriteKey{objID: objID, name: propertyNameKey(published)}
		}
		lazySet(&st.propertyDefinitionDeletes, publishedKey, published)
	}

	tx.removeInheritedProperty(objID, actualName, stagedDefine)
	return types.E_NONE
}

// renameInheritedProperty moves each descendant's inherited slot in the
// private view. The direct writer leaves the descendants to publication.
func (tx *StoreTxn) renameInheritedProperty(objID types.ObjID, from, to string, stagedDefine bool) {
	if tx.locked {
		return
	}
	oldName, newName := propertyNameKey(from), propertyNameKey(to)
	tx.walkPropertyDescendants(objID, true, func(id types.ObjID, obj *Object) bool {
		oldKey := propertyWriteKey{objID: id, name: oldName}
		newKey := propertyWriteKey{objID: id, name: newName}
		slot, ok := obj.properties.lookup(oldName)
		if !ok {
			tx.markPropertyScan(id, obj)
			delete(tx.propertyWrites, newKey)
			tx.stageInheritedPropertyDelete(newKey, to, stagedDefine)
			return false
		}
		tx.markPropertyReadKey(id, oldName, slot)
		if slot.defined {
			return false
		}
		obj = tx.mutableFacetsOf(id, obj, facetProperties)
		obj.properties.remove(oldName)
		obj.properties.put(newName, slot)
		delete(tx.propertyWrites, oldKey)
		tx.stageInheritedPropertyDelete(oldKey, oldName, stagedDefine)
		lazySet(&tx.propertyWrites, newKey, &propertyWrite{name: to, prop: slot})
		return false
	})
}

// removeInheritedProperty removes each descendant's inherited slot in the
// private view. The direct writer leaves the descendants to publication.
func (tx *StoreTxn) removeInheritedProperty(objID types.ObjID, name string, stagedDefine bool) {
	if tx.locked {
		return
	}
	canonical := propertyNameKey(name)
	st := tx.ensureStage()
	tx.walkPropertyDescendants(objID, true, func(id types.ObjID, child *Object) bool {
		prop, exists := child.properties.lookup(canonical)
		if !exists {
			tx.markPropertyScan(id, child)
			return false
		}
		tx.markPropertyReadKey(id, canonical, prop)
		if prop.defined {
			return false
		}
		child = tx.mutableFacetsOf(id, child, facetProperties)
		child.properties.remove(canonical)
		key := propertyWriteKey{objID: id, name: canonical}
		delete(st.propertyDefines, key)
		delete(tx.propertyWrites, key)
		tx.stageInheritedPropertyDelete(key, name, stagedDefine)
		return false
	})
}

func (tx *StoreTxn) stageInheritedPropertyDelete(key propertyWriteKey, name string, stagedDefine bool) {
	if stagedDefine && tx.inheritedSlotAbsentAtSnapshot(key) {
		return
	}
	lazySet(&tx.ensureStage().propertyDeletes, key, name)
}

func (tx *StoreTxn) inheritedSlotAbsentAtSnapshot(key propertyWriteKey) bool {
	// An adopted view can be newer than readTS, and anonymous slots do not
	// retain versioned images. Keep their deletes unless the baseline is known.
	if tx.liveMutated || key.objID >= AnonymousIdentityBase {
		return false
	}
	if created := tx.staged.createdObjects[key.objID]; created != nil {
		// The commit builds on the slots the object was created with.
		_, exists := created.properties.lookup(key.name)
		return !exists
	}
	shard := ptrShard(tx)
	tx.store.mu.RLockShard(shard)
	obj := tx.objectLocked(key.objID)
	tx.store.mu.RUnlockShard(shard)
	if !validLiveObject(obj) {
		return true
	}
	_, exists := obj.properties.lookup(key.name)
	return !exists
}
