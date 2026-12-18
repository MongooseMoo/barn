package store

import (
	"maps"
	"slices"

	"github.com/MongooseMoo/barn/types"
)

func (s *Store) attachChildToParentsLocked(childID types.ObjID, parents []types.ObjID, anonymous bool, chparent bool, ts uint64) {
	for _, parentID := range parents {
		parent := s.load(parentID)
		if !validLiveObject(parent) {
			continue
		}
		if anonymous {
			parent.anonymousChildren.add(childID)
			continue
		}
		parent.children = parent.children.edit(contentsDelta{id: childID, add: true})
		parent.childrenVersion = ts
		if chparent {
			if len(parent.chparentChildren) == 0 {
				// A loaded object carries an empty map; cloning it would
				// allocate the same empty map.
				parent.chparentChildren = make(map[types.ObjID]bool)
			} else {
				parent.chparentChildren = maps.Clone(parent.chparentChildren)
			}
			parent.chparentChildren[childID] = true
		}
	}
}

// ancestorWalkInline is how many queued parent ids a HasAncestor walk holds on
// the stack before it spills to the heap.
const ancestorWalkInline = 32

func (s *Store) HasDescendant(objID, descendantID types.ObjID) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	obj := s.liveObjectLocked(objID)
	if obj == nil {
		return false
	}
	return s.hasDescendantLocked(obj, descendantID)
}

func (s *Store) hasDescendantLocked(obj *Object, descendantID types.ObjID) bool {
	for _, childID := range obj.children.ids() {
		if childID == descendantID {
			return true
		}
		child := s.liveObjectLocked(childID)
		if validLiveObject(child) && s.hasDescendantLocked(child, descendantID) {
			return true
		}
	}
	return false
}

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

func (s *Store) ChangeParents(objID types.ObjID, newParents []types.ObjID) types.ErrorCode {
	s.mu.Lock()
	defer s.mu.Unlock()

	obj := s.liveObjectLocked(objID)
	if obj == nil {
		return types.E_INVIND
	}

	ts := s.bumpClockLocked()
	writable := s.relationshipWritableImages(ts)
	s.noteWaifRootsChanged()
	s.noteResolutionShapeChanged()
	for _, oldParentID := range obj.parents {
		oldParent := s.load(oldParentID)
		if !validLiveObject(oldParent) {
			continue
		}
		oldParent = writable(oldParent)
		if obj.anonymous {
			oldParent.anonymousChildren.remove(objID)
		}
		removeNumberedChild(oldParent, objID, ts)
		if oldParent.chparentChildren[objID] {
			if len(oldParent.chparentChildren) == 1 {
				// Every writer makes the map when it is nil.
				oldParent.chparentChildren = nil
			} else {
				oldParent.chparentChildren = maps.Clone(oldParent.chparentChildren)
				delete(oldParent.chparentChildren, objID)
			}
		}
		stampObjectRelationship(oldParent, ts)
	}

	obj = writable(obj)
	oldParents := obj.parents
	obj.parents = append([]types.ObjID(nil), newParents...)
	for _, parentID := range obj.parents {
		// republish the new parent so attachChildToParentsLocked (which mutates
		// parent.children via s.load) writes the fresh image, not a shared alias.
		writable(s.load(parentID))
	}
	s.attachChildToParentsLocked(objID, obj.parents, obj.anonymous, true, ts)
	s.reseedInheritedPropertiesLocked(obj, oldParents, ts, writable)
	stampObjectRelationship(obj, ts)
	stampObjectParents(obj, ts)
	stampObjectProperties(obj, ts)
	// A verb walk that scanned obj went on to these parents; its scan mark is
	// what fails the walker's commit.
	stampObjectVerbs(obj, ts)
	for _, parentID := range obj.parents {
		stampObjectRelationship(s.load(parentID), ts)
	}
	return types.E_NONE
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
