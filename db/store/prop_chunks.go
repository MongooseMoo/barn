package store

import (
	"slices"
	"sync/atomic"

	"github.com/MongooseMoo/barn/types"
)

// Each edit owns the nodes it allocated. A clone can freeze the edit from
// any reader of the table, and then both tables can reuse its immutable
// nodes. Writers are still serialized by the table's caller.
type propEdit struct {
	frozen   atomic.Bool
	revision uint64 // writer only, changes before slots may move
}

type propChunkKey interface{ int32 | string }

type propSlot[K propChunkKey] struct {
	idx     K
	removed bool
	prop    Property
}

// propChunk is a balanced search tree with sorted, bounded leaf blocks.
// A branch separates keys below its pivot from keys at or above it.
// An edit to a shared root copies the leaf block and its ancestor nodes.
const propChunkSize = 16

type propChunk[K propChunkKey] struct {
	edit        *propEdit
	left, right *propChunk[K]
	pivot       K
	height      int
	slots       []propSlot[K]
}

func (c *propChunk[K]) depth() int {
	if c == nil {
		return 0
	}
	return c.height
}

func (c *propChunk[K]) editable(edit *propEdit) *propChunk[K] {
	if c.edit == edit {
		return c
	}
	owned := *c
	owned.edit = edit
	owned.slots = slices.Clone(c.slots)
	return &owned
}

func (c *propChunk[K]) rotateLeft(edit *propEdit) *propChunk[K] {
	right := c.right.editable(edit)
	c.right, right.left = right.left, c
	c.height = 1 + max(c.left.height, c.right.height)
	right.height = 1 + max(right.left.height, right.right.height)
	return right
}

func (c *propChunk[K]) rotateRight(edit *propEdit) *propChunk[K] {
	left := c.left.editable(edit)
	c.left, left.right = left.right, c
	c.height = 1 + max(c.left.height, c.right.height)
	left.height = 1 + max(left.left.height, left.right.height)
	return left
}

// rebalance is called after a leaf splits or disappears. A branch needs two
// children, so removing either child also removes its now redundant branch.
func (c *propChunk[K]) rebalance(edit *propEdit) *propChunk[K] {
	switch {
	case c.left == nil:
		return c.right
	case c.right == nil:
		return c.left
	case c.left.height > c.right.height+1:
		if c.left.right.depth() > c.left.left.depth() {
			c.left = c.left.editable(edit).rotateLeft(edit)
		}
		return c.rotateRight(edit)
	case c.right.height > c.left.height+1:
		if c.right.left.depth() > c.right.right.depth() {
			c.right = c.right.editable(edit).rotateRight(edit)
		}
		return c.rotateLeft(edit)
	}
	c.height = 1 + max(c.left.height, c.right.height)
	return c
}

func propSlotPosition[K propChunkKey](slots []propSlot[K], key K) (int, bool) {
	lo, hi := 0, len(slots)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if slots[mid].idx < key {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, lo < len(slots) && slots[lo].idx == key
}

func (c *propChunk[K]) leaf(key K) *propChunk[K] {
	for c != nil && c.left != nil {
		if key < c.pivot {
			c = c.left
		} else {
			c = c.right
		}
	}
	return c
}

func (c *propChunk[K]) lookup(key K) (propSlot[K], bool) {
	c = c.leaf(key)
	if c != nil {
		if i, found := propSlotPosition(c.slots, key); found {
			return c.slots[i], true
		}
	}
	return propSlot[K]{}, false
}

func (c *propChunk[K]) privateSlot(edit *propEdit, key K) *Property {
	c = c.leaf(key)
	if c == nil || c.edit != edit {
		return nil
	}
	i, found := propSlotPosition(c.slots, key)
	if !found || c.slots[i].removed {
		return nil
	}
	return &c.slots[i].prop
}

func (c *propChunk[K]) restamp(edit *propEdit, version func(K, Property) uint64) *propChunk[K] {
	if c == nil {
		return nil
	}
	if c.left != nil {
		if left, right := c.left.restamp(edit, version), c.right.restamp(edit, version); left != c.left || right != c.right {
			c = c.editable(edit)
			c.left, c.right = left, right
		}
		return c
	}
	for i := range c.slots {
		if c.slots[i].removed {
			continue
		}
		if v := version(c.slots[i].idx, c.slots[i].prop); v != c.slots[i].prop.version {
			c = c.editable(edit)
			c.slots[i].prop.version = v
		}
	}
	return c
}

func (c *propChunk[K]) put(edit *propEdit, slot propSlot[K]) (*propChunk[K], bool, bool) {
	if c == nil {
		c = &propChunk[K]{edit: edit, height: 1, slots: []propSlot[K]{slot}}
		return c, false, false
	}
	c = c.editable(edit)
	if c.left != nil {
		var found, removed bool
		if slot.idx < c.pivot {
			c.left, found, removed = c.left.put(edit, slot)
		} else {
			c.right, found, removed = c.right.put(edit, slot)
		}
		return c.rebalance(edit), found, removed
	}
	i, found := propSlotPosition(c.slots, slot.idx)
	if found {
		removed := c.slots[i].removed
		c.slots[i] = slot
		return c, true, removed
	}
	c.slots = slices.Insert(c.slots, i, slot)
	if len(c.slots) <= propChunkSize {
		return c, false, false
	}
	mid := len(c.slots) / 2
	right := &propChunk[K]{edit: edit, height: 1, slots: slices.Clone(c.slots[mid:])}
	clear(c.slots[mid:])
	c.slots = c.slots[:mid]
	return &propChunk[K]{edit: edit, height: 2, pivot: right.slots[0].idx, left: c, right: right}, false, false
}

func (c *propChunk[K]) remove(edit *propEdit, key K) (*propChunk[K], bool) {
	if c == nil {
		return nil, false
	}
	if c.left == nil {
		i, found := propSlotPosition(c.slots, key)
		if !found {
			return c, false
		}
		if len(c.slots) == 1 {
			return nil, true
		}
		c = c.editable(edit)
		c.slots = slices.Delete(c.slots, i, i+1)
		return c, true
	}
	if key < c.pivot {
		left, found := c.left.remove(edit, key)
		if !found {
			return c, false
		}
		c = c.editable(edit)
		c.left = left
	} else {
		right, found := c.right.remove(edit, key)
		if !found {
			return c, false
		}
		c = c.editable(edit)
		c.right = right
	}
	return c.rebalance(edit), true
}

// hasOwner reports whether a slot stored here has this owner.
func (c *propChunk[K]) hasOwner(owner types.ObjID) bool {
	if c == nil {
		return false
	}
	if c.left != nil {
		return c.left.hasOwner(owner) || c.right.hasOwner(owner)
	}
	for i := range c.slots {
		if slot := &c.slots[i]; slot.prop.owner == owner && !slot.removed {
			return true
		}
	}
	return false
}

func (c *propChunk[K]) walk(yield func(propSlot[K]) bool) bool {
	if c == nil {
		return true
	}
	if c.left != nil {
		return c.left.walk(yield) && c.right.walk(yield)
	}
	for _, slot := range c.slots {
		if !yield(slot) {
			return false
		}
	}
	return true
}

// propChunksFromSorted takes ownership of slots. Large tables get separate
// leaf blocks so replacing one block cannot retain its old values through a
// neighboring leaf's slice into the original array.
func propChunksFromSorted[K propChunkKey](slots []propSlot[K]) *propChunk[K] {
	if len(slots) <= propChunkSize {
		if len(slots) == 0 {
			return nil
		}
		return &propChunk[K]{height: 1, slots: slots}
	}
	var build func([]propSlot[K]) *propChunk[K]
	build = func(block []propSlot[K]) *propChunk[K] {
		if len(block) <= propChunkSize {
			return &propChunk[K]{height: 1, slots: slices.Clone(block)}
		}
		mid := len(block) / 2
		left, right := build(block[:mid]), build(block[mid:])
		return &propChunk[K]{left: left, right: right, pivot: block[mid].idx, height: 1 + max(left.height, right.height)}
	}
	return build(slots)
}
