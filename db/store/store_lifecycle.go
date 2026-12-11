package store

import (
	"fmt"
	"github.com/MongooseMoo/barn/types"
	"slices"
	"weak"
)

// createAnonymous creates an anonymous object as a child of parents, owned by owner.
func (s *Store) createAnonymous(parents []types.ObjID, owner types.ObjID) (types.ObjID, types.ErrorCode) {
	s.mu.Lock()
	defer s.mu.Unlock()

	newID, errCode := s.allocateAnonymousID()
	if errCode != types.E_NONE {
		return types.ObjNothing, errCode
	}
	ts := s.bumpClockLocked()
	if owner == types.ObjNothing {
		owner = newID
	}

	obj := NewObject(newID, owner)
	obj.parents = append([]types.ObjID(nil), parents...)
	obj.anonymous = true
	// Record that an anonymous object was created so the orphan-anon GC
	// fast-path can detect creations since a task's floor without s.mu.
	s.anonCreations.Add(1)
	obj.properties = s.copyInheritedPropertiesLocked(obj.parents, obj.owner)
	s.shareCreatedProperties(obj.properties)
	// The new object's inherited slots hold its parents' values, and the index
	// that tracks numbered holders does not see an anonymous one.
	for _, prop := range obj.properties.all() {
		s.MarkFinalizersEscaped(prop.value)
	}
	stampObjectAll(obj, ts)

	// Snapshot the numbered parents before attachChildToParentsLocked mutates
	// their children lists, so an in-flight read transaction keeps the pre-create
	// parent image (COW history).
	for _, parentID := range obj.parents {
		s.republishForMutation(s.load(parentID), ts)
	}
	// Anonymous objects live out-of-band in s.anonObjects, never in the
	// numbered directory (see the field comment in store_core.go and
	// AddAnonymous). This mirrors ToastStunt, where a live anonymous object
	// has id == NOTHING and is removed from the numbered objects[] array
	// (db_make_anonymous, db_objects.cc:449); it is only assigned an
	// above-max serialization id at dump time (dbpriv_assign_anonymous_object,
	// db_objects.cc:415). Routing runtime creation here keeps the planner, GC
	// scan, and serializer over a single set of anonymous objects, so a
	// runtime-created anon survives a checkpoint just like a loaded one.
	//
	// The identity comes from the anonymous counter (AnonymousIdentityBase), so
	// neither max_object() nor the next numbered create() moves.
	s.anonObjects[newID] = obj
	s.attachChildToParentsLocked(newID, obj.parents, true, false, ts)
	for _, parentID := range obj.parents {
		stampObjectRelationship(s.load(parentID), ts)
	}
	return newID, types.E_NONE
}

// NextID returns the next numbered id the allocator will hand out: one past the
// highest numbered id ever allocated. Recycled ids are not reused.
func (s *Store) NextID() types.ObjID {
	return s.highWater() + 1
}

// Recycle marks an object as recycled.
// Returns error if object doesn't exist or is already recycled.
func (s *Store) Recycle(id types.ObjID) error {
	return s.DirectTxn().RecycleLiveObject(id)
}

// RecycleLiveObject applies the coarse recycle path and preserves a prior
// player-set read across this transaction's own membership change.
func (tx *StoreTxn) RecycleLiveObject(id types.ObjID) error {
	s := tx.store
	s.mu.Lock()
	defer s.mu.Unlock()

	// Resolve through both maps so recycle() of a valid anonymous value (which
	// lives in s.anonObjects) finds it. The relationship cleanup below operates
	// over numbered relatives (an anon's parents are numbered; it has no
	// children/contents), so it is left numbered-structural.
	obj := s.liveObjectLocked(id)
	if obj == nil {
		if r := s.load(id); r != nil && r.recycled {
			return fmt.Errorf("object #%d already recycled", id)
		}
		if r := s.anonObjects[id]; (r != nil && r.recycled) || (r == nil && s.ids.anonymousIssued(id)) {
			return fmt.Errorf("object #%d already recycled", id)
		}
		return fmt.Errorf("object #%d does not exist", id)
	}

	// Keep the retired image live until its children's inherited slots are reseeded.

	outOfBand := s.anonObjects[id] == obj
	ts := s.bumpClockLocked()
	writable := s.relationshipWritableImages(ts)
	obj = writable(obj)
	s.noteWaifRootsChanged()
	s.noteResolutionShapeChanged()
	objParents := append([]types.ObjID(nil), obj.parents...)
	for _, childID := range obj.children {
		child := s.load(childID)
		if !validLiveObject(child) {
			continue
		}

		newChildParents := parentsAfterRecycle(child.parents, id, objParents)
		child = writable(child)
		oldChildParents := child.parents
		child.parents = newChildParents
		// Toast reparents each child through db_change_parents (bf_recycle,
		// objects.cc), so the child and its descendants lose the slots of the
		// properties the recycled object defined. Reseed while obj is still
		// live so its defined names count as lost ancestry.
		s.reseedInheritedPropertiesLocked(child, oldChildParents, ts, writable)
		stampObjectRelationship(child, ts)
		stampObjectProperties(child, ts)

		for _, newParentID := range objParents {
			newParent := s.load(newParentID)
			if validLiveObject(newParent) && !slices.Contains(newParent.children, childID) {
				newParent = writable(newParent)
				newParent.children = append(newParent.children, childID)
				newParent.childrenVersion = ts
				stampObjectRelationship(newParent, ts)
			}
		}
	}

	// Anonymous children have private read copies and live outside the numbered
	// directory. Reseed before retiring the old parent, just as for numbered children.
	var anonymousChildren []types.ObjID
	for _, childID := range obj.anonymousChildren.ids() {
		child := s.liveObjectLocked(childID)
		if !validLiveObject(child) {
			continue
		}
		oldParents := child.parents
		child.parents = parentsAfterRecycle(oldParents, id, objParents)
		s.reseedInheritedPropertiesLocked(child, oldParents, ts, writable)
		stampObjectRelationship(child, ts)
		stampObjectProperties(child, ts)
		stampObjectVerbs(child, ts)
		anonymousChildren = append(anonymousChildren, childID)
	}
	obj.anonymousChildren = anonymousChildSet{}

	for _, contentID := range obj.contents {
		content := s.load(contentID)
		if validLiveObject(content) {
			content = writable(content)
			content.location = types.ObjNothing
			stampObjectRelationship(content, ts)
		}
	}
	obj.contents = []types.ObjID{}

	if obj.location != types.ObjNothing {
		oldLoc := s.load(obj.location)
		if validLiveObject(oldLoc) {
			oldLoc = writable(oldLoc)
			oldLoc.contents = removeObjID(oldLoc.contents, id)
			stampObjectRelationship(oldLoc, ts)
		}
	}
	obj.location = types.ObjNothing

	obj.properties = newPropTable(0)

	for _, parentID := range obj.parents {
		parent := s.load(parentID)
		if validLiveObject(parent) {
			parent = writable(parent)
			if obj.anonymous {
				parent.anonymousChildren.remove(id)
			}
			for _, childID := range anonymousChildren {
				parent.anonymousChildren.add(childID)
			}
			if !outOfBand {
				removeNumberedChild(parent, id, ts)
			}
			stampObjectRelationship(parent, ts)
		}
	}

	// Mark as recycled and invalid
	if !obj.anonymous && isPlayerImage(obj) {
		tx.adoptPlayerSetChange(ts)
		s.playersChangeTS.Store(ts)
	}
	obj.recycled = true
	obj.flags = obj.flags.Set(FlagRecycled | FlagInvalid)
	stampObjectAll(obj, ts)
	if !outOfBand {
		s.dir.setLive(id, false)
	}

	// Track for potential reuse. An anonymous object's id is its permanent
	// identity (see AddAnonymous), so it is never reused.
	if !obj.anonymous {
		s.ids.recycled = append(s.ids.recycled, id)
	} else {
		s.forgetFinalizerTag(id)
		if outOfBand {
			delete(s.anonObjects, id)
			s.recordAnonymousRetirement(id, ts)
		}
	}
	s.refreshDirectRefs(id)

	return nil
}

// parentsAfterRecycle substitutes the retired parent's parents in place and
// keeps the first occurrence of each surviving parent.
func parentsAfterRecycle(parents []types.ObjID, retired types.ObjID, replacement []types.ObjID) []types.ObjID {
	result := make([]types.ObjID, 0, len(parents))
	seen := make(map[types.ObjID]bool)
	for _, parent := range parents {
		candidates := []types.ObjID{parent}
		if parent == retired {
			candidates = replacement
		}
		for _, candidate := range candidates {
			if !seen[candidate] {
				seen[candidate] = true
				result = append(result, candidate)
			}
		}
	}
	return result
}

// Recreate recreates a recycled object slot.
// Returns error if object is not recycled.
func (s *Store) Recreate(id types.ObjID, parent types.ObjID, owner types.ObjID) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Both a loaded empty slot and an in-memory tombstone must fall
	// inside the current numbered range. A reset may have shortened it.
	if id <= 0 || int64(id) > s.ids.max.Load() {
		return fmt.Errorf("object #%d does not exist", id)
	}
	obj := s.load(id)
	if obj != nil && !obj.recycled {
		return fmt.Errorf("object #%d is not recycled", id)
	}
	if parent != types.ObjNothing && !validLiveObject(s.load(parent)) {
		return fmt.Errorf("parent #%d is not valid", parent)
	}

	// Reset object to fresh state
	ts := s.bumpClockLocked()
	s.rememberObjectLocked(obj, ts)
	s.noteResolutionShapeChanged()
	newObj := NewObject(id, owner)
	if parent != types.ObjNothing {
		newObj.parents = []types.ObjID{parent}
	}
	newObj.properties = s.copyInheritedPropertiesLocked(newObj.parents, newObj.owner)
	s.shareCreatedProperties(newObj.properties)
	stampObjectAll(newObj, ts)

	s.publishLocked(id, newObj)
	s.ids.recycled = removeRecycledID(s.ids.recycled, id)
	if parent != types.ObjNothing {
		s.republishForMutation(s.load(parent), ts)
		s.attachChildToParentsLocked(id, newObj.parents, false, false, ts)
		stampObjectRelationship(s.load(parent), ts)
	}

	return nil
}

func removeRecycledID(ids []types.ObjID, id types.ObjID) []types.ObjID {
	for i, candidate := range ids {
		if candidate == id {
			return append(ids[:i], ids[i+1:]...)
		}
	}
	return ids
}

// All returns flat, read-only views of the non-recycled directory objects.
func (s *Store) All() []ObjectView {
	return s.allObjectViews(false)
}

// AllWithAnonymous includes the store's out-of-band anonymous objects.
func (s *Store) AllWithAnonymous() []ObjectView {
	return s.allObjectViews(true)
}

func (s *Store) allObjectViews(includeAnonymous bool) []ObjectView {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]ObjectView, 0, s.dir.len())
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if obj != nil && !obj.recycled {
			result = append(result, obj.view())
		}
		return true
	})
	if includeAnonymous {
		for _, obj := range s.anonObjects {
			if validLiveObject(obj) {
				result = append(result, obj.view())
			}
		}
	}
	return result
}

// Players returns all objects with the player flag set.
func (s *Store) Players() []types.ObjID {
	return s.DirectTxn().Players()
}

func isPlayerImage(obj *Object) bool {
	return obj != nil && !obj.recycled && obj.flags.Has(FlagUser)
}

// Players reads numbered player membership from the transaction's view.
func (tx *StoreTxn) Players() []types.ObjID {
	return slices.Clone(tx.playerListView().ids)
}

// PlayersList returns the immutable MOO list of numbered player objects.
func (tx *StoreTxn) PlayersList() types.Value {
	return tx.playerListView().list
}

type playerListSnapshot struct {
	changeTS uint64
	ids      []types.ObjID
	list     types.Value
}

func newPlayerList(ids []types.ObjID, changeTS uint64) playerListSnapshot {
	values := make([]types.Value, len(ids))
	for i, id := range ids {
		values[i] = types.NewObj(id)
	}
	return playerListSnapshot{changeTS: changeTS, ids: ids, list: types.NewList(values)}
}

func (tx *StoreTxn) playerListView() playerListSnapshot {
	s := tx.store
	changeTS := s.playersChangeTS.Load()
	cached := s.playerList.Load()
	if tx.direct {
		if cached != nil && cached.changeTS == changeTS && changeTS <= s.readTimestamp() {
			return *cached
		}
		// Pin the committed timestamp so concurrent numbered commits can
		// publish during the scan without exposing partial membership.
		snapshot := s.BeginSnapshot(0)
		defer snapshot.Release()
		return snapshot.playerListView()
	}
	if !tx.live() {
		tx.readPlayers = true
	}
	if tx.locked || tx.overlapsHold || tx.staged != nil || tx.liveMutated || changeTS > tx.readTS {
		return newPlayerList(tx.scanPlayers(), changeTS)
	}

	// Build from committed images only. The caller pins the history used by
	// the scan. A later generation can never reuse this result.
	if cached == nil || cached.changeTS != changeTS {
		view := StoreTxn{store: s, readTS: tx.readTS}
		built := newPlayerList(view.scanPlayers(), changeTS)
		if s.playersChangeTS.Load() == changeTS {
			s.playerList.CompareAndSwap(cached, &built)
		}
		cached = &built
	}
	// A transaction can explicitly adopt or forget live objects outside a
	// staged write. Use its existing view if one of those changes membership.
	for id, obj := range tx.objects {
		if _, member := slices.BinarySearch(cached.ids, id); member != isPlayerImage(obj) {
			return newPlayerList(tx.scanPlayers(), changeTS)
		}
	}
	return *cached
}

func (tx *StoreTxn) scanPlayers() []types.ObjID {
	s := tx.store
	if !tx.locked {
		s.mu.RLock()
		defer s.mu.RUnlock()
	}

	result := []types.ObjID{}
	s.dir.forEach(func(id types.ObjID, slot *objectSlot) bool {
		if tx.createdObject(id) != nil {
			return true
		}
		obj, cached := tx.objects[id]
		if !cached {
			obj = slot.ptr.Load()
			if !tx.live() && (obj == nil || objectVersion(obj) > tx.readTS) {
				obj = tx.objectLocked(id)
			}
		}
		if isPlayerImage(obj) {
			result = append(result, id)
		}
		return true
	})
	if tx.staged != nil && len(tx.staged.createdObjects) > 0 {
		for id := range tx.staged.createdObjects {
			if isPlayerImage(tx.objects[id]) {
				result = append(result, id)
			}
		}
		slices.Sort(result)
	}
	return result
}

// LowestFreeID finds the lowest available object ID.
// Checks recycled slots and gaps in the ID sequence.
func (s *Store) LowestFreeID() types.ObjID {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// First check for recycled slots (lowest first). ids.recycledMu guards against a
	// concurrent decentralized recycle append (also under store.mu.RLock).
	lowestRecycled := types.ObjID(-1)
	s.ids.recycledMu.Lock()
	for _, id := range s.ids.recycled {
		if (lowestRecycled == -1 || id < lowestRecycled) && s.numberedSlotFreeLocked(id) {
			lowestRecycled = id
		}
	}
	s.ids.recycledMu.Unlock()
	if lowestRecycled != -1 {
		return lowestRecycled
	}

	// Check for gaps in ID sequence (0 to ids.max)
	maxID := s.maxObjectID()
	for id := types.ObjID(0); id <= maxID; id++ {
		if s.numberedSlotFreeLocked(id) {
			return id
		}
	}

	// No gaps, use next sequential ID
	return maxID + 1
}

// numberedSlotFreeLocked reports whether the numbered ID can be reused.
// The caller holds s.mu for reading or writing.
func (s *Store) numberedSlotFreeLocked(id types.ObjID) bool {
	if obj := s.load(id); obj != nil {
		return obj.recycled
	}
	// An issued anonymous identity stays reserved after retirement.
	return !s.ids.anonymousIssued(id)
}

// Renumber moves an object from oldID to newID, updating all references.
// Returns an error if the object doesn't exist or newID is taken.
func (s *Store) Renumber(oldID, newID types.ObjID) error {
	return s.DirectTxn().RenumberLiveObject(oldID, newID)
}

// RenumberLiveObject applies the coarse renumber path and preserves a prior
// player-set read across this transaction's own membership change.
func (tx *StoreTxn) RenumberLiveObject(oldID, newID types.ObjID) error {
	s := tx.store
	s.mu.Lock()
	defer s.mu.Unlock()

	// Get the object to renumber
	obj := s.load(oldID)
	if obj == nil || obj.recycled {
		return fmt.Errorf("object #%d does not exist", oldID)
	}

	// If old and new are the same, nothing to do
	if oldID == newID {
		return nil
	}

	// Check new ID is available
	var recycledTarget *Object
	if existing := s.load(newID); existing != nil {
		if !existing.recycled {
			return fmt.Errorf("object #%d already exists", newID)
		}
		recycledTarget = existing
	}

	// Note: renumbering does NOT invalidate anonymous descendants in ToastStunt.

	// Owner rewrites can change slot versions. Materialize keyed dependencies
	// before carrying them over those changes.
	tx.degradeMapKeysVia(DegradeLiveMutation)

	// Update the object's ID
	ts := s.bumpClockLocked()
	if recycledTarget != nil {
		s.rememberObjectLocked(recycledTarget, ts)
	}
	s.rememberObjectLocked(obj, ts)
	s.noteWaifRootsChanged()
	s.noteResolutionShapeChanged()
	tombstone := NewObject(oldID, obj.owner)
	tombstone.recycled = true
	tombstone.flags = tombstone.flags.Set(FlagRecycled | FlagInvalid)
	stampObjectAll(tombstone, ts)
	// Publish a FRESH image at newID rather than mutating obj.id in place: a read
	// transaction that has aliased obj@oldID must never see its id change underfoot.
	// The old obj is retained immutably in history[oldID] by the remember above.
	renumbered := cloneObjectForReadTxn(obj)
	renumbered.id = newID
	stampObjectAll(renumbered, ts)
	// Validation keys property slots by object number and name. Two objects
	// can have matching slot versions from a shared inherited definition.
	// Reusing a number must invalidate reads of its previous occupant.
	for name, prop := range renumbered.properties.all() {
		prop.version = ts
		renumbered.properties.put(name, prop)
	}

	// Move in store
	if isPlayerImage(obj) {
		tx.adoptPlayerSetChange(ts)
	}
	s.publishLocked(oldID, tombstone)
	s.publishLocked(newID, renumbered)
	s.refreshDirectRefs(oldID)
	s.refreshDirectRefs(newID)

	// Update ids.recycled list - remove newID if present, add oldID
	newRecycled := []types.ObjID{}
	for _, rid := range s.ids.recycled {
		if rid != newID {
			newRecycled = append(newRecycled, rid)
		}
	}
	newRecycled = append(newRecycled, oldID)
	s.ids.recycled = newRecycled

	// rewriteOwner mirrors ToastStunt's owner-fix rule in db_renumber_object
	// (src/db_objects.cc:666-669, applied identically to verbdef owners at
	// 671-675 and propval owners at 679-683): an owner equal to the freed new id
	// is cleared to NOTHING, and an owner equal to the old id becomes the new id.
	rewriteOwner := func(owner types.ObjID) types.ObjID { return renumberOwner(owner, oldID, newID) }

	// No snapshot can register until this operation releases s.mu. Use one
	// floor throughout the walk and preserve only each pre-renumber image.
	floor := s.historyFloor()
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		other := slot.ptr.Load()
		if other == nil || other.recycled {
			return true
		}
		// The new ID already points at the fresh image created above.
		writable := other == renumbered || other.anonymous
		makeWritable := func() {
			if !writable {
				other = s.republishNumberedForMutation(other, ts)
				s.pruneObjectHistory(other.id, floor)
				writable = true
			}
		}

		// Update Parents
		for i, pid := range other.parents {
			if pid == oldID {
				makeWritable()
				other.parents[i] = newID
				stampObjectRelationship(other, ts)
			}
		}

		// Update Children
		for i, cid := range other.children {
			if cid == oldID {
				makeWritable()
				other.children[i] = newID
				other.childrenVersion = ts
				stampObjectRelationship(other, ts)
			}
		}

		// Update ChparentChildren
		if other.chparentChildren != nil {
			if other.chparentChildren[oldID] {
				makeWritable()
				delete(other.chparentChildren, oldID)
				other.chparentChildren[newID] = true
				stampObjectRelationship(other, ts)
			}
		}

		// Update Location
		if other.location == oldID {
			makeWritable()
			other.location = newID
			stampObjectRelationship(other, ts)
		}

		// Update Contents
		for i, cid := range other.contents {
			if cid == oldID {
				makeWritable()
				other.contents[i] = newID
				stampObjectRelationship(other, ts)
			}
		}

		// Fix owners of the object, its verbdefs and its propvals, matching
		// ToastStunt db_renumber_object (db_objects.cc:653-684). Snapshot and
		// re-stamp other under COW only when an owner reference actually changes.
		ownerTouched := other.owner == oldID || other.owner == newID
		if !ownerTouched {
			for _, v := range other.verbList {
				if v.owner == oldID || v.owner == newID {
					ownerTouched = true
					break
				}
			}
		}
		if !ownerTouched {
			for _, p := range other.properties.all() {
				if p.owner == oldID || p.owner == newID {
					ownerTouched = true
					break
				}
			}
		}
		if ownerTouched {
			if other != renumbered {
				tx.adoptRenumberOwnersLocked(other, rewriteOwner, ts)
			}
			makeWritable()
			if owner := rewriteOwner(other.owner); owner != other.owner {
				other.owner = owner
				stampObjectScalar(other, ts)
			}
			// A rewritten verb or slot gets a new version, as a committed write
			// of it does, so a transaction that read the old owner fails
			// validation instead of committing over the rewrite.
			for _, v := range other.verbList {
				if owner := rewriteOwner(v.owner); owner != v.owner {
					v.owner = owner
					stampVerb(v, ts)
					stampObjectVerbs(other, ts)
				}
			}
			if rewritePropertyOwners(other, rewriteOwner, ts) {
				other.propertyVersion = ts
			}
		}
		return true
	})

	// Fix references in anonymous objects as well. They live in s.anonObjects,
	// not the directory walked above, so without this an anonymous child of a
	// renumbered object keeps a stale parent id and property access through it
	// fails (E_PROPNF). Toast walks anonymous_objects in
	// db_renumber_object for the same reason (db_objects.cc:686-705); anonymous
	// objects carry no verbdefs, so only object/propval owners are rewritten for
	// ownership, alongside the structural parent/child/location/contents refs.
	//
	// An anonymous object is changed in place, as a commit writing it is
	// (ownImage), and each rewrite moves the versions an ordinary committed
	// write of that field moves, so a transaction that read the old value fails
	// validation.
	for _, anon := range s.anonObjects {
		if anon == nil {
			continue
		}
		tx.adoptRenumberOwnersLocked(anon, rewriteOwner, ts)
		relationship := replaceObjID(anon.parents, oldID, newID)
		if replaceObjID(anon.children, oldID, newID) {
			anon.childrenVersion = ts
			relationship = true
		}
		relationship = anon.anonymousChildren.replace(oldID, newID) || relationship
		if anon.chparentChildren != nil && anon.chparentChildren[oldID] {
			delete(anon.chparentChildren, oldID)
			anon.chparentChildren[newID] = true
			relationship = true
		}
		if anon.location == oldID {
			anon.location = newID
			relationship = true
		}
		relationship = replaceObjID(anon.contents, oldID, newID) || relationship
		if relationship {
			stampObjectRelationship(anon, ts)
		}
		if owner := rewriteOwner(anon.owner); owner != anon.owner {
			anon.owner = owner
			stampObjectScalar(anon, ts)
		}
		if rewritePropertyOwners(anon, rewriteOwner, ts) {
			anon.propertyVersion = ts
		}
	}

	return nil
}

func renumberOwner(owner, oldID, newID types.ObjID) types.ObjID {
	switch owner {
	case oldID:
		return newID
	case newID:
		return types.ObjNothing
	default:
		return owner
	}
}

// replaceObjID replaces every oldID in ids with newID in place and reports
// whether it replaced any.
func replaceObjID(ids []types.ObjID, oldID, newID types.ObjID) bool {
	replaced := false
	for i, id := range ids {
		if id == oldID {
			ids[i] = newID
			replaced = true
		}
	}
	return replaced
}

// rewritePropertyOwners rewrites the owner of each of obj's slots through
// rewrite and reports whether any changed. A changed slot gets version ts, as a
// committed write of the slot does (applyTailWrites), so a transaction that
// read the slot fails validation; the caller stamps the object's versions.
func rewritePropertyOwners(obj *Object, rewrite func(types.ObjID) types.ObjID, ts uint64) bool {
	changed := false
	for name, p := range obj.properties.all() {
		if owner := rewrite(p.owner); owner != p.owner {
			p.owner = owner
			p.version = ts
			obj.properties.put(name, p)
			changed = true
		}
	}
	return changed
}

// RegisterWaif registers a waif with its class object, and unregisters it when
// the waif is collected.
func (s *Store) RegisterWaif(classID types.ObjID, waif types.Value) {
	identity := waif.WaifIdentity()
	s.waifRegistryMu.Lock()
	if s.waifRegistry == nil {
		s.waifRegistry = make(map[types.ObjID]map[types.WaifIdentity]types.WeakWaif)
		s.waifRegistryStore = weak.Make(s)
	}

	waifs := s.waifRegistry[classID]
	if waifs == nil {
		waifs = make(map[types.WaifIdentity]types.WeakWaif)
		s.waifRegistry[classID] = waifs
	}

	if _, registered := waifs[identity]; registered {
		s.waifRegistryMu.Unlock()
		return
	}
	waifs[identity] = waif.WeakWaif()
	registry := s.waifRegistryStore
	s.waifRegistryMu.Unlock()

	types.AddWaifCleanup(waif, waifRegistration.remove, waifRegistration{
		store: registry, classID: classID, identity: identity,
	})
}

// The cleanup argument must not reach the WAIF. The Store can hold the WAIF
// through world state, so capture the weak Store handle.
type waifRegistration struct {
	store    weak.Pointer[Store]
	classID  types.ObjID
	identity types.WaifIdentity
}

func (registration waifRegistration) remove() {
	if s := registration.store.Value(); s != nil {
		s.unregisterWaif(registration.classID, registration.identity)
	}
}

func (s *Store) unregisterWaif(classID types.ObjID, identity types.WaifIdentity) {
	s.waifRegistryMu.Lock()
	defer s.waifRegistryMu.Unlock()
	waifs := s.waifRegistry[classID]
	delete(waifs, identity)
	if len(waifs) == 0 {
		delete(s.waifRegistry, classID)
	}
}

// WaifCount returns the total number of live waifs across all classes.
func (s *Store) WaifCount() int {
	s.waifRegistryMu.RLock()
	defer s.waifRegistryMu.RUnlock()

	count := 0
	for _, waifs := range s.waifRegistry {
		count += len(waifs)
	}
	return count
}

// WaifCountByClass returns a map of class ID to waif count.
func (s *Store) WaifCountByClass() map[types.ObjID]int {
	s.waifRegistryMu.RLock()
	defer s.waifRegistryMu.RUnlock()

	result := make(map[types.ObjID]int)
	for classID, waifs := range s.waifRegistry {
		if len(waifs) != 0 {
			result[classID] = len(waifs)
		}
	}
	return result
}

// WaifCountByOwner returns how many registered waifs that are still reachable
// have the given owner.
func (s *Store) WaifCountByOwner(owner types.ObjID) int {
	s.waifRegistryMu.RLock()
	defer s.waifRegistryMu.RUnlock()

	count := 0
	for _, waifs := range s.waifRegistry {
		for _, weak := range waifs {
			if waif, alive := weak.Value(); alive && waif.Owner() == owner {
				count++
			}
		}
	}
	return count
}
