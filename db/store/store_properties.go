package store

import (
	"github.com/MongooseMoo/barn/types"
	"maps"
	"slices"
)

func (s *Store) copyInheritedPropertiesLocked(parents []types.ObjID, owner types.ObjID) propTable {
	return s.copyInheritedProperties(parents, owner, s.liveObjectLocked)
}

// copyInheritedProperties keeps the same breadth-first precedence and visits
// every ancestor even when the first table can supply a shared base. The txn
// reader records its dependencies on each visit; the live reader holds s.mu.
func (s *Store) copyInheritedProperties(parents []types.ObjID, owner types.ObjID, object func(types.ObjID) *Object) propTable {
	var result propTable
	var covered *propShape
	visited := make(map[types.ObjID]bool)
	var inline [8]types.ObjID
	queue := append(inline[:0], parents...)

	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		if visited[currentID] {
			continue
		}
		visited[currentID] = true

		current := object(currentID)
		if !validLiveObject(current) {
			continue
		}
		queue = append(queue, current.parents...)
		if result.s == nil {
			if base := current.properties.inheritedBase(owner, &s.propPool); base != nil {
				result = propTable{s: &propState{base: base}}
				covered = base.shape
				continue
			}
			result = newPropTable()
		}
		// Retain one shape whose full key set is in the result. Each
		// ancestor can narrow it to its own base even if the owners differ.
		// Newly added names outside the base still need the union walk.
		includeBase := true
		if a := current.properties.s; a != nil && a.base != nil {
			if covered != nil && covered.covers(a.base.shape) {
				covered = a.base.shape
				if a.overCount == 0 {
					continue
				}
				includeBase = false
			} else if a.gone == 0 {
				covered = a.base.shape
			}
		}
		for name, prop := range current.properties.slots(includeBase) {
			// Keys are canonical on every object, so a direct hit suffices.
			if _, exists := result.lookup(name); exists {
				continue
			}
			if result.s.base != nil {
				// A later ancestor or parent adds a name. Build the union through
				// the ordinary representation so shareCreatedProperties interns
				// the complete shape, rather than retaining private placeholders.
				union := newPropTable()
				for key, slot := range result.all() {
					union.put(key, slot)
				}
				result = union
			}
			result.put(name, inheritedSlot(prop, owner))
		}
	}

	if result.s == nil {
		return newPropTable()
	}
	return result
}

// inheritedSlot is the slot an object owned by owner gets for a property it
// inherits and has not written: clear, with no value of its own, as a loaded
// object's is. Reads take the value from the ancestor. With the c flag the
// slot belongs to the object's owner (Toast db_properties.cc:974).
func inheritedSlot(from Property, owner types.ObjID) Property {
	if !from.perms.Has(PropChown) {
		owner = from.owner
	}
	return Property{value: types.None, owner: owner, perms: from.perms, clear: true}
}

func propertyNameKey(name string) string {
	return types.FoldASCII(name)
}

// PropertyNameKey exposes the canonical property-map key form for external
// consumers that index snapshot property maps (the dump writer resolves
// display-cased names from the ordered name list against canonical keys).
func PropertyNameKey(name string) string {
	return propertyNameKey(name)
}

// slotReseed rebuilds the inherited slots of an object that changed parents, and
// of its descendants, on the images of one kind of writer: a coarse operation on
// the live store, or a transaction on its private view.
type slotReseed struct {
	ts uint64 // the version of every slot it rewrites
	// object returns a valid object as it is now, or nil.
	object  func(types.ObjID) *Object
	subtree func(types.ObjID) *Object // object, for the walk down the children
	inherit func(parents []types.ObjID, owner types.ObjID) propTable
	// writable returns a descendant's image with a property table of its own.
	writable func(*Object) *Object
	// changed follows the rewrite of obj's slots. dropped reports whether a
	// value that may hold a reference went away.
	changed func(obj *Object, dropped bool)
}

// run rebuilds the inherited slots of obj, whose parents were oldParents, and
// of every descendant of obj.
//
// obj's slots are each rewritten at ts: a read of a clear slot depends on the
// ancestry it resolved through, so its version must change with it. A
// descendant loses the slots of the ancestors obj lost and gains slots of those
// obj gained, except ancestors it also reaches by a path that does not pass
// through obj, and keeps the rest as they are: a read that resolves a clear slot
// of it through obj records obj's rewritten slot. A descendant with no slot to
// lose or gain is left alone.
func (r slotReseed) run(obj *Object, oldParents []types.ObjID) {
	ancestry := movedAncestry{moved: obj.id, oldParents: oldParents, object: r.object}
	subtree, inSubtree := inheritanceSubtree(obj.id, r.subtree)
	r.changed(obj, r.rebuild(obj, ancestry))
	if len(subtree) == 1 {
		// No descendant takes the ancestry change.
		return
	}
	// obj is not its own ancestor, so its rebuild changed nothing these read.
	lost, gained := changedAncestors(oldParents, obj.parents, r.object)
	var gainedSlots []gainedSlot
	for ancestorID, names := range gained {
		for _, name := range names {
			if from, ok := obj.properties.lookup(name); ok {
				gainedSlots = append(gainedSlots, gainedSlot{ancestorID, name, from})
			}
		}
	}
	others := otherAncestors(obj.id, inSubtree, r.object)
	for _, id := range subtree[1:] {
		current, other := r.object(id), others(id)
		if !current.properties.shadows() && !ancestorChangeTouches(current, lost, gained, other) {
			continue
		}
		current = r.writable(current)
		slots := sameNameSlots(current, lost, gained, other)
		dropped := applyAncestorChange(current, lost, gainedSlots, other, slots, r.ts)
		for name, slots := range slots {
			from, _ := obj.properties.lookup(name)
			if ancestry.relayout(current, name, slots, from, r.ts) {
				dropped = true
			}
		}
		r.changed(current, dropped)
	}
}

// liveSlotReseedLocked is slotReseed on the live store, for an operation that
// holds store.mu.Lock and owns the image of each object it runs on.
func (s *Store) liveSlotReseedLocked(ts uint64, writable func(*Object) *Object) slotReseed {
	object := func(id types.ObjID) *Object {
		if o := s.liveObjectLocked(id); validLiveObject(o) {
			return o
		}
		return nil
	}
	return slotReseed{
		ts: ts, object: object, subtree: object, inherit: s.copyInheritedPropertiesLocked,
		writable: func(o *Object) *Object {
			o = writable(o)
			o.properties = o.properties.clone()
			return o
		},
		changed: func(o *Object, dropped bool) {
			stampObjectProperties(o, ts)
			if dropped {
				s.refreshDirectRefs(o.id)
			}
		},
	}
}

// ancestorChangeTouches reports whether applyAncestorChange would change any
// slot of obj.
func ancestorChangeTouches(obj *Object, lost, gained map[types.ObjID][]string, other map[types.ObjID]bool) bool {
	for ancestorID, names := range lost {
		if other[ancestorID] {
			continue
		}
		for _, name := range names {
			if prop, ok := obj.properties.lookup(name); ok && !prop.defined {
				return true
			}
		}
	}
	for ancestorID, names := range gained {
		if !other[ancestorID] && len(names) > 0 {
			return true
		}
	}
	return false
}

// sameNameSlots returns obj's slots of each name that has two definitions above
// obj before or after the move, or nil: a name it holds two slots of, and a
// gained one it already has from another ancestor.
func sameNameSlots(obj *Object, lost, gained map[types.ObjID][]string, other map[types.ObjID]bool) map[string][]Property {
	var slots map[string][]Property
	for _, name := range obj.properties.shadowedNames() {
		lazySet(&slots, name, obj.properties.named(name))
	}
	for ancestorID, names := range gained {
		if other[ancestorID] {
			continue
		}
		for _, name := range names {
			if prop, ok := obj.properties.lookup(name); ok && !prop.defined && slots[name] == nil && !loses(lost, other, name) {
				lazySet(&slots, name, []Property{prop})
			}
		}
	}
	return slots
}

func loses(lost map[types.ObjID][]string, other map[types.ObjID]bool, name string) bool {
	for ancestorID, names := range lost {
		if !other[ancestorID] && slices.Contains(names, name) {
			return true
		}
	}
	return false
}

// rebuild builds current's inherited slots from its parents, keeping those of
// ancestors common to its old and new ancestry, and rewrites each at r.ts.
func (r slotReseed) rebuild(current *Object, ancestry movedAncestry) bool {
	newProps := r.inherit(current.parents, current.owner)
	old := current.properties
	refsChanged := keepCommonAncestorSlots(current, newProps, keptInheritedNames(current.id, ancestry.moved, ancestry.oldParents, ancestry.object))
	for name, prop := range newProps.all() {
		if !prop.defined {
			prop.version = r.ts
			newProps.put(name, prop)
		}
	}
	current.properties = newProps
	for _, name := range old.shadowedNames() {
		// The new parents define the name once at most, or the move is refused.
		from, _ := newProps.lookup(name)
		if ancestry.relayout(current, name, old.named(name), from, r.ts) {
			refsChanged = true
		}
	}
	return refsChanged
}

// gainedSlot is the moved object's slot of a property defined by an ancestor it
// gained.
type gainedSlot struct {
	ancestorID types.ObjID
	name       string
	from       Property
}

// applyAncestorChange removes obj's slots of the properties defined by the
// ancestors in lost, and gives it a new clear slot, at ts, for each of gained,
// skipping the ancestors in other and the names in skip. Slots obj defines
// stay. New clear slots carry no direct references, so only the removal or
// replacement of an existing value can change the index.
func applyAncestorChange(obj *Object, lost map[types.ObjID][]string, gained []gainedSlot, other map[types.ObjID]bool, skip map[string][]Property, ts uint64) bool {
	refsChanged := false
	for ancestorID, names := range lost {
		if other[ancestorID] {
			continue
		}
		for _, name := range names {
			if skip[name] != nil {
				continue
			}
			if prop, ok := obj.properties.lookup(name); ok && !prop.defined {
				refsChanged = refsChanged || prop.value.MayHoldFinalizable()
				obj.properties.remove(name)
			}
		}
	}
	for _, g := range gained {
		if other[g.ancestorID] || skip[g.name] != nil {
			continue
		}
		if prop, ok := obj.properties.lookup(g.name); ok {
			if prop.defined {
				continue
			}
			refsChanged = refsChanged || prop.value.MayHoldFinalizable()
		}
		slot := inheritedSlot(g.from, obj.owner)
		slot.version = ts
		obj.properties.put(g.name, slot)
	}
	return refsChanged
}

// otherAncestors returns, for an object in moved's subtree (inSubtree), the
// ancestors it reaches through a parent outside the subtree. Results are
// memoized and shared between objects; callers must not modify them.
func otherAncestors(moved types.ObjID, inSubtree subtreeSet, object func(types.ObjID) *Object) func(types.ObjID) map[types.ObjID]bool {
	memo := map[types.ObjID]map[types.ObjID]bool{moved: nil}
	outside := make(map[types.ObjID]map[types.ObjID]bool)
	var others func(types.ObjID) map[types.ObjID]bool
	others = func(id types.ObjID) map[types.ObjID]bool {
		if set, ok := memo[id]; ok {
			return set
		}
		var result map[types.ObjID]bool
		shared := true
		current := object(id)
		if current != nil {
			for _, parentID := range current.parents {
				var set map[types.ObjID]bool
				if inSubtree.has(parentID) {
					set = others(parentID)
				} else {
					if outside[parentID] == nil {
						outside[parentID] = ancestorSet([]types.ObjID{parentID}, object)
					}
					set = outside[parentID]
				}
				switch {
				case len(set) == 0:
				case result == nil:
					result = set
				default:
					if shared {
						result = maps.Clone(result)
						shared = false
					}
					maps.Copy(result, set)
				}
			}
		}
		memo[id] = result
		return result
	}
	return others
}

// subtreeSet is the set of objects inheritanceSubtree returned. A leaf, the
// usual case, is its root alone and allocates no map.
type subtreeSet struct {
	root        types.ObjID
	descendants map[types.ObjID]bool
}

func (s subtreeSet) has(id types.ObjID) bool {
	return id == s.root || s.descendants[id]
}

// inheritanceSubtree returns id and its descendants, children and anonymous
// children, each once and after the parent it was first reached from, and the
// same objects as a set.
func inheritanceSubtree(id types.ObjID, object func(types.ObjID) *Object) ([]types.ObjID, subtreeSet) {
	subtree := []types.ObjID{id}
	in := subtreeSet{root: id}
	for i := 0; i < len(subtree); i++ {
		current := object(subtree[i])
		if current == nil {
			continue
		}
		for _, children := range [2][]types.ObjID{current.children.ids(), current.anonymousChildren.ids()} {
			for _, childID := range children {
				if !in.has(childID) && object(childID) != nil {
					if in.descendants == nil {
						in.descendants = make(map[types.ObjID]bool)
					}
					in.descendants[childID] = true
					subtree = append(subtree, childID)
				}
			}
		}
	}
	return subtree, in
}

// changedAncestors returns the ancestors that an object moving from oldParents
// to newParents loses, and those it gains, each with the names of the
// properties it defines.
func changedAncestors(oldParents, newParents []types.ObjID, object func(types.ObjID) *Object) (lost, gained map[types.ObjID][]string) {
	oldAncestry, newAncestry := ancestorSet(oldParents, object), ancestorSet(newParents, object)
	// The maps are made only when an ancestor defines something; callers
	// read and range over a nil map as an empty one.
	only := func(ancestry, other map[types.ObjID]bool) map[types.ObjID][]string {
		var defs map[types.ObjID][]string
		for ancestorID := range ancestry {
			ancestor := object(ancestorID)
			if other[ancestorID] || ancestor == nil {
				continue
			}
			for name, prop := range ancestor.properties.all() {
				if prop.defined {
					if defs == nil {
						defs = make(map[types.ObjID][]string)
					}
					defs[ancestorID] = append(defs[ancestorID], name)
				}
			}
		}
		return defs
	}
	return only(oldAncestry, newAncestry), only(newAncestry, oldAncestry)
}

// ancestorSet returns parents and all their ancestors.
func ancestorSet(parents []types.ObjID, object func(types.ObjID) *Object) map[types.ObjID]bool {
	seen := make(map[types.ObjID]bool)
	queue := append([]types.ObjID(nil), parents...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		if current := object(id); current != nil {
			queue = append(queue, current.parents...)
		}
	}
	return seen
}

// keptInheritedNames returns the names of the properties defined by an
// ancestor of id in both its old and new ancestry, where the old ancestry has
// moved's parents as movedOldParents. id keeps its slots for these across the
// change of parents (Toast db_properties.cc:950-962). Another ancestor
// defining the same name does not count.
func keptInheritedNames(id, moved types.ObjID, movedOldParents []types.ObjID, object func(types.ObjID) *Object) map[string]bool {
	ancestry := func(old bool) map[types.ObjID]bool {
		seen := make(map[types.ObjID]bool)
		queue := []types.ObjID{id}
		for len(queue) > 0 {
			currentID := queue[0]
			queue = queue[1:]
			parents := movedOldParents
			if !old || currentID != moved {
				current := object(currentID)
				if current == nil {
					continue
				}
				parents = current.parents
			}
			for _, parentID := range parents {
				if !seen[parentID] {
					seen[parentID] = true
					queue = append(queue, parentID)
				}
			}
		}
		return seen
	}
	oldAncestry := ancestry(true)
	kept := make(map[string]bool)
	for ancestorID := range ancestry(false) {
		ancestor := object(ancestorID)
		if !oldAncestry[ancestorID] || ancestor == nil {
			continue
		}
		for name, prop := range ancestor.properties.all() {
			if prop.defined {
				kept[name] = true
			}
		}
	}
	return kept
}

// keepCommonAncestorSlots puts into newProps, built from obj's new parents,
// obj's existing slot for each name in kept, and every slot obj defines. It
// reports whether a discarded slot may have contained direct references.
func keepCommonAncestorSlots(obj *Object, newProps propTable, kept map[string]bool) bool {
	refsChanged := false
	for name, prop := range obj.properties.all() {
		if prop.defined {
			newProps.put(name, prop)
			continue
		}
		if _, inherited := newProps.lookup(name); inherited && kept[name] {
			newProps.put(name, prop)
		} else {
			refsChanged = refsChanged || prop.value.MayHoldFinalizable()
		}
	}
	return refsChanged
}

func (s *Store) findPropertyLocked(objID types.ObjID, name string) (string, Property, types.ErrorCode) {
	// Fast path: every object's map already carries its inherited properties
	// (copyInheritedPropertiesLocked seeds them as clear entries), so a
	// non-clear hit on the object itself is the final answer — identical to the
	// BFS's first iteration, without the per-call visited map and queue. Only a
	// clear entry (value lives on an ancestor) or a miss needs the walk.
	if self := s.liveObjectLocked(objID); validLiveObject(self) {
		if actualName, prop, ok := self.properties.find(name); ok && !prop.clear {
			return actualName, prop, types.E_NONE
		}
	}

	var targetProp Property
	var targetName string
	targetFound := false
	visited := make(map[types.ObjID]bool)
	queue := []types.ObjID{objID}

	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]

		if visited[currentID] {
			continue
		}
		visited[currentID] = true

		current := s.parentObjectLocked(currentID)
		if currentID == objID {
			current = s.liveObjectLocked(currentID)
		}
		if !validLiveObject(current) {
			continue
		}

		if actualName, prop, ok := current.properties.find(name); ok {
			if !targetFound {
				targetProp = prop
				targetName = actualName
				targetFound = true
			}
			if !prop.clear {
				if targetProp.clear {
					targetProp.value = prop.value
					targetProp.clear = false
					return targetName, targetProp, types.E_NONE
				}
				return actualName, prop, types.E_NONE
			}
			// A clear value is the first parent's that has the property
			// (Toast db_find_property), so no object found earlier matters.
			queue = queue[:0]
		}

		queue = append(queue, current.parents...)
	}

	return "", Property{}, types.E_PROPNF
}

func validLiveObject(obj *Object) bool {
	return obj != nil && !obj.recycled && !obj.flags.Has(FlagInvalid)
}

// DefinedProperty returns a read-only view of a property defined directly on the
// object.
func (s *Store) DefinedProperty(objID types.ObjID, name string) (PropertyView, bool, types.ErrorCode) {
	prop, ok, err := s.DirectTxn().LocalProperty(objID, name)
	if err != types.E_NONE || !ok || !prop.Defined {
		return PropertyView{}, false, err
	}
	return prop, true, types.E_NONE
}

// propagatePropertyToDescendantsLocked gives each descendant of objID, as an
// exclusive commit is building it, the inherited slot of a definition.
func (s *Store) propagatePropertyToDescendantsLocked(changes definitionChanges, objID types.ObjID, name string, prop Property, ts uint64) {
	images := changes.images
	queue := []types.ObjID{objID}
	visited := map[types.ObjID]bool{objID: true}
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		current := images.view(currentID)
		if !validLiveObject(current) {
			continue
		}
		for _, childID := range current.children.ids() {
			if visited[childID] {
				continue
			}
			visited[childID] = true
			child := images.view(childID)
			if !validLiveObject(child) {
				continue
			}
			if images.creates(childID) {
				queue = append(queue, childID)
				continue
			}
			if actualName, existing, ok := child.properties.find(name); ok {
				if existing.defined {
					queue = append(queue, childID)
					continue
				}
				// Another ancestor defines the name too.
				child = images.own(child, false)
				changes.insert(child, objID, actualName, inheritedSlot(prop, child.owner), ts)
				stampObjectProperties(child, ts)
				queue = append(queue, childID)
				continue
			}
			child = images.own(child, false)
			slot := inheritedSlot(prop, child.owner)
			slot.version = ts
			child.properties.put(propertyNameKey(name), slot)
			stampObjectProperties(child, ts)
			queue = append(queue, childID)
		}
		// Anonymous children get the slot too (Toast insert_prop_recursively,
		// db_properties.cc:162-166, :176-179).
		for _, anonID := range current.anonymousChildren.ids() {
			if visited[anonID] {
				continue
			}
			visited[anonID] = true
			anon := images.view(anonID)
			if !validLiveObject(anon) {
				continue
			}
			if actualName, existing, ok := anon.properties.find(name); ok {
				if existing.defined {
					continue
				}
				anon = images.own(anon, false)
				changes.insert(anon, objID, actualName, inheritedSlot(prop, anon.owner), ts)
				stampObjectProperties(anon, ts)
				continue
			}
			anon = images.own(anon, false)
			slot := inheritedSlot(prop, anon.owner)
			slot.version = ts
			anon.properties.put(propertyNameKey(name), slot)
			stampObjectProperties(anon, ts)
		}
	}
}

// removeInheritedPropertyLocked takes a deleted definition's inherited slot
// away from each descendant of objID, as an exclusive commit is building it.
func (s *Store) removeInheritedPropertyLocked(changes definitionChanges, objID types.ObjID, name string, ts uint64) {
	images := changes.images
	remove := func(obj *Object) {
		actualName, prop, ok := obj.properties.find(name)
		switch {
		case !ok:
		case obj.properties.shadows():
			changes.take(obj, objID, actualName, ts)
		case !prop.defined:
			obj = images.own(obj, prop.value.MayHoldFinalizable())
			obj.properties.remove(actualName)
			stampObjectProperties(obj, ts)
		}
	}
	queue := []types.ObjID{objID}
	visited := map[types.ObjID]bool{objID: true}
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		current := images.view(currentID)
		if !validLiveObject(current) {
			continue
		}
		for _, childID := range current.children.ids() {
			if visited[childID] {
				continue
			}
			visited[childID] = true
			child := images.view(childID)
			if !validLiveObject(child) {
				continue
			}
			if !images.creates(childID) {
				remove(child)
			}
			queue = append(queue, childID)
		}
		// Anonymous children lose the slot too (Toast remove_prop_recursively,
		// db_properties.cc:325-328, :340-341).
		for _, anonID := range current.anonymousChildren.ids() {
			if visited[anonID] {
				continue
			}
			visited[anonID] = true
			anon := images.view(anonID)
			if !validLiveObject(anon) {
				continue
			}
			remove(anon)
		}
	}
}

// renameInheritedPropertiesLocked moves each descendant's inherited slot for
// the renames of a property objID defines, as an exclusive commit is building
// it.
func (s *Store) renameInheritedPropertiesLocked(changes definitionChanges, objID types.ObjID, renames []propertyRename, ts uint64) {
	images := changes.images
	move := func(obj *Object) {
		if changes.sharesName(obj, renames) {
			changes.rename(obj, objID, renames, ts)
			return
		}
		for _, rename := range renames {
			if prop, ok := obj.properties.lookup(propertyNameKey(rename.from)); ok && !prop.defined {
				obj = images.own(obj, false)
				renameSlots(obj, renames, true, ts)
				stampObjectProperties(obj, ts)
				return
			}
		}
	}
	queue := []types.ObjID{objID}
	visited := map[types.ObjID]bool{objID: true}
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		current := images.view(currentID)
		if !validLiveObject(current) {
			continue
		}
		for _, childID := range current.children.ids() {
			if visited[childID] {
				continue
			}
			visited[childID] = true
			if child := images.view(childID); validLiveObject(child) {
				if !images.creates(childID) {
					move(child)
				}
				queue = append(queue, childID)
			}
		}
		for _, anonID := range current.anonymousChildren.ids() {
			if visited[anonID] {
				continue
			}
			visited[anonID] = true
			if anon := images.view(anonID); validLiveObject(anon) {
				move(anon)
			}
		}
	}
}

// renameSlots moves obj's slot under each rename's from to its to: a definer's
// defined slots, or with inherited a descendant's inherited ones. Every slot
// leaves before any arrives, so renames that swap two names keep both. A
// definer's definition-order entries take the new names. A nonzero ts stamps
// the moved slots; zero keeps their versions.
func renameSlots(obj *Object, renames []propertyRename, inherited bool, ts uint64) {
	type move struct {
		to   string
		prop Property
	}
	moves := make([]move, 0, len(renames))
	for _, rename := range renames {
		key, prop, ok := obj.properties.find(rename.from)
		if !ok || prop.defined == inherited {
			continue
		}
		obj.properties.remove(key)
		if ts != 0 {
			prop.version = ts
		}
		moves = append(moves, move{to: rename.to, prop: prop})
	}
	for _, m := range moves {
		obj.properties.put(propertyNameKey(m.to), m.prop)
	}
	if inherited {
		return
	}
	for i, name := range obj.propOrder {
		for _, rename := range renames {
			if types.EqualFoldASCII(name, rename.from) {
				obj.propOrder[i] = rename.to
				break
			}
		}
	}
}

// removeStringFold removes entries matching value case-insensitively. Used for
// propOrder maintenance, where entries keep display case but callers hold the
// canonical (lowercase) property key.
func removeStringFold(items []string, value string) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		if !types.EqualFoldASCII(item, value) {
			result = append(result, item)
		}
	}
	return result
}
