package store

import (
	"cmp"
	"fmt"
	"github.com/MongooseMoo/barn/types"
	"slices"
)

// createAnonymous creates an anonymous object as a child of parents, owned by owner.
func (s *Store) createAnonymous(parents []types.ObjID, owner types.ObjID) (types.ObjID, types.ErrorCode) {
	s.mu.RLockShard(uintptr(owner))
	defer s.mu.RUnlockShard(uintptr(owner))
	s.commitMu.Lock()

	newID, errCode := s.allocateAnonymousID()
	if errCode != types.E_NONE {
		s.commitMu.Unlock()
		return types.ObjNothing, errCode
	}
	ts := s.clock.Load() + 1
	if owner == types.ObjNothing {
		owner = newID
	}
	s.owners.note(owner)

	obj := NewObject(newID, owner)
	obj.parents = append([]types.ObjID(nil), parents...)
	obj.anonymous = true
	// Toast's db_init_object gives only numbered objects an empty map.
	obj.lastMove = types.NewInt(0)
	obj.properties = s.copyInheritedPropertiesLocked(obj.parents, obj.owner)
	s.shareCreatedProperties(obj.properties)
	// Inherited slots are clear placeholders with no finalizers to escape.
	stampObjectAll(obj, ts)

	s.publishAnonymousMembership(obj, true, ts)
	return newID, types.E_NONE
}

// publishAnonymousMembership consumes the caller's commitMu lock and
// releases it after publishing, while the caller keeps a read shard. Build
// each numbered parent privately and publish the clock last, just as for a
// staged commit. Anonymous children use persistent membership sets and
// never change the numbered child list or the numbered high-water mark.
func (s *Store) publishAnonymousMembership(obj *Object, add bool, ts uint64) {
	var inline [1]objectWrites
	writes := writeSet{entries: inline[:0]}
	for _, id := range obj.parents {
		parent := s.load(id)
		if !validLiveObject(parent) || writes.get(id) != nil {
			continue
		}
		fresh := *parent
		if add {
			fresh.anonymousChildren.add(obj.id)
		} else {
			fresh.anonymousChildren.remove(obj.id)
		}
		stampObjectRelationship(&fresh, ts)
		writes.entries = append(writes.entries, objectWrites{id: id, old: parent, img: &fresh})
	}
	if add {
		s.anonObjects.insert(obj)
		s.anonCreations.Add(1)
	} else {
		s.forgetFinalizerTag(obj.id)
		s.recordAnonymousRetirement(obj.id, ts)
		s.anonObjects.remove(obj.id)
		s.noteWaifRootsChanged()
		// Preserve recycle's invalidation of both resolution memos before
		// the new timestamp becomes visible to snapshots.
		s.dispatch.shapeChangeTS.Store(ts)
		s.props.shapeChangeTS.Store(ts)
	}
	trim := s.publishObjectImages(&writes, ts)
	s.lastGap.Store(ts)
	s.clock.Store(ts)
	if s.recording() {
		c := &Change{Clock: ts, Steps: 1, Objects: []ChangedObject{{ID: obj.id}}}
		if add {
			c.Objects[0].Image = obj
		}
		s.recordObjects(c, &writes)
		s.record(c)
	}
	s.commitMu.Unlock()
	if !add {
		s.pruneAnonymousRetirements()
	}
	if trim {
		s.prunePublishedHistory(&writes)
	} else {
		s.pruneNumberedRetirements()
	}
}

// Anonymous objects normally have only numbered parents. Leave any extra
// edges on imported images to the general relationship repair below.
func (s *Store) recycleAnonymous(id types.ObjID) bool {
	s.mu.RLockShard(uintptr(id))
	defer s.mu.RUnlockShard(uintptr(id))
	s.commitMu.Lock()
	obj := s.anonObjects.load(id)
	if !validLiveObject(obj) || obj.children.len()+obj.contents.len()+obj.anonymousChildren.len() != 0 || obj.location != types.ObjNothing {
		s.commitMu.Unlock()
		return false
	}
	s.publishAnonymousMembership(obj, false, s.clock.Load()+1)
	return true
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
	if id >= AnonymousIdentityBase && s.recycleAnonymous(id) {
		return nil
	}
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
		if r := s.anonObjects.load(id); (r != nil && r.recycled) || (r == nil && s.ids.anonymousIssued(id)) {
			return fmt.Errorf("object #%d already recycled", id)
		}
		return fmt.Errorf("object #%d does not exist", id)
	}

	// Keep the retired image live until its children's inherited slots are reseeded.

	outOfBand := s.anonObjects.load(id) == obj
	ts := s.bumpClockLocked()
	writable := s.relationshipWritableImages(ts)
	obj = writable(obj)
	s.noteWaifRootsChanged()
	s.noteResolutionShapeChanged()
	objParents := obj.parents
	for _, childID := range obj.children.ids() {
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
		stampObjectParents(child, ts)
		stampObjectProperties(child, ts)
	}

	// Reseed anonymous children before retiring the old parent.
	var anonymousChildren []types.ObjID
	for _, childID := range obj.anonymousChildren.ids() {
		child := s.liveObjectLocked(childID)
		if !validLiveObject(child) {
			continue
		}
		child = writable(child)
		oldParents := child.parents
		child.parents = parentsAfterRecycle(oldParents, id, objParents)
		s.reseedInheritedPropertiesLocked(child, oldParents, ts, writable)
		stampObjectRelationship(child, ts)
		stampObjectParents(child, ts)
		stampObjectProperties(child, ts)
		stampObjectVerbs(child, ts)
		anonymousChildren = append(anonymousChildren, childID)
	}
	obj.anonymousChildren = anonymousChildSet{}

	for _, contentID := range obj.contents.ids() {
		content := s.load(contentID)
		if validLiveObject(content) {
			content = writable(content)
			content.location = types.ObjNothing
			stampObjectRelationship(content, ts)
		}
	}
	obj.contents = objectContents{}

	if obj.location != types.ObjNothing {
		oldLoc := s.load(obj.location)
		if validLiveObject(oldLoc) {
			oldLoc = writable(oldLoc)
			oldLoc.contents = newContents(oldLoc.contents.edit(contentsDelta{id: id}))
			stampObjectRelationship(oldLoc, ts)
		}
	}
	obj.location = types.ObjNothing

	obj.properties = newPropTable()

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
				s.replaceRecycledChild(parent, obj, ts)
			}
			stampObjectRelationship(parent, ts)
		}
	}

	// Mark as recycled and invalid
	if !obj.anonymous && isPlayerImage(obj) {
		tx.adoptPlayerSetChange(ts)
		s.setPlayerMembershipLocked(id, 0, ts)
	}
	obj.recycled = true
	obj.flags = obj.flags.Set(FlagRecycled | FlagInvalid)
	stampObjectAll(obj, ts)
	if !outOfBand {
		s.dir.setLive(id, false)
	}

	if obj.anonymous {
		s.forgetFinalizerTag(id)
		if outOfBand {
			s.anonObjects.remove(id)
			s.noteObjectChanged(id)
			s.recordAnonymousRetirement(id, ts)
			s.pruneAnonymousRetirements()
		}
	}
	s.refreshDirectRefs(id)

	return nil
}

// replaceRecycledChild keeps existing siblings in order, then appends the
// retired object's live children in order, skipping shared descendants.
// Only the incoming IDs need indexing, even for a very large parent.
func (s *Store) replaceRecycledChild(parent, retired *Object, ts uint64) {
	if retired.children.len() == 0 {
		removeNumberedChild(parent, retired.id, ts)
		return
	}
	incoming := retired.children.ids()
	pending := make(map[types.ObjID]bool, len(incoming))
	for _, id := range incoming {
		pending[id] = true
	}
	children := make([]types.ObjID, 0, parent.children.len()+len(incoming))
	changed := false
	for _, id := range parent.children.ids() {
		delete(pending, id)
		if id == retired.id {
			changed = true
			continue
		}
		children = append(children, id)
	}
	for _, id := range incoming {
		if pending[id] && id != retired.id && validLiveObject(s.load(id)) {
			children = append(children, id)
			delete(pending, id)
			changed = true
		}
	}
	if changed {
		parent.children = edgesFrom(children)
		parent.childrenVersion = ts
	}
}

// RecycleMayConflict reports whether one of children, whose parent is about to
// be recycled, has two ancestors that define one name. No object may move to
// parents that give it two (HasDuplicatePropertyInAncestry).
func (tx *StoreTxn) RecycleMayConflict(children []types.ObjID) bool {
	return slices.ContainsFunc(children, func(id types.ObjID) bool {
		obj := tx.object(id)
		return validLiveObject(obj) && len(obj.properties.shadowedNames()) > 0
	})
}

// ParentsAfterRecycle returns the parents child gets when its parent id is
// recycled.
func (tx *StoreTxn) ParentsAfterRecycle(child, id types.ObjID) []types.ObjID {
	return parentsAfterRecycle(tx.object(child).parents, id, tx.object(id).parents)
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
	s.owners.note(owner)
	newObj := NewObject(id, owner)
	if parent != types.ObjNothing {
		newObj.parents = []types.ObjID{parent}
	}
	newObj.properties = s.copyInheritedPropertiesLocked(newObj.parents, newObj.owner)
	s.shareCreatedProperties(newObj.properties)
	stampObjectAll(newObj, ts)

	s.publishLocked(id, newObj)
	if parent != types.ObjNothing {
		writable := s.relationshipWritableImages(ts)
		writable(s.load(parent))
		s.attachChildToParentsLocked(id, newObj.parents, false, false, ts)
		stampObjectRelationship(s.load(parent), ts)
	}

	return nil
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
		for slot := range s.anonObjects.all {
			obj := slot.ptr.Load()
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

// playerSince is the object's place in the order of players(), or 0 when it is
// not a player.
func playerSince(obj *Object) uint64 {
	if !isPlayerImage(obj) {
		return 0
	}
	return obj.playerSince
}

// playerEntry is a player and its place. Toast keeps its list of players in
// the order they became players (db_objects.cc all_users), not by number.
type playerEntry struct {
	id    types.ObjID
	since uint64
}

func comparePlayerOrder(a, b playerEntry) int {
	return cmp.Or(cmp.Compare(a.since, b.since), cmp.Compare(a.id, b.id))
}

func comparePlayerID(a playerEntry, id types.ObjID) int { return cmp.Compare(a.id, id) }

// setPlayerMembershipLocked records that id is a player since the given place,
// or with since 0 that it is none.
func (s *Store) setPlayerMembershipLocked(id types.ObjID, since, ts uint64) {
	s.players = slices.DeleteFunc(s.players, func(e playerEntry) bool { return e.id == id })
	if since != 0 {
		entry := playerEntry{id, since}
		i, _ := slices.BinarySearchFunc(s.players, entry, comparePlayerOrder)
		s.players = slices.Insert(s.players, i, entry)
	}
	s.playersChangeTS.Store(ts)
}

// Players reads numbered player membership from the transaction's view.
func (tx *StoreTxn) Players() []types.ObjID {
	players := tx.playerListView().players
	ids := make([]types.ObjID, len(players))
	for i, player := range players {
		ids[i] = player.id
	}
	return ids
}

// PlayersList returns the immutable MOO list of numbered player objects.
func (tx *StoreTxn) PlayersList() types.Value {
	return tx.playerListView().list
}

type playerListSnapshot struct {
	changeTS uint64
	players  []playerEntry // in the order of list
	byID     []playerEntry // only on the committed list, for since
	list     types.Value
}

func newPlayerList(players []playerEntry, changeTS uint64) playerListSnapshot {
	if !slices.IsSortedFunc(players, comparePlayerOrder) {
		slices.SortFunc(players, comparePlayerOrder)
	}
	values := make([]types.Value, len(players))
	for i, player := range players {
		values[i] = types.NewObj(player.id)
	}
	return playerListSnapshot{changeTS: changeTS, players: players, list: types.NewList(values)}
}

// since is id's place in the list, or 0.
func (l *playerListSnapshot) since(id types.ObjID) uint64 {
	if i, member := slices.BinarySearchFunc(l.byID, id, comparePlayerID); member {
		return l.byID[i].since
	}
	return 0
}

func (tx *StoreTxn) playerListView() playerListSnapshot {
	s := tx.store
	changeTS := s.playersChangeTS.Load()
	cached := s.playerList.Load()
	if tx.direct {
		if cached != nil && cached.changeTS == changeTS && changeTS <= s.readTimestamp() {
			return *cached
		}
		// Pin the committed timestamp so a concurrent publication cannot
		// expose partial membership.
		snapshot := s.BeginSnapshot(0)
		defer snapshot.Release()
		return snapshot.playerListView()
	}
	if !tx.live() {
		tx.readPlayers = true
	}
	if changeTS > tx.readTS {
		return newPlayerList(tx.scanPlayers(), changeTS)
	}

	if cached == nil || cached.changeTS != changeTS {
		players, current := tx.indexedPlayers(changeTS)
		if !current {
			return newPlayerList(tx.scanPlayers(), changeTS)
		}
		built := newPlayerList(players, changeTS)
		built.byID = slices.Clone(players)
		slices.SortFunc(built.byID, func(a, b playerEntry) int { return comparePlayerID(a, b.id) })
		if s.playersChangeTS.Load() == changeTS {
			s.playerList.CompareAndSwap(cached, &built)
		}
		cached = &built
	}
	return tx.overlayPlayers(*cached)
}

// Take a copy between publications, including commits that replace several
// slots together under playersMu while sharing the store read lock.
func (tx *StoreTxn) indexedPlayers(changeTS uint64) ([]playerEntry, bool) {
	s := tx.store
	if !tx.locked {
		s.mu.RLock()
		defer s.mu.RUnlock()
	}
	s.playersMu.Lock()
	defer s.playersMu.Unlock()
	if s.playersChangeTS.Load() != changeTS {
		return nil, false
	}
	return slices.Clone(s.players), true
}

func (tx *StoreTxn) overlayPlayers(base playerListSnapshot) playerListSnapshot {
	if tx.objects.len() == 0 {
		return base
	}
	// Keep the warm read cheap when only a few objects have been touched.
	if tx.objects.len() < len(base.players) {
		changed := false
		for id, obj := range tx.objects.all {
			if base.since(id) != playerSince(obj) {
				changed = true
				break
			}
		}
		if !changed {
			return base
		}
	}
	// Staged demotions, recycles and explicit forgets all change the
	// transaction's object binding. Copy only at the first difference.
	var players []playerEntry
	for i, player := range base.players {
		if obj, seen := tx.objects.get(player.id); seen && playerSince(obj) != player.since {
			if players == nil {
				players = make([]playerEntry, i, len(base.players))
				copy(players, base.players[:i])
			}
		} else if players != nil {
			players = append(players, player)
		}
	}
	// Only a staged flag write can add a player to this generation, even
	// for a newly created object. A later live change takes the history path.
	if tx.staged != nil {
		for id, w := range tx.staged.scalarWrites {
			obj := tx.objects.value(id)
			if !w.flagsSet || !isPlayerImage(obj) || obj.anonymous {
				continue
			}
			if base.since(id) == obj.playerSince {
				continue
			}
			if players == nil {
				players = make([]playerEntry, len(base.players), len(base.players)+1)
				copy(players, base.players)
			}
			players = append(players, playerEntry{id, obj.playerSince})
		}
	}
	if players == nil {
		return base
	}
	return newPlayerList(players, base.changeTS)
}

func (tx *StoreTxn) scanPlayers() []playerEntry {
	s := tx.store
	if !tx.locked {
		s.mu.RLock()
		defer s.mu.RUnlock()
	}

	var result []playerEntry
	s.dir.forEach(func(id types.ObjID, slot *objectSlot) bool {
		if tx.createdObject(id) != nil {
			return true
		}
		obj, cached := tx.objects.get(id)
		if !cached {
			obj = slot.ptr.Load()
			if !tx.live() && (obj == nil || objectVersion(obj) > tx.readTS) {
				obj = tx.objectLocked(id)
			}
		}
		if isPlayerImage(obj) {
			result = append(result, playerEntry{id, obj.playerSince})
		}
		return true
	})
	if tx.staged != nil {
		for id := range tx.staged.createdObjects {
			if obj := tx.objects.value(id); isPlayerImage(obj) {
				result = append(result, playerEntry{id, obj.playerSince})
			}
		}
	}
	return result
}

// LowestFreeID returns the first reusable number or the next sequential ID.
func (s *Store) LowestFreeID() types.ObjID {
	if id := s.NextRecycledID(0, false); id != types.ObjNothing {
		return id
	}
	return s.maxObjectID() + 1
}

// NextRecycledID searches inclusively, treating checkpoint holes and later
// recycles alike. Reserved slots remain visible to recycled_objects().
func (s *Store) NextRecycledID(start types.ObjID, protectWaifs bool) types.ObjID {
	var reserved map[types.ObjID]bool
	if protectWaifs {
		reserved = s.WaifSlots()
	}
	result := types.ObjID(types.ObjNothing)
	s.VisitRecycledObjects(start, func(id types.ObjID) bool {
		if reserved[id] || s.ids.anonymousIssued(id) {
			return true
		}
		// Invalidating an object alone does not free its directory slot.
		if obj := s.load(id); obj != nil && !obj.recycled {
			return true
		}
		result = id
		return false
	})
	return result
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
	if s.owners.has(oldID) {
		s.owners.note(newID)
	}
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
		writable := other == renumbered
		makeWritable := func() {
			if !writable {
				other = s.republishImageForMutation(other, cloneObjectForReadTxn(other), ts)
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
				stampObjectParents(other, ts)
			}
		}

		// Update Children
		if other.children.contains(oldID) {
			makeWritable()
			other.children.replace(oldID, newID)
			other.childrenVersion = ts
			stampObjectRelationship(other, ts)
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
		if other.contents.contains(oldID) {
			makeWritable()
			other.contents.replace(oldID, newID)
			stampObjectRelationship(other, ts)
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
	for slot := range s.anonObjects.all {
		old := slot.ptr.Load()
		tx.adoptRenumberOwnersLocked(old, rewriteOwner, ts)
		anon := cloneObjectNonVerbState(old)
		parentsChanged := replaceObjID(anon.parents, oldID, newID)
		relationship := parentsChanged
		if parentsChanged {
			stampObjectParents(anon, ts)
		}
		if anon.children.replace(oldID, newID) {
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
		relationship = anon.contents.replace(oldID, newID) || relationship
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
		if objectVersion(anon) == ts {
			slot.ptr.Store(anon)
			s.noteObjectChanged(anon.id)
			s.recordNumberedHistory(old, ts)
			s.pruneObjectHistory(old.id, floor)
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
