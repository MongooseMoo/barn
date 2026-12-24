package types

import (
	"slices"
	"sync/atomic"
	"unsafe"
)

const indexedListMinLength = 256

// indexedList keeps sparse integer replacements in the existing persistent
// map. The original slice and all published versions stay immutable. Only
// integers can be hidden by replacements, so an old slot cannot retain a
// boxed value after it leaves the logical list.
type indexedList struct {
	base         *sliceList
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
	if patched, ok := l.replacements.MapGet(NewInt(int64(index))); ok {
		return patched
	}
	return l.base.get(index)
}

func (l *indexedList) contiguous() *sliceList {
	if ready := l.materialized.Load(); ready != nil {
		return ready
	}
	elements := slices.Clone(l.base.elements)
	if l.replacements.isFlatMap() {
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
	ready := newSliceListSized(elements, int(l.base.byteSize.Load()))
	ready.finalizableInitial = finalizableNone
	if l.materialized.CompareAndSwap(nil, ready) {
		return ready
	}
	return l.materialized.Load()
}

// setListInteger is called only on a list without finalizable values and for
// an integer replacing another integer, so shape and byte size are unchanged.
func (v Value) setListInteger(index int, value Value) Value {
	var base *sliceList
	replacements := NewEmptyMap()
	if v.n == 0 {
		base = v.denseList()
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
