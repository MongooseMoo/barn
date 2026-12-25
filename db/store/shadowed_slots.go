package store

import (
	"slices"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/types"
)

// An object has a slot for every definition its ancestors make, and two
// ancestors can define one name: add_property looks only at the ancestors and
// descendants of the object it changes, never at a descendant's other parents
// (Toast db_add_propdef, db_properties.cc). The name means the first definition
// in depth-first ancestor order (db_find_property), whose slot is stored under
// the name. The others keep their values, owners and permissions under shadowed
// keys: rank 1 is the next definition in that order, and so on.
//
// An object's ancestor order is its parents' orders joined, each ancestor at its
// first place. So the first parent that has a slot for the name has the same
// first definition, and reading a property never looks at a shadowed slot.
//
// shadowMark separates the name from the rank. A database stores names as C
// strings, so no property name contains it.
const shadowMark = "\x00"

func shadowedKey(key string, rank int) string {
	if rank == 0 {
		return key
	}
	return key + shadowMark + strconv.Itoa(rank)
}

func isShadowedKey(key string) bool { return strings.Contains(key, shadowMark) }

func splitShadowedKey(key string) (name string, rank int) {
	name, suffix, shadowed := strings.Cut(key, shadowMark)
	if shadowed {
		rank, _ = strconv.Atoi(suffix)
	}
	return name, rank
}

// ShadowedSlotName names the slot that rank earlier slots of the same name
// shadow, in the order an object's slots are saved.
func ShadowedSlotName(name string, rank int) string { return shadowedKey(name, rank) }

// SlotPropertyName is the property name a slot name was made from.
func SlotPropertyName(name string) string {
	name, _, _ = strings.Cut(name, shadowMark)
	return name
}

// shadows reports whether t may hold a shadowed slot. False is certain.
func (t propTable) shadows() bool {
	s := t.s
	return s != nil && (s.shadowed || (s.base != nil && s.base.shape.shadowed))
}

// named returns the slots of one name, in rank order.
func (t propTable) named(key string) []Property {
	var slots []Property
	for {
		slot, ok := t.lookup(shadowedKey(key, len(slots)))
		if !ok {
			return slots
		}
		slots = append(slots, slot)
	}
}

// shadowedNames returns each name t holds more than one slot of.
func (t propTable) shadowedNames() []string {
	if !t.shadows() {
		return nil
	}
	var names []string
	for key := range t.all() {
		if name, rank := splitShadowedKey(key); rank == 1 {
			names = append(names, name)
		}
	}
	return names
}

// putNamed makes slots all the slots of one name, each at version ts.
func (t propTable) putNamed(key string, slots []Property, ts uint64) {
	had := len(t.named(key))
	for rank, slot := range slots {
		slot.version = ts
		t.put(shadowedKey(key, rank), slot)
	}
	for rank := len(slots); rank < had; rank++ {
		t.remove(shadowedKey(key, rank))
	}
}

func insertSlot(slots []Property, rank int, slot Property) []Property {
	return slices.Insert(slots, min(rank, len(slots)), slot)
}

// takeSlot removes and returns the slot at rank, if there is one.
func takeSlot(slots []Property, rank int) ([]Property, Property, bool) {
	if rank >= len(slots) {
		return slots, Property{}, false
	}
	slot := slots[rank]
	return slices.Delete(slots, rank, rank+1), slot, true
}

// definers returns the objects that define a property, among id and its
// ancestors, in the order their slots have in id. parents returns nil for an
// object that is not valid.
func definers(id types.ObjID, parents func(types.ObjID) ([]types.ObjID, bool), defines func(types.ObjID) bool) []types.ObjID {
	var found []types.ObjID
	visited := make(map[types.ObjID]bool)
	var visit func(types.ObjID)
	visit = func(id types.ObjID) {
		if visited[id] {
			return
		}
		visited[id] = true
		up, valid := parents(id)
		if !valid {
			return
		}
		if defines(id) {
			found = append(found, id)
		}
		for _, parentID := range up {
			visit(parentID)
		}
	}
	visit(id)
	return found
}

func definesKey(obj *Object, key string) bool {
	prop, ok := obj.properties.lookup(key)
	return ok && prop.defined
}

// definerRank returns the rank in id of the slot for definer's property key: how
// many other definitions of the name come before it.
func (tx *StoreTxn) definerRank(id, definer types.ObjID, key string) int {
	return slices.Index(definers(id, func(id types.ObjID) ([]types.ObjID, bool) {
		obj := tx.object(id)
		if !validLiveObject(obj) {
			return nil, false
		}
		tx.markObjectParentsRead(id, obj)
		tx.markPropertyShapeScan(id, obj)
		return obj.parents, true
	}, func(id types.ObjID) bool {
		return id == definer || definesKey(tx.object(id), key)
	}), definer)
}

// stageNamedSlots makes slots all the slots of one name in obj, the
// transaction's own view of id. It stages every one of them, changed or not, so
// a concurrent task that changes any slot of the name conflicts.
func (tx *StoreTxn) stageNamedSlots(id types.ObjID, obj *Object, key string, slots []Property, stagedDefine bool) {
	had := len(obj.properties.named(key))
	st := tx.ensureStage()
	for rank, slot := range slots {
		name := shadowedKey(key, rank)
		obj.properties.put(name, slot)
		writeKey := propertyWriteKey{objID: id, name: name}
		delete(st.propertyDeletes, writeKey)
		if _, defined := st.propertyDefines[writeKey]; !defined {
			lazySet(&tx.propertyWrites, writeKey, &propertyWrite{name: name, prop: slot})
		}
	}
	for rank := len(slots); rank < had; rank++ {
		name := shadowedKey(key, rank)
		obj.properties.remove(name)
		writeKey := propertyWriteKey{objID: id, name: name}
		delete(tx.propertyWrites, writeKey)
		tx.stageInheritedPropertyDelete(writeKey, name, stagedDefine)
	}
}

// readNamedSlots returns the slots of one name in obj and records the read of
// each. Keyed map dependencies are kept by slot key, so they become whole reads
// before the slots move.
func (tx *StoreTxn) readNamedSlots(id types.ObjID, obj *Object, key string) []Property {
	tx.degradeMapKeysVia(DegradeRename)
	slots := obj.properties.named(key)
	if len(slots) == 0 {
		tx.markPropertyShapeScan(id, obj)
	}
	for rank, slot := range slots {
		tx.markPropertyReadKey(id, shadowedKey(key, rank), slot)
	}
	return slots
}

// uncoverOwnSlot gives obj's name the slot its own definition shadowed, once
// that definition is gone. Only a loaded database has such a slot.
func (tx *StoreTxn) uncoverOwnSlot(id types.ObjID, obj *Object, key string) {
	if !obj.properties.shadows() {
		return
	}
	if _, shadowed := obj.properties.lookup(shadowedKey(key, 1)); !shadowed {
		return
	}
	tx.degradeMapKeysVia(DegradeRename)
	var slots []Property
	for rank := 1; ; rank++ {
		slot, ok := obj.properties.lookup(shadowedKey(key, rank))
		if !ok {
			break
		}
		tx.markPropertyReadKey(id, shadowedKey(key, rank), slot)
		slots = append(slots, slot)
	}
	// Name the first of them, so every rank is counted when they move down.
	obj.properties.put(key, slots[0])
	tx.stageNamedSlots(id, obj, key, slots, false)
}

// definitionChanges answers, while an exclusive commit gives descendants the
// slots of its definition changes one after another, who defines a name after
// the changes made so far.
type definitionChanges struct {
	images  commitImages
	changed map[propertyWriteKey]bool
}

func (c definitionChanges) set(id types.ObjID, key string, defined bool) {
	c.changed[propertyWriteKey{objID: id, name: key}] = defined
}

func (c definitionChanges) rank(id, definer types.ObjID, key string) int {
	return slices.Index(definers(id, func(id types.ObjID) ([]types.ObjID, bool) {
		obj := c.images.view(id)
		if !validLiveObject(obj) {
			return nil, false
		}
		return obj.parents, true
	}, func(id types.ObjID) bool {
		if id == definer {
			return true
		}
		if defined, changed := c.changed[propertyWriteKey{objID: id, name: key}]; changed {
			return defined
		}
		live := c.images.s.liveObjectLocked(id)
		return validLiveObject(live) && definesKey(live, key)
	}), definer)
}

// setRenamed records definer's renames as done, or as not done yet.
func (c definitionChanges) setRenamed(definer types.ObjID, renames []propertyRename, done bool) {
	for _, rename := range renames {
		if done {
			c.set(definer, propertyNameKey(rename.from), false)
		} else {
			c.set(definer, propertyNameKey(rename.to), false)
		}
	}
	for _, rename := range renames {
		if done {
			c.set(definer, propertyNameKey(rename.to), true)
		} else {
			c.set(definer, propertyNameKey(rename.from), true)
		}
	}
}

// insert gives obj, which the commit owns, a slot for definer's property.
func (c definitionChanges) insert(obj *Object, definer types.ObjID, key string, slot Property, ts uint64) {
	obj.properties.putNamed(key, insertSlot(obj.properties.named(key), c.rank(obj.id, definer, key), slot), ts)
}

// take removes and returns obj's slot for definer's property.
func (c definitionChanges) take(obj *Object, definer types.ObjID, key string, ts uint64) (Property, bool) {
	slots, slot, ok := takeSlot(obj.properties.named(key), c.rank(obj.id, definer, key))
	if !ok || slot.defined {
		return Property{}, false
	}
	obj = c.images.own(obj, slot.value.MayHoldFinalizable())
	obj.properties.putNamed(key, slots, ts)
	stampObjectProperties(obj, ts)
	return slot, true
}

// sharesName reports whether obj may hold another definition's slot of a name
// the renames take or give.
func (c definitionChanges) sharesName(obj *Object, renames []propertyRename) bool {
	if obj.properties.shadows() {
		return true
	}
	for _, rename := range renames {
		to := propertyNameKey(rename.to)
		if _, taken := obj.properties.lookup(to); taken && !slices.ContainsFunc(renames, func(r propertyRename) bool { return propertyNameKey(r.from) == to }) {
			return true
		}
	}
	return false
}

// rename moves obj's slots for definer's renamed properties. Every slot leaves
// before any arrives, so renames that swap two names keep both.
func (c definitionChanges) rename(obj *Object, definer types.ObjID, renames []propertyRename, ts uint64) {
	taken := make([]Property, len(renames))
	found := make([]bool, len(renames))
	c.setRenamed(definer, renames, false)
	for i, rename := range renames {
		taken[i], found[i] = c.take(c.images.view(obj.id), definer, propertyNameKey(rename.from), ts)
	}
	c.setRenamed(definer, renames, true)
	for i, rename := range renames {
		if found[i] {
			c.insert(c.images.view(obj.id), definer, propertyNameKey(rename.to), taken[i], ts)
		}
	}
}

// movedAncestry gives the ancestors of the objects below moved before and after
// it changed parents.
type movedAncestry struct {
	moved      types.ObjID
	oldParents []types.ObjID
	object     func(types.ObjID) *Object
}

func (a movedAncestry) definers(id types.ObjID, key string, old bool) []types.ObjID {
	return definers(id, func(id types.ObjID) ([]types.ObjID, bool) {
		obj := a.object(id)
		if obj == nil {
			return nil, false
		}
		if old && id == a.moved {
			return a.oldParents, true
		}
		return obj.parents, true
	}, func(id types.ObjID) bool { return definesKey(a.object(id), key) })
}

// rekey returns the key that the slot stored in id under key has after the move.
// It reports false when the slot's definition is no longer above id.
func (a movedAncestry) rekey(id types.ObjID, key string) (string, bool) {
	name, rank := splitShadowedKey(key)
	before := a.definers(id, name, true)
	if rank >= len(before) {
		return "", false
	}
	rank = slices.Index(a.definers(id, name, false), before[rank])
	return shadowedKey(name, max(rank, 0)), rank >= 0
}

// relayout orders the slots of one name in obj, which were slots, by obj's new
// ancestry: the slot of a definition obj keeps, and a clear slot for a new one
// (Toast relayout_properties, db_properties.cc). gained is what a clear slot
// copies its permissions from. It reports whether a value that may hold a
// reference went away.
func (a movedAncestry) relayout(obj *Object, key string, slots []Property, gained Property, ts uint64) bool {
	before, after := a.definers(obj.id, key, true), a.definers(obj.id, key, false)
	next := make([]Property, 0, len(after))
	for _, definer := range after {
		if rank := slices.Index(before, definer); rank >= 0 && rank < len(slots) {
			next = append(next, slots[rank])
		} else {
			next = append(next, inheritedSlot(gained, obj.owner))
		}
	}
	dropped := false
	for rank, slot := range slots {
		if slot.value.MayHoldFinalizable() && (rank >= len(before) || !slices.Contains(after, before[rank])) {
			dropped = true
		}
	}
	obj.properties.putNamed(key, next, ts)
	return dropped
}
