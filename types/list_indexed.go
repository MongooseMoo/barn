package types

import (
	"slices"
	"sync/atomic"
	"unsafe"
)

const indexedListMinLength = 256

// indexedList holds either a persistent map of integer edits (slot == 0)
// or one replacement at a 1-based slot. The latter uses a base with an
// integer placeholder so that removed rows cannot be retained by later edits.
type indexedList struct {
	base         *sliceList
	slot         int
	size         int
	replacements Value
	materialized atomic.Pointer[sliceList]
	edited       int // last changed index, a mismatch witness for property writes
}

func (v Value) indexedList() *indexedList {
	_ = payloadTag[v.tag^int32(TYPE_LIST)]
	return (*indexedList)(v.ref)
}

func (l *indexedList) get(index int) Value {
	if ready := l.materialized.Load(); ready != nil {
		return ready.get(index)
	}
	if l.slot != 0 {
		if index == l.slot {
			return l.replacements
		}
		return l.base.get(index)
	}
	if patched, ok := l.replacements.MapGet(NewInt(int64(index))); ok {
		return patched
	}
	return l.base.get(index)
}

func (l *indexedList) copyElements() []Value {
	elements := slices.Clone(l.base.elements)
	if l.slot != 0 {
		elements[l.slot-1] = l.replacements
	} else if l.replacements.isFlatMap() {
		for _, entry := range l.replacements.flatMap().entries() {
			elements[entry.key.Int()-1] = entry.val
		}
	} else {
		// These maps grow one key at a time, so larger ones have a hash
		// index. Walking its stored entries doesn't build an ordered tree.
		m := l.replacements.goMap()
		entries := appendMapIndexEntries(make([]*indexedMapEntry, 0, m.count), m.index)
		for _, entry := range entries {
			elements[entry.key.Int()-1] = entry.val
		}
	}
	return elements
}

func (l *indexedList) contiguous() *sliceList {
	if ready := l.materialized.Load(); ready != nil {
		return ready
	}
	ready := newSliceListSized(l.copyElements(), l.byteSizeOf())
	ready.finalizableInitial = finalizableNone
	if l.materialized.CompareAndSwap(nil, ready) {
		return ready
	}
	return l.materialized.Load()
}

func (l *indexedList) byteSizeOf() int {
	if l.slot != 0 {
		return l.size
	}
	return l.base.byteSizeOf()
}

func (v Value) setListSlot(index int, value Value) Value {
	var base *sliceList
	if v.n != 0 {
		old := v.indexedList()
		base = old.base
		if old.slot != index {
			// Move the hole in the same copy that applies the previous edits.
			elements := old.copyElements()
			size := old.byteSizeOf() - cachedValueBytes(elements[index-1]) + valueVarSize
			elements[index-1] = NewInt(0)
			base = newSliceListSized(elements, size)
			base.finalizableInitial = finalizableNone
		}
	} else {
		base = v.denseList()
		if base.get(index).Type() != TYPE_INT {
			base = base.set(index, NewInt(0))
		}
	}
	size := base.byteSizeOf() - valueVarSize + cachedValueBytes(value)
	list := &indexedList{base: base, slot: index, size: size, replacements: value}
	return Value{tag: int32(TYPE_LIST), n: uint64(base.Len()), ref: unsafe.Pointer(list)}
}

// setListInteger is called only on a list without finalizable values and for
// an integer replacing another integer, so shape and byte size are unchanged.
func (v Value) setListInteger(index int, value Value) Value {
	var base *sliceList
	replacements := NewEmptyMap()
	if v.n == 0 || v.indexedList().slot != 0 {
		base = v.sliceList()
	} else {
		list := v.indexedList()
		base, replacements = list.base, list.replacements
	}
	key := NewInt(int64(index))
	if base.get(index) == value {
		replacements = replacements.MapDelete(key)
		if replacements.Len() == 0 {
			return listValue(base)
		}
	} else {
		replacements = replacements.MapSet(key, value)
	}
	list := &indexedList{base: base, replacements: replacements, edited: index}
	return Value{tag: int32(TYPE_LIST), n: uint64(base.Len()), ref: unsafe.Pointer(list)}
}
