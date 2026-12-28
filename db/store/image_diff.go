package store

import (
	"slices"

	"github.com/MongooseMoo/barn/types"
)

// ImageDiff is what a published image has that an earlier one of the same
// object had not. Applied to the earlier image it gives the later one, versions
// and runtime identities aside. It refers to the images' own immutable parts.
type ImageDiff struct {
	ID                  types.ObjID
	Name                string
	Flags               ObjectFlags
	Owner, Location     types.ObjID
	LastMove            types.Value
	Recycled, Anonymous bool
	Parents             IDsDiff
	Children, Contents  IDsDiff
	PropDefsCount       int
	Definitions         []string // the object's own property names, if they changed
	DefinitionsChanged  bool
	Verbs               []VerbDiff // the whole verb list, if it changed
	VerbsChanged        bool
	Base                *SlotBase
	BaseChanged         bool // Slots and Named then list every slot not in Base
	Slots               []SlotDiff
	Named               []SlotDiff
}

// IDsDiff turns the earlier list into its first Head ids, then Insert, then its
// last Tail ids.
type IDsDiff struct {
	Head, Tail int
	Insert     []types.ObjID
}

// VerbDiff is one entry of a verb list: the verb the earlier list had at
// position Same, or View when Same is -1.
type VerbDiff struct {
	Same int
	View VerbView
}

// SlotDiff is a changed property slot: Index in Base, or Key when it is not
// there. Old is the slot's earlier value, or None.
type SlotDiff struct {
	Index   int
	Key     string
	Removed bool
	Slot    PropertyView
	Old     types.Value
}

// SlotBase is an immutable set of clear property slots many objects share.
type SlotBase = propBase

// Len returns how many slots the base has.
func (b *propBase) Len() int { return len(b.shape.keys) }

// At returns the key, owner and perms of slot i.
func (b *propBase) At(i int) (string, types.ObjID, PropertyPerms) {
	return b.shape.keys[i], b.owners[i], b.perms[i]
}

// DiffImages compares two published images of one object. A nil prev gives the
// whole of next. Parts the two share are skipped without looking inside.
func DiffImages(prev, next *Object) ImageDiff {
	first := prev == nil
	if first {
		prev = &Object{}
	}
	d := ImageDiff{
		ID: next.id, Name: next.name, Flags: next.flags, Owner: next.owner, Location: next.location,
		LastMove: next.lastMove, Recycled: next.recycled, Anonymous: next.anonymous,
		Parents:       diffIDs(prev.parents, next.parents),
		Children:      diffEdges(prev.children, next.children),
		Contents:      diffEdges(prev.contents.orderedEdges, next.contents.orderedEdges),
		PropDefsCount: next.propDefsCount,
	}
	// A name is compared as a string, not by its text: a definition deleted and
	// added again is another definition to a WAIF (types.WaifLayout).
	if first || !slices.EqualFunc(prev.propOrder, next.propOrder, types.SameDefinition) {
		d.Definitions, d.DefinitionsChanged = next.propOrder, true
	}
	if first || !slices.Equal(prev.verbList, next.verbList) {
		d.VerbsChanged = true
		at := make(map[*Verb]int, len(prev.verbList))
		for i, verb := range prev.verbList {
			at[verb] = i
		}
		for _, verb := range next.verbList {
			if i, same := at[verb]; same {
				d.Verbs = append(d.Verbs, VerbDiff{Same: i})
			} else {
				d.Verbs = append(d.Verbs, VerbDiff{Same: -1, View: verb.View()})
			}
		}
	}
	d.diffSlots(prev.properties.s, next.properties.s)
	return d
}

func diffEdges(prev, next orderedEdges) IDsDiff {
	if prev.wide != nil && prev.wide == next.wide {
		return IDsDiff{Head: prev.len()}
	}
	return diffIDs(prev.ids(), next.ids())
}

func diffIDs(prev, next []types.ObjID) IDsDiff {
	d := IDsDiff{}
	shorter := min(len(prev), len(next))
	for d.Head < shorter && prev[d.Head] == next[d.Head] {
		d.Head++
	}
	for d.Tail < shorter-d.Head && prev[len(prev)-1-d.Tail] == next[len(next)-1-d.Tail] {
		d.Tail++
	}
	d.Insert = next[d.Head : len(next)-d.Tail]
	return d
}

func (d *ImageDiff) diffSlots(prev, next *propState) {
	if prev == nil {
		prev = &propState{}
	}
	if next == nil {
		next = &propState{}
	}
	d.Base = next.base
	var set *propChunk[int32]
	over := prev.over
	if d.BaseChanged = prev.base != next.base; d.BaseChanged {
		over = nil
	} else {
		set = prev.set
	}
	diffChunks(set, next.set, func(old, slot *setSlot) {
		if slot == nil {
			// The table only marks base slots removed; this is a rebuilt one
			// that no longer overrides the base.
			i := int(old.idx)
			key, owner, perms := next.base.At(i)
			d.Slots = append(d.Slots, SlotDiff{Index: i, Slot: PropertyView{Name: key, Value: types.None, Owner: owner, Perms: perms, Clear: true}, Old: types.None})
			return
		}
		d.Slots = append(d.Slots, SlotDiff{Index: int(slot.idx), Removed: slot.removed, Slot: slot.prop.View(""), Old: earlierValue(old)})
	})
	diffChunks(over, next.over, func(old, slot *propSlot[string]) {
		if slot == nil {
			d.Named = append(d.Named, SlotDiff{Index: -1, Key: old.idx, Removed: true, Old: types.None})
			return
		}
		d.Named = append(d.Named, SlotDiff{Index: -1, Key: slot.idx, Slot: slot.prop.View(slot.idx), Old: earlierValue(old)})
	})
}

func earlierValue[K propChunkKey](old *propSlot[K]) types.Value {
	if old == nil || old.removed || old.prop.clear {
		return types.None
	}
	return old.prop.value
}

// leaves appends c's blocks in key order.
func (c *propChunk[K]) leaves(blocks []*propChunk[K]) []*propChunk[K] {
	switch {
	case c == nil:
		return blocks
	case c.left != nil:
		return c.right.leaves(c.left.leaves(blocks))
	}
	return append(blocks, c)
}

// diffChunks calls changed for each slot that differs, in key order: slot is
// nil for one that is gone and old for one that is new.
func diffChunks[K propChunkKey](prev, next *propChunk[K], changed func(old, slot *propSlot[K])) {
	if prev == next {
		return
	}
	a, b := prev.leaves(nil), next.leaves(nil)
	i, j := 0, 0 // positions in a[0] and b[0]
	for len(a) != 0 || len(b) != 0 {
		switch {
		case len(a) != 0 && i == len(a[0].slots):
			a, i = a[1:], 0
		case len(b) != 0 && j == len(b[0].slots):
			b, j = b[1:], 0
		case i == 0 && j == 0 && len(a) != 0 && len(b) != 0 && a[0] == b[0]:
			a, b = a[1:], b[1:]
		case len(b) == 0 || len(a) != 0 && a[0].slots[i].idx < b[0].slots[j].idx:
			changed(&a[0].slots[i], nil)
			i++
		case len(a) == 0 || b[0].slots[j].idx < a[0].slots[i].idx:
			changed(nil, &b[0].slots[j])
			j++
		default:
			if old, slot := &a[0].slots[i], &b[0].slots[j]; !sameSlot(old, slot) {
				changed(old, slot)
			}
			i++
			j++
		}
	}
}

func sameSlot[K propChunkKey](a, b *propSlot[K]) bool {
	p, q := &a.prop, &b.prop
	return a.removed == b.removed && p.owner == q.owner && p.perms == q.perms &&
		p.clear == q.clear && p.defined == q.defined && p.value.Identical(q.value)
}
