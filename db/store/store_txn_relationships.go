package store

import (
	"slices"
	"sync"
	"time"

	"github.com/MongooseMoo/barn/types"
)

type objectRelationshipWrite struct {
	locationSet bool
	lastMoveSet bool
	location    types.ObjID
	lastMove    types.Value
	prepared    *contentsEdit
	// contentsDeltas stages COMMUTATIVE add/remove edits to the inverse relationship
	// edge (a room's contents), applied IN ORDER to the room's CURRENT live contents
	// at commit — not a whole-list overwrite computed from a stale snapshot. move()
	// stages a remove on the old room and an add on the new room this way and does NOT
	// record a read dep on either room, so two moves into the SAME room both commit
	// (setadd/setremove commute) and merely take their turn to publish instead
	// of one aborting and re-running the whole verb. The room's relationshipVersion
	// still bumps, so a task that READ the room's contents and then writes still
	// conflicts correctly; only blind commutative appenders avoid conflicting.
	contentsDeltas []contentsDelta
	// childrenDeltas stages commutative SETADD/setremove edits to the parent-side
	// `children` edge, used by create (parent.children += newChild) and recycle
	// (grandparent.children += reparented child). Adds are idempotent (setadd), so two
	// creates under one parent, or a diamond reparent, never duplicate an entry, and no
	// read dep is recorded on the parent — so concurrent creates under the same parent
	// commute. (The child's own `parents` list, by contrast, is a whole-list write with
	// a read, so two recycles of different parents of one child correctly conflict.)
	childrenDeltas []contentsDelta
	// anonymousDeltas are the same edits for anonymous children, whose parent
	// keeps them apart from the numbered ones.
	anonymousDeltas []contentsDelta
	// parents replaces the object's parent list when parentsSet (ChangeParents).
	parents    []types.ObjID
	parentsSet bool
}

// contentsDelta is one commutative edit to a relationship list: add id (at a MOO
// position, for contents) or remove id (position-independent).
type contentsDelta struct {
	add      bool
	id       types.ObjID
	position int64 // 1-based MOO insert position for contents adds; ignored otherwise
}

// applyContentsDeltas applies each insertion at its position in the edit stream.
// Consecutive removals only depend on membership, so one pass keeps their
// survivors in the order of the current immutable image.
func applyContentsDeltas(contents []types.ObjID, deltas []contentsDelta) []types.ObjID {
	// Clip the borrowed slice so an append cannot write into a published image.
	result := slices.Clip(contents)
	for i := 0; i < len(deltas); {
		d := deltas[i]
		i++
		if d.add && d.position == 0 && i < len(deltas) && deltas[i].add && deltas[i].position == 0 {
			// Consecutive appends look up the members once.
			members := make(map[types.ObjID]struct{}, len(result))
			for _, id := range result {
				members[id] = struct{}{}
			}
			for i--; i < len(deltas) && deltas[i].add && deltas[i].position == 0; i++ {
				id := deltas[i].id
				if _, present := members[id]; !present {
					members[id] = struct{}{}
					result = append(result, id)
				}
			}
			continue
		}
		if d.add {
			// A move within the same room just removed every occurrence.
			removed := i >= 2 && !deltas[i-2].add && deltas[i-2].id == d.id
			if removed || !slices.Contains(result, d.id) {
				result = insertObjIDAtMOOPosition(result, d.id, d.position)
			}
			continue
		}
		if i == len(deltas) || deltas[i].add {
			result = removeObjID(result, d.id)
			continue
		}

		start := i - 1
		for i < len(deltas) && !deltas[i].add {
			i++
		}
		removed := make(map[types.ObjID]struct{}, i-start)
		for _, edit := range deltas[start:i] {
			removed[edit.id] = struct{}{}
		}
		survivors := make([]types.ObjID, 0, max(0, len(result)-len(removed)))
		for _, id := range result {
			if _, drop := removed[id]; !drop {
				survivors = append(survivors, id)
			}
		}
		result = survivors
	}
	return result
}

func (tx *StoreTxn) SetObjectLocationRaw(objID types.ObjID, location types.ObjID) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.SetObjectLocationRaw(objID, location) })
	}
	obj := tx.mutableObject(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	tx.markObjectRelationshipRead(objID, obj)
	obj.location = location
	st := tx.ensureStage()
	write := st.relationshipWrites[objID]
	write.locationSet = true
	write.location = location
	tx.resourceAccess(ConflictRelationship, objID, "", true)
	lazySet(&st.relationshipWrites, objID, write)
	return types.E_NONE
}

// contentsEdit keeps the immutable input and output of one move together
// with its one or two deltas. Further edits take the ordinary batch path.
type contentsEdit struct {
	before orderedEdges
	after  objectContents
	deltas [2]contentsDelta
}

func (write *objectRelationshipWrite) applyContents(live objectContents) objectContents {
	if p := write.prepared; p != nil && p.before.wide == live.wide &&
		len(p.before.flat) == len(live.flat) && (len(live.flat) == 0 || &p.before.flat[0] == &live.flat[0]) {
		return p.after
	}
	return newContents(live.apply(write.contentsDeltas))
}

// stageContentsDelta edits the private room and records the inverse edge
// without a relationship read. At commit, a changed room replays the edits
// in order against its current contents.
func (tx *StoreTxn) stageContentsDelta(room *Object, d ...contentsDelta) {
	st := tx.ensureStage()
	write := st.relationshipWrites[room.id]
	before := room.contents.orderedEdges
	room.contents = newContents(before.apply(d))
	// Small flat rooms use the plain delta slice.
	if len(write.contentsDeltas) == 0 && len(d) <= 2 && before.len() >= 8 {
		edit := &contentsEdit{before: before, after: room.contents}
		copy(edit.deltas[:], d)
		write.prepared = edit
		write.contentsDeltas = edit.deltas[:len(d):len(d)]
	} else {
		write.prepared = nil
		write.contentsDeltas = append(write.contentsDeltas, d...)
	}
	lazySet(&st.relationshipWrites, room.id, write)
	tx.resourceAccess(ConflictRelationship, room.id, "", true)
}

func (tx *StoreTxn) stageChildrenDelta(objID types.ObjID, d ...contentsDelta) {
	st := tx.ensureStage()
	write := st.relationshipWrites[objID]
	write.childrenDeltas = append(write.childrenDeltas, d...)
	tx.resourceAccess(ConflictChildren, objID, "", true)
	tx.resourceAccess(ConflictRelationship, objID, "", true)
	lazySet(&st.relationshipWrites, objID, write)
}

// MoveObject stages moving `what` into `where` at `position` through the txn's
// decentralized write path: what.location (a scalar edge), plus COMMUTATIVE contents
// deltas (remove from the old room, add to the new room) on the two rooms. It records
// a relationship read only on `what` (so two moves of the SAME object conflict), NOT
// on the rooms — so two moves into the same room both commit and merely take their
// turn to publish, instead of one aborting and re-running the whole verb. It mutates the txn's cached images for read-your-writes. Retry-safe.
//
// A destination that is not valid in the txn's view is E_INVARG, so no move can
// publish a location naming a recycled object; a destination recycled by a
// concurrent commit fails this one's preflight, since the move writes its contents.
// The order is remove from old, set location, insert into new, so a same-location move
// re-orders.
func (tx *StoreTxn) MoveObject(whatID, whereID types.ObjID, position int64) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.MoveObject(whatID, whereID, position) })
	}
	what := tx.object(whatID)
	if !validLiveObject(what) {
		return types.E_INVIND
	}
	if whereID != types.ObjNothing && !validLiveObject(tx.object(whereID)) {
		return types.E_INVARG
	}
	oldLocID := what.location
	tx.markObjectRelationshipRead(whatID, what)

	// Remove `what` from its old location's contents (commutative delta; no room read).
	if oldLocID != types.ObjNothing && oldLocID != whereID {
		if oldLoc := tx.object(oldLocID); validLiveObject(oldLoc) {
			m := tx.mutableFacetsOf(oldLocID, oldLoc, 0)
			tx.stageContentsDelta(m, contentsDelta{id: whatID})
		}
	}

	// Set `what`'s location.
	m := tx.mutableObject(whatID)
	m.location = whereID
	st := tx.ensureStage()
	lastMove := st.lastMove(time.Now().Unix(), oldLocID)
	m.lastMove = lastMove
	locWrite := st.relationshipWrites[whatID]
	locWrite.locationSet = true
	locWrite.location = whereID
	locWrite.lastMoveSet = true
	locWrite.lastMove = lastMove
	lazySet(&st.relationshipWrites, whatID, locWrite)
	tx.resourceAccess(ConflictRelationship, whatID, "", true)

	// Insert `what` into the new location's contents at the MOO position (commutative
	// delta; no room read).
	if whereID != types.ObjNothing {
		mw := tx.mutableObject(whereID)
		add := contentsDelta{add: true, id: whatID, position: position}
		if oldLocID == whereID {
			// Reordering a room can reuse the private removal's spare slot.
			tx.stageContentsDelta(mw, contentsDelta{id: whatID}, add)
		} else {
			tx.stageContentsDelta(mw, add)
		}
	}
	return types.E_NONE
}

// HasContentDescendant follows the target's location chain in the transaction
// view. Location and contents are reciprocal in a running world and repaired
// on database load. Only changes to the observed location edges can change the
// answer, so adding an unrelated item to a visited container can commute.
func (tx *StoreTxn) HasContentDescendant(objID, targetID types.ObjID) bool {
	visited := make(map[types.ObjID]struct{})
	for id := targetID; id != types.ObjNothing; {
		if id == objID {
			return true
		}
		if _, seen := visited[id]; seen {
			return false
		}
		visited[id] = struct{}{}
		obj := tx.object(id)
		if !validLiveObject(obj) {
			tx.markExistenceRead(id, obj, false)
			return false
		}
		if !tx.readOnlyMode && !tx.live() {
			// Location writes already record the original full relationship
			// version. The location in that transaction's view can be staged.
			_, broad := tx.relationshipReads.get(id)
			_, read := tx.locationReads.get(id)
			if !broad && !read {
				tx.locationReads.set(id, readLocation(obj))
				tx.resourceAccess(ConflictRelationship, id, "", false)
			}
		}
		id = obj.location
	}
	return false
}

type locationRead struct {
	location types.ObjID
	version  uint64 // The image's relationship version, for overlapping exclusive holds.
}

func readLocation(obj *Object) locationRead {
	return locationRead{location: obj.location, version: obj.relationshipVersion}
}

func (tx *StoreTxn) Parent(objID types.ObjID) (types.ObjID, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.ObjNothing, types.E_INVIND
	}
	tx.markObjectParentsRead(objID, obj)
	if len(obj.parents) == 0 {
		return types.ObjNothing, types.E_NONE
	}
	return obj.parents[0], types.E_NONE
}

func (tx *StoreTxn) Parents(objID types.ObjID) ([]types.ObjID, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	tx.markObjectParentsRead(objID, obj)
	return append([]types.ObjID(nil), obj.parents...), types.E_NONE
}

// ParentsView is Parents without the copy, for a caller that only reads the
// list before its next call into tx: the slice is the object image's own and
// must not be modified or kept.
func (tx *StoreTxn) ParentsView(objID types.ObjID) ([]types.ObjID, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	tx.markObjectParentsRead(objID, obj)
	return obj.parents, types.E_NONE
}

func (tx *StoreTxn) Children(objID types.ObjID) ([]types.ObjID, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	tx.markObjectRelationshipRead(objID, obj)
	return obj.children.copyIDs(), types.E_NONE
}

// NumberedChildren records only the numbered membership exposed by children().
func (tx *StoreTxn) NumberedChildren(objID types.ObjID) ([]types.ObjID, types.ErrorCode) {
	obj, code := tx.numberedChildrenView(objID)
	if code != types.E_NONE {
		return nil, code
	}
	return append([]types.ObjID(nil), obj.children.ids()...), types.E_NONE
}

// NumberedChildrenList boxes the numbered child IDs directly from the read image.
func (tx *StoreTxn) NumberedChildrenList(objID types.ObjID) (types.Value, types.ErrorCode) {
	obj, code := tx.numberedChildrenView(objID)
	if code != types.E_NONE {
		return types.None, code
	}
	return tx.enumeration(obj, &tx.store.childList, func(o *Object) types.Value {
		return types.NewObjectList(o.children.ids())
	}), types.E_NONE
}

func (tx *StoreTxn) numberedChildrenView(objID types.ObjID) (*Object, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	if !tx.readOnlyMode && !tx.live() {
		if _, exists := tx.childrenReads.get(objID); !exists {
			tx.childrenReads.set(objID, obj.childrenVersion)
			tx.resourceAccess(ConflictChildren, objID, "", false)
		}
	}
	return obj, types.E_NONE
}

// Ancestors returns objID's ancestors in depth-first parent order, resolving each hop
// through the txn (read-your-writes) so a chain built by this task's own decentralized
// creates is visible before commit. An invalid start object is E_INVIND; an ancestor
// that is invalid is left out.
func (tx *StoreTxn) Ancestors(objID types.ObjID, includeSelf bool) ([]types.ObjID, types.ErrorCode) {
	var inline [ancestorWalkInline]types.ObjID
	ids, ec := tx.walkHierarchy(&inline, objID, includeSelf, false)
	if ec != types.E_NONE {
		return nil, ec
	}
	return append([]types.ObjID{}, ids...), types.E_NONE
}

// Descendants is the child-direction counterpart of Ancestors (read-your-writes).
func (tx *StoreTxn) Descendants(objID types.ObjID, includeSelf bool) ([]types.ObjID, types.ErrorCode) {
	var inline [ancestorWalkInline]types.ObjID
	ids, ec := tx.walkHierarchy(&inline, objID, includeSelf, true)
	if ec != types.E_NONE {
		return nil, ec
	}
	return append([]types.ObjID{}, ids...), types.E_NONE
}

type ancestorListMemo struct {
	id          types.ObjID
	includeSelf bool
	version     uint64
	list        types.Value
}

// AncestorsList is Ancestors boxed as the MOO list ancestors() returns, built
// straight from the walk so no intermediate ID slice is allocated. self is the
// receiver value: with includeSelf an anonymous receiver heads the list as
// itself, since a numbered ID cannot name it.
func (tx *StoreTxn) AncestorsList(objID types.ObjID, includeSelf bool, self types.Value) (types.Value, types.ErrorCode) {
	// A snapshot keeps the first walk's parent reads until its view or
	// read set changes. The shared direct transaction has no such marks.
	// Sample its dispatch generation under the structural reader lock so
	// a reparent cannot stamp the generation in the middle of the sample.
	cacheable := !tx.locked && self.Type() != types.TYPE_ANON
	var version uint64
	if cacheable {
		memo := tx.lastAncestors
		if tx.direct {
			s := tx.store
			shard := s.mu.lockReader()
			version = s.dispatch.shapeChangeTS.Load()
			memo = s.directAncestors.Load()
			shard.RUnlock()
		}
		if memo != nil && memo.id == objID && memo.includeSelf == includeSelf && memo.version == version {
			return memo.list, types.E_NONE
		}
	}
	var inline [ancestorWalkInline]types.ObjID
	ids, ec := tx.walkHierarchy(&inline, objID, includeSelf, false)
	if ec != types.E_NONE {
		return types.None, ec
	}
	list := hierarchyList(ids, self, includeSelf)
	if cacheable {
		memo := &ancestorListMemo{id: objID, includeSelf: includeSelf, version: version, list: list}
		if tx.direct {
			// A concurrent shape change makes this old version ineligible.
			tx.store.directAncestors.Store(memo)
		} else {
			tx.lastAncestors = memo
		}
	}
	return list, types.E_NONE
}

// DescendantsList is the child-direction counterpart of AncestorsList.
func (tx *StoreTxn) DescendantsList(objID types.ObjID, includeSelf bool, self types.Value) (types.Value, types.ErrorCode) {
	var inline [ancestorWalkInline]types.ObjID
	ids, ec := tx.walkHierarchy(&inline, objID, includeSelf, true)
	if ec != types.E_NONE {
		return types.None, ec
	}
	return hierarchyList(ids, self, includeSelf), types.E_NONE
}

func hierarchyList(ids []types.ObjID, self types.Value, includeSelf bool) types.Value {
	if includeSelf && self.Type() == types.TYPE_ANON && len(ids) > 0 {
		// The walk puts self first. It is the only anonymous value.
		values := make([]types.Value, len(ids))
		values[0] = self
		for i := 1; i < len(ids); i++ {
			values[i] = types.NewObj(ids[i])
		}
		return types.NewList(values)
	}
	return types.NewObjectList(ids)
}

// walkHierarchy returns the walk's IDs in a slice that may alias inline, so
// the caller must copy or box them before inline goes out of scope.
func (tx *StoreTxn) walkHierarchy(inline *[ancestorWalkInline]types.ObjID, objID types.ObjID, includeSelf, descendants bool) ([]types.ObjID, types.ErrorCode) {
	currentID, current := objID, tx.object(objID)
	if !validLiveObject(current) {
		return nil, types.E_INVIND
	}
	// The walk appends to the caller's inline buffer until it outgrows it.
	result := inline[:0]
	var seen map[types.ObjID]struct{}
	if includeSelf {
		result = append(result, objID)
	}
	// Toast lists each object at its first depth-first encounter and leaves
	// out invalid ones (db_objects.cc DEFUNC). The stack holds the edges still
	// to follow, the next one last.
	var stackInline [ancestorWalkInline]types.ObjID
	stack := stackInline[:0]
	for {
		edges := current.parents
		if descendants {
			tx.markObjectRelationshipRead(currentID, current)
			edges = current.children.ids()
		} else {
			tx.markObjectParentsRead(currentID, current)
		}
		for _, id := range slices.Backward(edges) {
			stack = append(stack, id)
		}
		for current = nil; current == nil; {
			if len(stack) == 0 {
				return result, types.E_NONE
			}
			currentID = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen != nil {
				if _, exists := seen[currentID]; exists {
					continue
				}
			} else if slices.Contains(result, currentID) {
				continue
			}
			if next := tx.object(currentID); validLiveObject(next) {
				current = next
			}
		}
		if seen == nil && len(result) == len(inline) {
			seen = make(map[types.ObjID]struct{}, 2*len(result))
			for _, listed := range result {
				seen[listed] = struct{}{}
			}
		}
		if seen != nil {
			seen[currentID] = struct{}{}
		}
		result = append(result, currentID)
	}
}

const ancestryMemoSlots = 64

// ancestryMemo holds HasAncestor answers of one transaction, one per slot.
type ancestryMemo [ancestryMemoSlots]struct {
	id, ancestor types.ObjID
	known, is    bool
}

var ancestryMemoPool = sync.Pool{New: func() any { return new(ancestryMemo) }}

// forgetAncestry drops the remembered ancestry answers. Called whenever this
// transaction's view of an object's parents or validity may change, or its
// read marks are dropped.
func (tx *StoreTxn) forgetAncestry() {
	tx.lastAncestors = nil
	if memo := tx.ancestry; memo != nil {
		tx.ancestry = nil
		clear(memo[:])
		ancestryMemoPool.Put(memo)
	}
}

// HasAncestor is walkForAncestor, remembered: rooms ask the same question of
// the same objects all through a task. The first walk's parent reads stay in
// the read set, so a repeat has nothing to record.
func (tx *StoreTxn) HasAncestor(objID, ancestorID types.ObjID) bool {
	if tx.live() {
		return tx.walkForAncestor(objID, ancestorID)
	}
	if tx.ancestry == nil {
		tx.ancestry = ancestryMemoPool.Get().(*ancestryMemo)
	}
	slot := &tx.ancestry[(uint64(objID)^uint64(ancestorID)*31)%ancestryMemoSlots]
	if slot.known && slot.id == objID && slot.ancestor == ancestorID {
		return slot.is
	}
	is := tx.walkForAncestor(objID, ancestorID)
	slot.id, slot.ancestor, slot.known, slot.is = objID, ancestorID, true, is
	return is
}

// walkForAncestor reports whether ancestorID is objID itself or reachable by walking objID's
// parents through the txn (read-your-writes), so an inheritance chain this task staged with
// decentralized creates is honored before commit.
func (tx *StoreTxn) walkForAncestor(objID, ancestorID types.ObjID) bool {
	obj := tx.object(objID)
	if !validLiveObject(obj) || !validLiveObject(tx.object(ancestorID)) {
		return false
	}
	if objID == ancestorID {
		return true
	}
	tx.markObjectParentsRead(objID, obj)
	// The queue keeps the ids already visited ahead of head, so it doubles as the
	// seen set and an ordinary ancestry is walked without allocating.
	var buf [ancestorWalkInline]types.ObjID
	queue := append(buf[:0], obj.parents...)
	for head := 0; head < len(queue); head++ {
		currentID := queue[head]
		if slices.Contains(queue[:head], currentID) {
			continue
		}
		if currentID == ancestorID {
			return true
		}
		if current := tx.object(currentID); validLiveObject(current) {
			tx.markObjectParentsRead(currentID, current)
			queue = append(queue, current.parents...)
		}
	}
	return false
}

func (tx *StoreTxn) AnonymousChildren(objID types.ObjID) ([]types.ObjID, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	tx.markObjectRelationshipRead(objID, obj)
	return obj.anonymousChildren.ids(), types.E_NONE
}

func (tx *StoreTxn) readContents(objID types.ObjID) (*objectContents, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	tx.markObjectRelationshipRead(objID, obj)
	return &obj.contents, types.E_NONE
}

func (tx *StoreTxn) Contents(objID types.ObjID) ([]types.ObjID, types.ErrorCode) {
	c, ec := tx.readContents(objID)
	if ec != types.E_NONE {
		return nil, ec
	}
	return c.copyIDs(), types.E_NONE
}

// ContentsValue returns the immutable MOO list for this transaction's view.
func (tx *StoreTxn) ContentsValue(objID types.ObjID) (types.Value, types.ErrorCode) {
	c, ec := tx.readContents(objID)
	if ec != types.E_NONE {
		return types.None, ec
	}
	return c.value(), types.E_NONE
}

func (tx *StoreTxn) Location(objID types.ObjID) (types.ObjID, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.ObjNothing, types.E_INVIND
	}
	return tx.readObjectLocation(objID, obj), types.E_NONE
}

// LocationWithExistence records the initial existence read of a location traversal.
func (tx *StoreTxn) LocationWithExistence(objID types.ObjID) (types.ObjID, types.ErrorCode) {
	obj, code := tx.existingObject(objID)
	if code != types.E_NONE {
		return types.ObjNothing, code
	}
	return tx.readObjectLocation(objID, obj), types.E_NONE
}

func (tx *StoreTxn) readObjectLocation(objID types.ObjID, obj *Object) types.ObjID {
	tx.markObjectRelationshipRead(objID, obj)
	return obj.location
}

func (tx *StoreTxn) LastMove(objID types.ObjID) (types.Value, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.None, types.E_INVIND
	}
	tx.markObjectRelationshipRead(objID, obj)
	return obj.lastMove, types.E_NONE
}
