package format

import (
	"fmt"
	"slices"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func (database *Database) repairStartupIssues() {
	ids := database.sortedObjectIDs()
	database.repairInvalidObjectReferences(ids)
	database.repairCycles(ids)
	database.repairTopDownInconsistencies(ids)
	database.repairBottomUpInconsistencies(ids)
}

func (database *Database) sortedObjectIDs() []types.ObjID {
	ids := make([]types.ObjID, 0, len(database.Objects))
	for id := range database.Objects {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (database *Database) validObjectID(id types.ObjID) bool {
	if id < 0 {
		return id == types.ObjNothing
	}
	obj := database.Objects[id]
	return obj != nil && !obj.Recycled() && !obj.Flags().Has(store.FlagInvalid)
}

func (database *Database) repairInvalidObjectReferences(ids []types.ObjID) {
	for _, id := range ids {
		obj := database.Objects[id]
		if obj == nil {
			continue
		}

		parents := obj.Parents()
		validParents := parents[:0]
		for _, parentID := range parents {
			if database.validObjectID(parentID) {
				validParents = append(validParents, parentID)
				continue
			}
			database.recordStartupRepair(fmt.Sprintf("#%d.parent = #%d <invalid> ... removed", obj.ID(), parentID))
		}
		obj.SetParents(validParents)

		children := obj.Children()
		validChildren := children[:0]
		for _, childID := range children {
			if database.validObjectID(childID) {
				validChildren = append(validChildren, childID)
				continue
			}
			database.recordStartupRepair(fmt.Sprintf("#%d.child = #%d <invalid> ... removed", obj.ID(), childID))
		}
		obj.SetChildren(validChildren)

		if obj.Location() != types.ObjNothing && !database.validObjectID(obj.Location()) {
			database.recordStartupRepair(fmt.Sprintf("#%d.location = #%d <invalid> ... fixed", obj.ID(), obj.Location()))
			obj.SetLocation(types.ObjNothing)
		}

		contents := obj.Contents()
		validContents := contents[:0]
		for _, contentID := range contents {
			if database.validObjectID(contentID) {
				validContents = append(validContents, contentID)
				continue
			}
			database.recordStartupRepair(fmt.Sprintf("#%d.content = #%d <invalid> ... removed", obj.ID(), contentID))
		}
		obj.SetContents(validContents)
	}
}

// objectPosition returns id's index in the sorted ids. Object numbers are
// usually contiguous, which makes it an offset; otherwise it is a binary
// search.
func objectPosition(ids []types.ObjID, id types.ObjID) (int, bool) {
	n := len(ids)
	if n > 0 && ids[n-1]-ids[0] == types.ObjID(n-1) {
		offset := id - ids[0]
		if offset < 0 || offset >= types.ObjID(n) {
			return 0, false
		}
		return int(offset), true
	}
	return slices.BinarySearch(ids, id)
}

func (database *Database) repairCycles(ids []types.ObjID) {
	parentCycles := parentCycleMembers(database, ids)
	locationCycles := locationCycleMembers(database, ids)

	for i, id := range ids {
		obj := database.Objects[id]
		if obj == nil {
			continue
		}
		if parentCycles[i] {
			database.recordStartupRepair(fmt.Sprintf("Cycle in parent chain of #%d", obj.ID()))
			obj.SetParents(nil)
		}
		if locationCycles[i] {
			database.recordStartupRepair(fmt.Sprintf("Cycle in location chain of #%d", obj.ID()))
			obj.SetLocation(types.ObjNothing)
		}
	}
}

// parentCycleMembers reports, for each object in ids, whether it can reach
// itself through one or more parent edges: whether it lies on a parent cycle.
// An object that only inherits from a cycle is not on it. It finds the
// strongly connected components of the parent graph once (Tarjan); an object
// is on a cycle when its component has more than one member or it is its own
// parent. Parent IDs with no object have no edges.
func parentCycleMembers(database *Database, ids []types.ObjID) []bool {
	type tarjanNode struct {
		index, lowlink int32
		onStack        bool
	}
	nodes := make([]tarjanNode, len(ids))
	onCycle := make([]bool, len(ids))
	var stack []int32
	next := int32(1) // index 0 marks an unvisited node

	var connect func(v int32)
	connect = func(v int32) {
		nodes[v] = tarjanNode{index: next, lowlink: next, onStack: true}
		next++
		stack = append(stack, v)

		for _, parentID := range database.Objects[ids[v]].Parents() {
			pos, ok := objectPosition(ids, parentID)
			if !ok || database.Objects[parentID] == nil {
				continue
			}
			w := int32(pos)
			if w == v {
				onCycle[v] = true
			}
			if nodes[w].index == 0 {
				connect(w)
				nodes[v].lowlink = min(nodes[v].lowlink, nodes[w].lowlink)
			} else if nodes[w].onStack {
				nodes[v].lowlink = min(nodes[v].lowlink, nodes[w].index)
			}
		}

		if nodes[v].lowlink != nodes[v].index {
			return
		}
		top := len(stack) - 1
		for stack[top] != v {
			top--
		}
		component := stack[top:]
		for _, w := range component {
			nodes[w].onStack = false
			if len(component) > 1 {
				onCycle[w] = true
			}
		}
		stack = stack[:top]
	}

	for v, id := range ids {
		if nodes[v].index == 0 && database.Objects[id] != nil {
			connect(int32(v))
		}
	}
	return onCycle
}

// locationCycleMembers reports, for each object in ids, whether following
// its location chain revisits an object, so the chain from it reaches a
// cycle whether or not the object itself is on it. A location chain ends at
// #-1 or at an ID with no object. Each object has one location, so one walk
// per unresolved chain settles every object on it.
func locationCycleMembers(database *Database, ids []types.ObjID) []bool {
	const (
		unknown uint8 = iota
		onPath
		acyclic
		cyclic
	)
	state := make([]uint8, len(ids))
	var path []int
	for start, id := range ids {
		if state[start] != unknown || database.Objects[id] == nil {
			continue
		}
		path = path[:0]
		reachesCycle := false
		current := id
	walk:
		for current != types.ObjNothing {
			pos, ok := objectPosition(ids, current)
			if !ok {
				break
			}
			obj := database.Objects[current]
			if obj == nil {
				break
			}
			switch state[pos] {
			case acyclic:
				break walk
			case cyclic, onPath:
				reachesCycle = true
				break walk
			}
			state[pos] = onPath
			path = append(path, pos)
			current = obj.Location()
		}
		settled := acyclic
		if reachesCycle {
			settled = cyclic
		}
		for _, pos := range path {
			state[pos] = settled
		}
	}

	reaches := make([]bool, len(ids))
	for i, s := range state {
		reaches[i] = s == cyclic
	}
	return reaches
}

// smallRelationScan is the list length up to which relationIndex scans a
// list linearly instead of indexing it.
const smallRelationScan = 32

// relationIndex answers whether one relation list (contents, children or
// parents) of an object contains a database object. Short lists are
// scanned. A long list gets a bitset over object positions in the sorted
// IDs, built on its first query, so checking every member of a hub costs
// O(members) instead of O(members^2). A list is indexed only when it is long
// relative to the database too, so a bitset takes no more memory than the
// eight bytes per member of the list it indexes. Every append to an indexed
// list goes through add.
type relationIndex struct {
	ids  []types.ObjID
	sets map[types.ObjID][]uint64
}

func newRelationIndex(ids []types.ObjID) relationIndex {
	return relationIndex{ids: ids, sets: map[types.ObjID][]uint64{}}
}

// contains reports whether list, owner's relation list, holds the object at
// position target in the sorted IDs.
func (index relationIndex) contains(owner types.ObjID, list []types.ObjID, target int) bool {
	if set, ok := index.sets[owner]; ok {
		return set[target/64]&(1<<(target%64)) != 0
	}
	if len(list) <= max(smallRelationScan, len(index.ids)/64) {
		return slices.Contains(list, index.ids[target])
	}
	set := make([]uint64, (len(index.ids)+63)/64)
	for _, id := range list {
		if pos, ok := objectPosition(index.ids, id); ok {
			set[pos/64] |= 1 << (pos % 64)
		}
	}
	index.sets[owner] = set
	return set[target/64]&(1<<(target%64)) != 0
}

// add appends the object at position target to list, owner's relation list,
// which contains reported does not hold it, and returns the new list.
func (index relationIndex) add(owner types.ObjID, list []types.ObjID, target int) []types.ObjID {
	if set, ok := index.sets[owner]; ok {
		set[target/64] |= 1 << (target % 64)
	}
	return append(list, index.ids[target])
}

func (database *Database) repairTopDownInconsistencies(ids []types.ObjID) {
	contents := newRelationIndex(ids)
	children := newRelationIndex(ids)
	for i, id := range ids {
		obj := database.Objects[id]
		if obj == nil {
			continue
		}

		if obj.Location() != types.ObjNothing {
			if location := database.Objects[obj.Location()]; location != nil && !contents.contains(obj.Location(), location.Contents(), i) {
				database.recordStartupRepair(fmt.Sprintf("#%d not in it's location's (#%d) contents", obj.ID(), obj.Location()))
				location.SetContents(contents.add(obj.Location(), location.Contents(), i))
			}
		}

		for _, parentID := range obj.Parents() {
			if parent := database.Objects[parentID]; parent != nil && !children.contains(parentID, parent.Children(), i) {
				database.recordStartupRepair(fmt.Sprintf("#%d not in it's parent's (#%d) children", obj.ID(), parentID))
				parent.SetChildren(children.add(parentID, parent.Children(), i))
			}
		}
	}
}

func (database *Database) repairBottomUpInconsistencies(ids []types.ObjID) {
	parents := newRelationIndex(ids)
	for i, id := range ids {
		obj := database.Objects[id]
		if obj == nil {
			continue
		}

		for _, childID := range obj.Children() {
			if child := database.Objects[childID]; child != nil && !parents.contains(childID, child.Parents(), i) {
				database.recordStartupRepair(fmt.Sprintf("#%d not in it's child's (#%d) parents", obj.ID(), childID))
				child.SetParents(parents.add(childID, child.Parents(), i))
			}
		}

		for _, contentID := range obj.Contents() {
			if content := database.Objects[contentID]; content != nil && content.Location() != obj.ID() {
				database.recordStartupRepair(fmt.Sprintf("#%d not in it's content's (#%d) location", obj.ID(), contentID))
				content.SetLocation(obj.ID())
			}
		}
	}
}
