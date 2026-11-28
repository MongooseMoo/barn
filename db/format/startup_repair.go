package format

import (
	"fmt"
	"slices"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func (database *Database) repairStartupIssues() {
	ids := database.sortedObjectIDs()
	positions := newObjectPositions(ids)
	database.repairInvalidObjectReferences(ids)
	database.repairCycles(positions)
	database.repairTopDownInconsistencies(positions)
	database.repairBottomUpInconsistencies(positions)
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

// objectPositions maps IDs to positions for the repair passes. Contiguous
// IDs need only an offset. Recycled slots can leave gaps, so sparse IDs get
// one shared map instead of a search for every relationship.
type objectPositions struct {
	ids  []types.ObjID
	byID map[types.ObjID]int
}

func newObjectPositions(ids []types.ObjID) objectPositions {
	positions := objectPositions{ids: ids}
	if n := len(ids); n > 0 && ids[n-1]-ids[0] != types.ObjID(n-1) {
		positions.byID = make(map[types.ObjID]int, n)
		for i, id := range ids {
			positions.byID[id] = i
		}
	}
	return positions
}

func (positions objectPositions) get(id types.ObjID) (int, bool) {
	if positions.byID != nil {
		pos, ok := positions.byID[id]
		return pos, ok
	}
	ids := positions.ids
	if len(ids) == 0 || id < ids[0] || id > ids[len(ids)-1] {
		return 0, false
	}
	return int(id - ids[0]), true
}

func (database *Database) repairCycles(positions objectPositions) {
	parentCycles := parentCycleMembers(database, positions)
	locationCycles := locationCycleMembers(database, positions)

	for i, id := range positions.ids {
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
func parentCycleMembers(database *Database, positions objectPositions) []bool {
	ids := positions.ids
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
			pos, ok := positions.get(parentID)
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
func locationCycleMembers(database *Database, positions objectPositions) []bool {
	ids := positions.ids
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
			pos, ok := positions.get(current)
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

// relationIndex answers membership queries for one kind of relation. It
// scans bounded short lists. A sorted list needs only a cursor because queries
// arrive in ascending ID order. Other lists use bitsets or sparse sets so
// index storage is proportional to the members. Appends preserve list order.
type relationIndex struct {
	positions objectPositions
	sets      map[types.ObjID]relationMembers
}

type relationMembers struct {
	sorted []types.ObjID // Unscanned suffix of the original sorted list.
	bits   []uint64
	sparse map[int]struct{}
}

func (members relationMembers) contains(pos int) bool {
	if members.bits != nil {
		return members.bits[pos/64]&(1<<(pos%64)) != 0
	}
	_, ok := members.sparse[pos]
	return ok
}

func (members relationMembers) add(pos int) {
	if members.bits != nil {
		members.bits[pos/64] |= 1 << (pos % 64)
		return
	}
	members.sparse[pos] = struct{}{}
}

func newRelationIndex(positions objectPositions) relationIndex {
	return relationIndex{positions: positions, sets: make(map[types.ObjID]relationMembers)}
}

// contains reports whether list, owner's relation list, holds the object at
// position target in the sorted IDs. Each owner's targets arrive in order.
func (index relationIndex) contains(owner types.ObjID, list []types.ObjID, target int) bool {
	if set, ok := index.sets[owner]; ok {
		if set.sorted != nil {
			return index.containsSorted(owner, list, index.positions.ids[target], set)
		}
		return set.contains(target)
	}
	if len(list) <= smallRelationScan {
		return slices.Contains(list, index.positions.ids[target])
	}
	if slices.IsSorted(list) {
		set := relationMembers{sorted: list}
		index.sets[owner] = set
		return index.containsSorted(owner, list, index.positions.ids[target], set)
	}
	var set relationMembers
	if len(list) > len(index.positions.ids)/64 {
		set.bits = make([]uint64, (len(index.positions.ids)+63)/64)
	} else {
		set.sparse = make(map[int]struct{}, len(list))
	}
	for _, id := range list {
		if pos, ok := index.positions.get(id); ok {
			set.add(pos)
		}
	}
	index.sets[owner] = set
	return set.contains(target)
}

func (index relationIndex) containsSorted(owner types.ObjID, list []types.ObjID, target types.ObjID, set relationMembers) bool {
	// Repairs append in query order. Only the last append can equal this target.
	if list[len(list)-1] == target {
		return true
	}
	remaining := set.sorted
	for len(remaining) > 0 && remaining[0] < target {
		remaining = remaining[1:]
	}
	if len(remaining) != len(set.sorted) {
		set.sorted = remaining
		index.sets[owner] = set
	}
	return len(remaining) > 0 && remaining[0] == target
}

// add appends the object at position target to list, owner's relation list,
// which contains reported does not hold it, and returns the new list.
func (index relationIndex) add(owner types.ObjID, list []types.ObjID, target int) []types.ObjID {
	if set, ok := index.sets[owner]; ok && set.sorted == nil {
		set.add(target)
	}
	return append(list, index.positions.ids[target])
}

func (database *Database) repairTopDownInconsistencies(positions objectPositions) {
	contents := newRelationIndex(positions)
	children := newRelationIndex(positions)
	for i, id := range positions.ids {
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

func (database *Database) repairBottomUpInconsistencies(positions objectPositions) {
	parents := newRelationIndex(positions)
	for i, id := range positions.ids {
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
