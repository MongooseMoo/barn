package format

import (
	"slices"
	"strconv"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

const (
	// densePositionFactor and maxDensePositionSpan bound when objectPositions
	// uses a dense ID-indexed slice instead of a sparse map. Real MOO databases
	// have mostly contiguous IDs with recycled gaps, so a flat table avoids
	// per-edge map lookups across all repair passes without risking unbounded
	// allocations on arbitrarily sparse IDs.
	densePositionFactor  = 8
	maxDensePositionSpan = 1 << 20
)

func (database *Database) repairStartupIssues() {
	positions := database.buildObjectPositions()
	database.repairInvalidObjectReferences(&positions)
	database.repairCycles(&positions)
	database.repairTopDownInconsistencies(&positions)
	if database.repairBottomUpInconsistencies(&positions) {
		// Reverse-only claims can introduce edges that the first cycle pass
		// could not see. The common already-consistent case needs one pass.
		database.repairCycles(&positions)
	}
}

func formatOneObjRepair(prefix string, id types.ObjID) string {
	var buf [64]byte
	b := append(buf[:0], prefix...)
	b = strconv.AppendInt(b, int64(id), 10)
	return string(b)
}

func formatTwoObjRepair(first types.ObjID, mid string, second types.ObjID, suffix string) string {
	var buf [96]byte
	b := append(buf[:0], '#')
	b = strconv.AppendInt(b, int64(first), 10)
	b = append(b, mid...)
	b = strconv.AppendInt(b, int64(second), 10)
	b = append(b, suffix...)
	return string(b)
}

func densePositionLimit(count int) uint64 {
	limit := uint64(count) * densePositionFactor
	if limit < 4096 {
		limit = 4096
	}
	if limit > maxDensePositionSpan {
		limit = maxDensePositionSpan
	}
	return limit
}

// objectPositions maps IDs to sorted positional indices and pre-resolved object
// builders for all repair passes. Contiguous IDs need only an offset (ids is
// nil and idAt computes minID + pos). Recycled slots leave bounded gaps, so
// dense IDs use a flat int32 table (pos+1, 0 = absent); truly sparse IDs fall
// back to a map.
type objectPositions struct {
	count   int
	ids     []types.ObjID // nil in contiguous mode; idAt computes minID + pos
	objs    []*store.ObjectBuilder
	invalid []bool // nil when every resolved object is valid (non-recycled, no FlagInvalid)
	minID   types.ObjID
	maxID   types.ObjID
	dense   []int32
	byID    map[types.ObjID]int
}

func newObjectPositions(ids []types.ObjID) objectPositions {
	n := len(ids)
	if n == 0 {
		return objectPositions{}
	}
	minID, maxID := ids[0], ids[n-1]
	diff := uint64(maxID) - uint64(minID)
	if diff == uint64(n-1) {
		return objectPositions{count: n, minID: minID, maxID: maxID}
	}
	if diff < densePositionLimit(n) {
		dense := make([]int32, int(diff)+1)
		for i, id := range ids {
			dense[int(uint64(id)-uint64(minID))] = int32(i + 1)
		}
		return objectPositions{count: n, ids: ids, minID: minID, maxID: maxID, dense: dense}
	}
	byID := make(map[types.ObjID]int, n)
	for i, id := range ids {
		byID[id] = i
	}
	return objectPositions{count: n, ids: ids, minID: minID, maxID: maxID, byID: byID}
}

func scanInvalidObjects(objs []*store.ObjectBuilder) []bool {
	var invalid []bool
	for i, obj := range objs {
		if obj.Recycled() || obj.Flags().Has(store.FlagInvalid) {
			if invalid == nil {
				invalid = make([]bool, len(objs))
			}
			invalid[i] = true
		}
	}
	return invalid
}

func (database *Database) buildObjectPositions() objectPositions {
	n := len(database.Objects)
	if n == 0 {
		return objectPositions{}
	}
	// Optimistically scatter into 0..n-1 during the first map scan so dense
	// 0-based databases complete in a single pass with no sorting or second scan.
	objs := make([]*store.ObjectBuilder, n)
	var minID, maxID types.ObjID
	count := 0
	inRange := true
	for id, obj := range database.Objects {
		if obj == nil {
			inRange = false
			continue
		}
		if count == 0 {
			minID, maxID = id, id
		} else {
			if id < minID {
				minID = id
			}
			if id > maxID {
				maxID = id
			}
		}
		count++
		if inRange {
			if id >= 0 && int64(id) < int64(n) {
				objs[id] = obj
			} else {
				inRange = false
			}
		}
	}
	if count == 0 {
		return objectPositions{}
	}
	if inRange && count == n {
		return objectPositions{
			count:   n,
			objs:    objs,
			invalid: scanInvalidObjects(objs),
			minID:   0,
			maxID:   types.ObjID(n - 1),
		}
	}

	diff := uint64(maxID) - uint64(minID)
	if diff == uint64(count-1) {
		objs = objs[:count]
		for id, obj := range database.Objects {
			if obj == nil {
				continue
			}
			objs[int(uint64(id)-uint64(minID))] = obj
		}
		return objectPositions{
			count:   count,
			objs:    objs,
			invalid: scanInvalidObjects(objs),
			minID:   minID,
			maxID:   maxID,
		}
	}

	if diff < densePositionLimit(count) {
		span := int(diff) + 1
		slots := make([]*store.ObjectBuilder, span)
		for id, obj := range database.Objects {
			if obj == nil {
				continue
			}
			slots[int(uint64(id)-uint64(minID))] = obj
		}
		ids := make([]types.ObjID, count)
		objs = objs[:count]
		dense := make([]int32, span)
		var invalid []bool
		pos := 0
		for off, obj := range slots {
			if obj == nil {
				continue
			}
			ids[pos] = minID + types.ObjID(off)
			objs[pos] = obj
			if obj.Recycled() || obj.Flags().Has(store.FlagInvalid) {
				if invalid == nil {
					invalid = make([]bool, count)
				}
				invalid[pos] = true
			}
			dense[off] = int32(pos + 1)
			pos++
		}
		return objectPositions{
			count:   count,
			ids:     ids,
			objs:    objs,
			invalid: invalid,
			minID:   minID,
			maxID:   maxID,
			dense:   dense,
		}
	}

	ids := make([]types.ObjID, 0, count)
	for id, obj := range database.Objects {
		if obj != nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	objs = objs[:count]
	byID := make(map[types.ObjID]int, count)
	for i, id := range ids {
		objs[i] = database.Objects[id]
		byID[id] = i
	}
	return objectPositions{
		count:   count,
		ids:     ids,
		objs:    objs,
		invalid: scanInvalidObjects(objs),
		minID:   minID,
		maxID:   maxID,
		byID:    byID,
	}
}

func (positions *objectPositions) idAt(pos int) types.ObjID {
	if positions.ids != nil {
		return positions.ids[pos]
	}
	return positions.minID + types.ObjID(pos)
}

func (positions *objectPositions) get(id types.ObjID) (int, bool) {
	if positions.byID != nil {
		pos, ok := positions.byID[id]
		return pos, ok
	}
	if positions.count == 0 || id < positions.minID || id > positions.maxID {
		return 0, false
	}
	off := int(uint64(id) - uint64(positions.minID))
	if positions.dense != nil {
		p := positions.dense[off]
		if p == 0 {
			return 0, false
		}
		return int(p - 1), true
	}
	return off, true
}

func (positions *objectPositions) isValidObject(id types.ObjID) bool {
	if id < 0 {
		return false
	}
	pos, ok := positions.get(id)
	if !ok {
		return false
	}
	return positions.invalid == nil || !positions.invalid[pos]
}

func (database *Database) filterInvalidParents(positions *objectPositions, obj *store.ObjectBuilder) {
	parents := obj.Parents()
	kept := 0
	for i, parentID := range parents {
		if positions.isValidObject(parentID) {
			if kept != i {
				parents[kept] = parentID
			}
			kept++
			continue
		}
		// Legacy files can encode no parent as #-1, including in a list.
		if parentID != types.ObjNothing {
			database.recordStartupRepair(formatTwoObjRepair(obj.ID(), ".parent = #", parentID, " <invalid> ... removed"))
		}
	}
	if kept != len(parents) {
		obj.SetParents(parents[:kept])
	}
}

func (database *Database) filterInvalidChildren(positions *objectPositions, obj *store.ObjectBuilder) {
	children := obj.Children()
	kept := 0
	for i, childID := range children {
		if positions.isValidObject(childID) {
			if kept != i {
				children[kept] = childID
			}
			kept++
			continue
		}
		database.recordStartupRepair(formatTwoObjRepair(obj.ID(), ".child = #", childID, " <invalid> ... removed"))
	}
	if kept != len(children) {
		obj.SetChildren(children[:kept])
	}
}

func (database *Database) filterInvalidContents(positions *objectPositions, obj *store.ObjectBuilder) {
	contents := obj.Contents()
	kept := 0
	for i, contentID := range contents {
		if positions.isValidObject(contentID) {
			if kept != i {
				contents[kept] = contentID
			}
			kept++
			continue
		}
		database.recordStartupRepair(formatTwoObjRepair(obj.ID(), ".content = #", contentID, " <invalid> ... removed"))
	}
	if kept != len(contents) {
		obj.SetContents(contents[:kept])
	}
}

func (database *Database) repairInvalidObjectReferences(positions *objectPositions) {
	if positions.invalid == nil && positions.dense == nil && positions.byID == nil && positions.count > 0 && positions.minID >= 0 {
		minID, maxID := positions.minID, positions.maxID
		for _, obj := range positions.objs {
			for _, parentID := range obj.Parents() {
				if parentID < minID || parentID > maxID {
					database.filterInvalidParents(positions, obj)
					break
				}
			}
			for _, childID := range obj.Children() {
				if childID < minID || childID > maxID {
					database.filterInvalidChildren(positions, obj)
					break
				}
			}
			if loc := obj.Location(); loc != types.ObjNothing && (loc < minID || loc > maxID) {
				database.recordStartupRepair(formatTwoObjRepair(obj.ID(), ".location = #", loc, " <invalid> ... fixed"))
				obj.SetLocation(types.ObjNothing)
			}
			for _, contentID := range obj.Contents() {
				if contentID < minID || contentID > maxID {
					database.filterInvalidContents(positions, obj)
					break
				}
			}
		}
		return
	}

	for _, obj := range positions.objs {
		if len(obj.Parents()) > 0 {
			database.filterInvalidParents(positions, obj)
		}
		if len(obj.Children()) > 0 {
			database.filterInvalidChildren(positions, obj)
		}
		if loc := obj.Location(); loc != types.ObjNothing && !positions.isValidObject(loc) {
			database.recordStartupRepair(formatTwoObjRepair(obj.ID(), ".location = #", loc, " <invalid> ... fixed"))
			obj.SetLocation(types.ObjNothing)
		}
		if len(obj.Contents()) > 0 {
			database.filterInvalidContents(positions, obj)
		}
	}
}

func (database *Database) repairCycles(positions *objectPositions) {
	parentCycles := parentCycleComponents(positions)
	locationCycles := locationCyclePaths(positions)
	if parentCycles == nil && locationCycles == nil {
		return
	}

	type edge struct{ owner, member types.ObjID }
	removedChildren := make(map[edge]struct{})
	removedContents := make(map[edge]struct{})
	// A valid reciprocal link leading into a cycle becomes safe once the
	// cycle itself is cut. Keep it, including across checkpoint restart.
	if locationCycles != nil {
		for _, obj := range positions.objs {
			for _, id := range obj.Contents() {
				if pos, ok := positions.get(id); ok && locationCycles[pos] == locationReachesCycle && positions.objs[pos].Location() == obj.ID() {
					locationCycles[pos] = locationKeepReciprocal
				}
			}
		}
	}
	for i, obj := range positions.objs {
		if parentCycles != nil && parentCycles[i] != 0 {
			database.recordStartupRepair(formatOneObjRepair("Cycle in parent chain of #", obj.ID()))
			parents := slices.DeleteFunc(obj.Parents(), func(parent types.ObjID) bool {
				pos, ok := positions.get(parent)
				if !ok || parentCycles[pos] != parentCycles[i] {
					return false
				}
				removedChildren[edge{parent, obj.ID()}] = struct{}{}
				return true
			})
			if len(parents) == 0 {
				parents = nil
			}
			obj.SetParents(parents)
		}
		if locationCycles != nil && locationCycles[i] >= locationReachesCycle {
			database.recordStartupRepair(formatOneObjRepair("Cycle in location chain of #", obj.ID()))
			if locationCycles[i] != locationKeepReciprocal {
				removedContents[edge{obj.Location(), obj.ID()}] = struct{}{}
				obj.SetLocation(types.ObjNothing)
			}
		}
	}
	for _, obj := range positions.objs {
		if len(removedChildren) != 0 {
			obj.SetChildren(slices.DeleteFunc(obj.Children(), func(child types.ObjID) bool {
				_, removed := removedChildren[edge{obj.ID(), child}]
				return removed
			}))
		}
		if len(removedContents) != 0 {
			obj.SetContents(slices.DeleteFunc(obj.Contents(), func(content types.ObjID) bool {
				_, removed := removedContents[edge{obj.ID(), content}]
				return removed
			}))
		}
	}
}

// parentCycleComponents gives every vertex of a parent cycle its component ID.
// A zero ID marks an acyclic vertex. Cut only links within the same component.
// An object that only inherits from a cycle is not on it. It finds the
// strongly connected components of the parent graph once (Tarjan); an object
// is on a cycle when its component has more than one member or it is its own
// parent. Parent IDs with no object have no edges.
func parentCycleComponents(positions *objectPositions) []int32 {
	objs := positions.objs
	n := len(objs)
	if n == 0 {
		return nil
	}
	// index == 0: unvisited; index > 0: on stack; index < 0: popped/settled.
	type tarjanNode struct {
		index, lowlink int32
	}
	nodes := make([]tarjanNode, n)
	var onCycle []int32
	markCycle := func(idx, component int32) {
		if onCycle == nil {
			onCycle = make([]int32, n)
		}
		onCycle[idx] = component + 1
	}
	var stack []int32
	next := int32(1)

	var connect func(v int32)
	connect = func(v int32) {
		nodes[v] = tarjanNode{index: next, lowlink: next}
		next++
		stack = append(stack, v)

		for _, parentID := range objs[v].Parents() {
			pos, ok := positions.get(parentID)
			if !ok {
				continue
			}
			w := int32(pos)
			if w == v {
				markCycle(v, v)
			}
			if nodes[w].index == 0 {
				connect(w)
				nodes[v].lowlink = min(nodes[v].lowlink, nodes[w].lowlink)
			} else if nodes[w].index > 0 {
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
			nodes[w].index = -nodes[w].index
			if len(component) > 1 {
				markCycle(w, v)
			}
		}
		stack = stack[:top]
	}

	for v, obj := range objs {
		if nodes[v].index != 0 {
			continue
		}
		parents := obj.Parents()
		if len(parents) == 0 {
			nodes[v].index = -1
			continue
		}
		if len(parents) == 1 {
			pos, ok := positions.get(parents[0])
			if !ok || nodes[pos].index < 0 {
				nodes[v].index = -1
				continue
			}
		}
		connect(int32(v))
	}
	return onCycle
}

const (
	locationUnknown uint8 = iota
	locationOnPath
	locationAcyclic
	locationReachesCycle
	locationCycleMember
	locationKeepReciprocal
)

// locationCyclePaths distinguishes cycle members from objects whose location
// chain reaches a cycle. Each object has one location, so one walk per
// unresolved chain settles every object on it.
func locationCyclePaths(positions *objectPositions) []uint8 {
	objs := positions.objs
	n := len(objs)
	if n == 0 {
		return nil
	}
	state := make([]uint8, n)
	var path []int
	anyCycle := false
	for start, obj := range objs {
		if state[start] != locationUnknown {
			continue
		}
		loc := obj.Location()
		if loc == types.ObjNothing {
			state[start] = locationAcyclic
			continue
		}
		nextPos, ok := positions.get(loc)
		if !ok {
			state[start] = locationAcyclic
			continue
		}
		switch state[nextPos] {
		case locationAcyclic:
			state[start] = locationAcyclic
			continue
		case locationCycleMember, locationReachesCycle:
			state[start] = locationReachesCycle
			anyCycle = true
			continue
		}

		path = path[:0]
		state[start] = locationOnPath
		path = append(path, start)
		settled := locationAcyclic
		cycleStart := -1
		pos := nextPos
	walk:
		for {
			switch state[pos] {
			case locationAcyclic:
				break walk
			case locationCycleMember, locationReachesCycle:
				settled = locationReachesCycle
				break walk
			case locationOnPath:
				settled = locationReachesCycle
				cycleStart = pos
				break walk
			}
			state[pos] = locationOnPath
			path = append(path, pos)
			nextLoc := objs[pos].Location()
			if nextLoc == types.ObjNothing {
				break
			}
			var found bool
			pos, found = positions.get(nextLoc)
			if !found {
				break
			}
		}
		if settled == locationReachesCycle {
			anyCycle = true
		}
		for _, p := range path {
			if p == cycleStart {
				settled = locationCycleMember
			}
			state[p] = settled
		}
	}

	if !anyCycle {
		return nil
	}
	return state
}

// smallRelationScan is the list length up to which relationIndex scans a
// list linearly instead of indexing it.
const smallRelationScan = 32

// relationIndex answers membership queries for one kind of relation. It
// scans bounded short lists. A sorted list needs only a cursor because queries
// arrive in ascending ID order. Other lists use bitsets or sparse sets so
// index storage is proportional to the members. Appends preserve list order.
type relationIndex struct {
	positions *objectPositions
	// byOwner is allocated lazily once an owner's list exceeds
	// smallRelationScan. 0 means unindexed; k > 0 points to entries[k-1].
	byOwner []uint32
	entries []relationMembers
}

type relationMembers struct {
	sortedMode bool
	sortedIdx  int // Next unread index in the original sorted prefix of list.
	sortedLen  int // Length of the original sorted prefix of list.
	bits       []uint64
	sparse     map[int]struct{}
}

func (members *relationMembers) contains(pos int) bool {
	if members.bits != nil {
		return members.bits[pos/64]&(1<<(pos%64)) != 0
	}
	_, ok := members.sparse[pos]
	return ok
}

func (members *relationMembers) add(pos int) {
	if members.bits != nil {
		members.bits[pos/64] |= 1 << (pos % 64)
		return
	}
	members.sparse[pos] = struct{}{}
}

func (members *relationMembers) containsSorted(list []types.ObjID, target types.ObjID) bool {
	idx := members.sortedIdx
	limit := members.sortedLen
	for idx < limit && list[idx] < target {
		idx++
	}
	if idx != members.sortedIdx {
		members.sortedIdx = idx
	}
	if idx < limit && list[idx] == target {
		return true
	}
	// Repairs append in query order. Only the last append can equal this target.
	return list[len(list)-1] == target
}

func newRelationIndex(positions *objectPositions) relationIndex {
	return relationIndex{positions: positions}
}

func (index *relationIndex) entry(ownerPos int) (*relationMembers, bool) {
	if len(index.byOwner) == 0 {
		return nil, false
	}
	slot := index.byOwner[ownerPos]
	if slot == 0 {
		return nil, false
	}
	return &index.entries[slot-1], true
}

// contains reports whether list, ownerPos's relation list, holds the object at
// position target in the sorted IDs. Each owner's targets arrive in order.
func (index *relationIndex) contains(ownerPos int, list []types.ObjID, target int) bool {
	targetID := index.positions.idAt(target)
	if len(list) <= smallRelationScan {
		return slices.Contains(list, targetID)
	}
	if set, ok := index.entry(ownerPos); ok {
		if set.sortedMode {
			return set.containsSorted(list, targetID)
		}
		return set.contains(target)
	}
	if index.byOwner == nil {
		index.byOwner = make([]uint32, index.positions.count)
	}
	if slices.IsSorted(list) {
		index.entries = append(index.entries, relationMembers{sortedMode: true, sortedLen: len(list)})
		slot := uint32(len(index.entries))
		index.byOwner[ownerPos] = slot
		return index.entries[slot-1].containsSorted(list, targetID)
	}
	var set relationMembers
	if len(list) > index.positions.count/64 {
		set.bits = make([]uint64, (index.positions.count+63)/64)
	} else {
		set.sparse = make(map[int]struct{}, len(list))
	}
	for _, id := range list {
		if pos, ok := index.positions.get(id); ok {
			set.add(pos)
		}
	}
	index.entries = append(index.entries, set)
	index.byOwner[ownerPos] = uint32(len(index.entries))
	return set.contains(target)
}

// add appends the object at position target to list, ownerPos's relation list,
// which contains reported does not hold it, and returns the new list.
func (index *relationIndex) add(ownerPos int, list []types.ObjID, target int) []types.ObjID {
	if set, ok := index.entry(ownerPos); ok && !set.sortedMode {
		set.add(target)
	}
	return append(list, index.positions.idAt(target))
}

func (database *Database) repairTopDownInconsistencies(positions *objectPositions) {
	contents := newRelationIndex(positions)
	children := newRelationIndex(positions)
	objs := positions.objs
	for i, obj := range objs {
		if loc := obj.Location(); loc != types.ObjNothing {
			if locPos, ok := positions.get(loc); ok {
				location := objs[locPos]
				locContents := location.Contents()
				if !contents.contains(locPos, locContents, i) {
					database.recordStartupRepair(formatTwoObjRepair(positions.idAt(i), " not in it's location's (#", loc, ") contents"))
					location.SetContents(contents.add(locPos, locContents, i))
				}
			}
		}

		for _, parentID := range obj.Parents() {
			if parentPos, ok := positions.get(parentID); ok {
				parent := objs[parentPos]
				parentChildren := parent.Children()
				if !children.contains(parentPos, parentChildren, i) {
					database.recordStartupRepair(formatTwoObjRepair(positions.idAt(i), " not in it's parent's (#", parentID, ") children"))
					parent.SetChildren(children.add(parentPos, parentChildren, i))
				}
			}
		}
	}
}

// repairBottomUpInconsistencies reports whether it added a forward edge.
func (database *Database) repairBottomUpInconsistencies(positions *objectPositions) bool {
	parents := newRelationIndex(positions)
	objs := positions.objs
	added := false
	for i, obj := range objs {
		objID := obj.ID()
		for _, childID := range obj.Children() {
			if childPos, ok := positions.get(childID); ok {
				child := objs[childPos]
				ps := child.Parents()
				if len(ps) == 1 && ps[0] == objID {
					continue
				}
				if !parents.contains(childPos, ps, i) {
					database.recordStartupRepair(formatTwoObjRepair(objID, " not in it's child's (#", childID, ") parents"))
					child.SetParents(parents.add(childPos, ps, i))
					added = true
				}
			}
		}

		obj.SetContents(slices.DeleteFunc(obj.Contents(), func(contentID types.ObjID) bool {
			contentPos, ok := positions.get(contentID)
			if !ok {
				return false
			}
			content := objs[contentPos]
			loc := content.Location()
			if loc == objID {
				return false
			}
			database.recordStartupRepair(formatTwoObjRepair(objID, " not in it's content's (#", contentID, ") location"))
			if loc != types.ObjNothing {
				return true
			}
			content.SetLocation(objID)
			added = true
			return false
		}))
	}
	return added
}
