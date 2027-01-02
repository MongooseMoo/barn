package store

import (
	"slices"

	"github.com/MongooseMoo/barn/types"
)

func (s *Store) attachChildToParentsLocked(childID types.ObjID, parents []types.ObjID, ts uint64) {
	for _, parentID := range parents {
		if parent := s.load(parentID); validLiveObject(parent) {
			parent.children = parent.children.edit(contentsDelta{id: childID, add: true})
			parent.childrenVersion = ts
		}
	}
}

// ancestorWalkInline is how many queued parent ids a HasAncestor walk holds on
// the stack before it spills to the heap.
const ancestorWalkInline = 32

// relationshipImageScan is how many images relationshipWritableImages finds by
// scanning before it indexes them in a map.
const relationshipImageScan = 8

// relationshipWritableImages gives one coarse relationship operation its own
// images. While the operation holds s.mu, readers cannot observe or
// retain those images, so only their pre-operation versions belong in history.
func (s *Store) relationshipWritableImages(ts uint64) func(*Object) *Object {
	// An operation usually writes a handful of objects (the moved object and
	// its old and new parents or locations), so the images are found by a
	// scan; a map takes over once a subtree reseed writes more.
	var few []*Object
	var images map[types.ObjID]*Object
	var floor uint64
	return func(old *Object) *Object {
		if old == nil {
			return old
		}
		if images != nil {
			if fresh := images[old.id]; fresh != nil {
				return fresh
			}
		} else {
			for _, fresh := range few {
				if fresh.id == old.id {
					return fresh
				}
			}
		}
		if images == nil && len(few) == 0 {
			floor = s.historyFloor()
		}
		// Relationship writers replace immutable lists and anonymous
		// child sets. Copy tracked
		// child maps or descendant properties only where edited in place.
		fresh := new(Object)
		*fresh = *old
		s.republishImageForMutation(old, fresh, ts)
		s.pruneObjectHistory(old.id, floor)
		switch {
		case images != nil:
			images[old.id] = fresh
		case len(few) < relationshipImageScan:
			few = append(few, fresh)
		default:
			images = make(map[types.ObjID]*Object, 2*relationshipImageScan)
			for _, image := range few {
				images[image.id] = image
			}
			images[old.id] = fresh
		}
		return fresh
	}
}

// ChangeParents gives objID new parents in the live store now.
func (s *Store) ChangeParents(objID types.ObjID, newParents []types.ObjID) types.ErrorCode {
	return s.DirectTxn().ChangeParents(objID, newParents, nil)
}

// removeNumberedChild preserves the numbered version when membership is unchanged.
func removeNumberedChild(parent *Object, id types.ObjID, ts uint64) {
	if !parent.children.contains(id) {
		return
	}
	parent.children = parent.children.edit(contentsDelta{id: id})
	parent.childrenVersion = ts
}

func removeObjID(slice []types.ObjID, id types.ObjID) []types.ObjID {
	i := slices.Index(slice, id)
	if i < 0 {
		return slices.Clip(slice)
	}
	result := make([]types.ObjID, i, len(slice))
	copy(result, slice[:i])
	for rest := slice[i+1:]; ; {
		at := slices.Index(rest, id)
		if at < 0 {
			return append(result, rest...)
		}
		result = append(result, rest[:at]...)
		rest = rest[at+1:]
	}
}

func insertObjIDAtMOOPosition(slice []types.ObjID, id types.ObjID, position int64) []types.ObjID {
	if position == 0 || position > int64(len(slice)+1) {
		return append(slice, id)
	}

	index := int(position - 1)
	result := make([]types.ObjID, len(slice)+1)
	copy(result[:index], slice[:index])
	result[index] = id
	copy(result[index+1:], slice[index:])
	return result
}
