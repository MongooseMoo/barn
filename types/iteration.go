package types

// IterationLen is the limit for a lazy loop's 1-based cursor. Strings use
// byte offsets. Some map keys compare equal in the ordered tree despite
// occupying distinct storage slots.
func (v Value) IterationLen() int {
	if v.Type() == TYPE_MAP {
		return v.mapToastRoot().subtreeSize()
	}
	return v.Len()
}

// MapIterator remembers the unvisited part of an in-order walk. The map and
// position alone determine the result, so a restored frame can start empty.
type MapIterator struct {
	root, right *toastLookupNode
	pending     []*toastLookupNode
	next        int
}

// PairAt reads a 1-based position. Sequential reads visit each node once.
// After a nested loop or a checkpoint, seek by subtree size in O(log n).
func (it *MapIterator) PairAt(v Value, position int) (key, value Value, ok bool) {
	root := v.mapToastRoot()
	node := it.right
	if root != it.root || position != it.next {
		if position < 1 || position > root.subtreeSize() {
			return None, None, false
		}
		clear(it.pending[:cap(it.pending)])
		it.pending = it.pending[:0]
		it.root = root
		node = root
		for skip := position - 1; skip > 0; {
			left := node.link[0].subtreeSize()
			if skip <= left {
				it.pending = append(it.pending, node)
				node = node.link[0]
			} else {
				skip -= left + 1
				node = node.link[1]
			}
		}
	}
	for node != nil {
		it.pending = append(it.pending, node)
		node = node.link[0]
	}
	if len(it.pending) == 0 {
		return None, None, false
	}
	last := len(it.pending) - 1
	node = it.pending[last]
	it.pending = it.pending[:last]
	it.right = node.link[1]
	it.next = position + 1
	return node.entry.key, node.entry.val, true
}

// IterationColumns preserves the container's iteration snapshot as separate
// value/key columns. Keys remain roots even when the loop binds only values.
// Non-map columns use integer zero as the positional-key sentinel.
func (container Value) IterationColumns() (values, keys Value, code ErrorCode) {
	keys = NewInt(0)
	switch container.Type() {
	case TYPE_LIST:
		values = container
	case TYPE_MAP:
		valueColumn, keyColumn := container.MapColumns()
		values, keys = NewList(valueColumn), NewList(keyColumn)
	case TYPE_STR:
		chars := SplitChars(container.Str())
		elements := make([]Value, len(chars))
		for index, char := range chars {
			elements[index] = NewStr(char)
		}
		values = NewList(elements)
	default:
		return None, None, E_TYPE
	}
	return values, keys, E_NONE
}
