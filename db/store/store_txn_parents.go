package store

import (
	"maps"
	"math"
	"slices"

	"github.com/MongooseMoo/barn/types"
)

// slotRewritten is the version, in a private view, of a slot whose published
// version the commit sets (publishReseededSlots).
const slotRewritten = math.MaxUint64

// ChangeParents stages new parents for objID, the edges that go with them, and
// the inherited slots of objID and its descendants (Toast db_change_parents).
// The caller has checked that no new parent is objID or below it and that no
// property conflicts. release, when not nil, gets each value of a changed
// object that may hold a WAIF or an anonymous object, since the change can drop
// it.
//
// The parents' child lists are blind edits, as a create's are, so changes under
// one parent commute. objID's own parent list is read and replaced whole.
func (tx *StoreTxn) ChangeParents(objID types.ObjID, newParents []types.ObjID, release func(types.Value)) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.ChangeParents(objID, newParents, release) })
	}
	return tx.changeParents(objID, newParents, release, nil)
}

// changeParents is ChangeParents, as one of moves unless it is nil.
func (tx *StoreTxn) changeParents(objID types.ObjID, newParents []types.ObjID, release func(types.Value), moves *childMoves) types.ErrorCode {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	tx.invalidateResolveCaches()
	tx.privateVerbShape = true

	oldParents := obj.parents
	for _, parentID := range oldParents {
		tx.stageChildEdge(parentID, obj, false, moves)
	}
	obj = tx.mutableObject(objID)
	obj.parents = append([]types.ObjID(nil), newParents...)
	for _, parentID := range newParents {
		tx.stageChildEdge(parentID, obj, true, moves)
	}
	st := tx.ensureStage()
	write := st.relationshipWrites[objID]
	write.parents, write.parentsSet = obj.parents, true
	lazySet(&st.relationshipWrites, objID, write)
	st.verbShape = true // what objID inherits changed
	tx.resourceAccess(ConflictParents, objID, "", true)
	tx.resourceAccess(ConflictRelationship, objID, "", true)

	tx.reseedView(obj, oldParents, release, moves)
	return types.E_NONE
}

// parentsStaged reports whether the transaction changed id's parents.
func (tx *StoreTxn) parentsStaged(id types.ObjID) bool {
	return tx.staged != nil && tx.staged.relationshipWrites[id].parentsSet
}

// stageChildEdge stages adding child to parentID's children, or removing it.
func (tx *StoreTxn) stageChildEdge(parentID types.ObjID, child *Object, add bool, moves *childMoves) {
	parent := tx.object(parentID)
	if !validLiveObject(parent) || parent.anonymous {
		return
	}
	edit := contentsDelta{id: child.id, add: add}
	if moves != nil && !child.anonymous {
		e := moves.edges[parentID]
		if add {
			e.added = append(e.added, edit)
		} else {
			e.removed = append(e.removed, edit)
		}
		moves.edges[parentID] = e
		return
	}
	parent = tx.mutableFacetsOf(parentID, parent, 0)
	if !child.anonymous {
		if !add || !parent.children.contains(child.id) {
			parent.children = parent.children.edit(edit)
		}
		tx.stageChildrenDelta(parentID, edit)
		return
	}
	parent.anonymousChildren.edit(edit)
	st := tx.ensureStage()
	write := st.relationshipWrites[parentID]
	write.anonymousDeltas = append(write.anonymousDeltas, edit)
	lazySet(&st.relationshipWrites, parentID, write)
	tx.resourceAccess(ConflictRelationship, parentID, "", true)
}

// childMoves is the changes of parents of the children of one recycled object.
type childMoves struct {
	// edges holds, by parent, the edits of the child lists of numbered objects.
	// Applying the removals first gives the same lists as applying the edits in
	// order, in one pass over each.
	edges map[types.ObjID]struct{ removed, added []contentsDelta }
	slots siblingSlots
}

func (tx *StoreTxn) stageChildEdges(moves *childMoves) {
	for _, parentID := range slices.Sorted(maps.Keys(moves.edges)) {
		edits := append(moves.edges[parentID].removed, moves.edges[parentID].added...)
		parent := tx.mutableFacetsOf(parentID, tx.object(parentID), 0)
		parent.children = parent.children.apply(edits)
		tx.stageChildrenDelta(parentID, edits...)
	}
}

// reseedView rebuilds the inherited slots of obj, whose parents were oldParents,
// and of its descendants in the transaction's view. It records as read the
// parents and property definitions of every object the new slots depend on, the
// children of every object in the subtree, and every property of an object whose
// slots it changes.
func (tx *StoreTxn) reseedView(obj *Object, oldParents []types.ObjID, release func(types.Value), moves *childMoves) {
	// Keyed map dependencies are kept by slot key, and slots move.
	tx.degradeMapKeysVia(DegradeRename)
	st := tx.ensureStage()
	var staged map[types.ObjID][]propertyWriteKey
	for key := range tx.propertyWrites {
		lazySet(&staged, key.objID, append(staged[key.objID], key))
	}
	for key := range st.propertyDeletes {
		lazySet(&staged, key.objID, append(staged[key.objID], key))
	}
	var siblings *siblingSlots
	if moves != nil {
		siblings = &moves.slots
	}
	object := func(id types.ObjID) *Object {
		o := tx.object(id)
		if !validLiveObject(o) {
			return nil
		}
		// A change of parents moves this version too.
		tx.markPropertyShapeScan(id, o)
		return o
	}
	own := func(o *Object) *Object {
		if release != nil {
			visitFinalizableProperties(o, release)
		}
		tx.markPropertyScan(o.id, o)
		o = tx.mutableFacetsOf(o.id, o, facetProperties)
		// The view's table takes the place of the slot writes it already holds.
		for _, key := range staged[o.id] {
			if _, written := tx.propertyWrites[key]; written {
				if slot, ok := o.properties.lookup(key.name); ok {
					slot.version = slotRewritten
					o.properties.put(key.name, slot)
				}
			}
			delete(tx.propertyWrites, key)
			delete(st.propertyDeletes, key)
		}
		lazySet(&st.reseeded, o.id, true)
		return o
	}
	slotReseed{
		ts: slotRewritten, object: object, inherit: tx.copyInheritedProperties,
		subtree: func(id types.ObjID) *Object {
			o := object(id)
			if o != nil {
				tx.markObjectRelationshipRead(id, o)
			}
			return o
		},
		writable: own, siblings: siblings,
	}.run(own(obj), oldParents)
}
