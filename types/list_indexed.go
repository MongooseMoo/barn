package types

import (
	"slices"
	"sync/atomic"
	"unsafe"
)

// This cutoff applies only when a second integer position changes.
// Keep the single-slot path independent of the cost of a map.
const indexedListMinLength = 256

// indexedList holds either a persistent map of integer edits (slot == 0)
// or one replacement at a 1-based slot. The latter uses a base with an
// integer placeholder so that removed rows cannot be retained by later edits.
type indexedList struct {
	base         *sliceList
	slot         int
	sizeDelta    int // relative to the base, zero for integer edits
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

// CopyElements returns a private, writable copy without first materializing
// a shared slice. A batch can start on a value produced by an ordinary edit.
func (v Value) CopyElements() []Value {
	if v.n == 0 {
		return slices.Clone(v.denseList().elements)
	}
	return v.indexedList().copyElements()
}

func (l *indexedList) copyElements() []Value {
	if ready := l.materialized.Load(); ready != nil {
		return slices.Clone(ready.elements)
	}
	elements := slices.Clone(l.base.elements)
	if l.slot != 0 {
		elements[l.slot-1] = l.replacements
	} else {
		l.replacements.visitStoredMapPairs(func(entry *mapEntry) bool {
			elements[entry.key.Int()-1] = entry.val
			return true
		})
	}
	return elements
}

func (l *indexedList) contiguous() *sliceList {
	if ready := l.materialized.Load(); ready != nil {
		return ready
	}
	var ready *sliceList
	if l.slot != 0 {
		ready = l.base.set(l.slot, l.replacements)
	} else {
		ready = newSliceListSized(l.copyElements(), l.byteSizeOf())
		ready.finalizableInitial = finalizableNone
	}
	if l.materialized.CompareAndSwap(nil, ready) {
		return ready
	}
	return l.materialized.Load()
}

func (l *indexedList) byteSizeOf() int {
	return l.base.byteSizeOf() + l.sizeDelta
}

// Every covered base position holds an integer. A single replacement may
// have any clean type. Several replacements must all be integers.
func indexedListValue(base *sliceList, slot int, replacements Value, edited int) Value {
	l := &indexedList{base: base, slot: slot, replacements: replacements, edited: edited}
	if slot != 0 && !replacements.IsInt() {
		l.sizeDelta = cachedValueBytes(replacements) - valueVarSize
	}
	return Value{tag: int32(TYPE_LIST), n: uint64(base.Len()), ref: unsafe.Pointer(l)}
}

// The base already holds an integer here, possibly a cleared reference.
func (base *sliceList) setListSlot(index int, value Value) Value {
	if value.IsInt() && base.get(index) == value {
		return listValue(base)
	}
	return indexedListValue(base, index, value, index)
}

// replace folds all previous edits and the new value into one private copy.
// The input was proven clean, so only the new element can add a finalizer.
func (l *indexedList) replace(index int, value Value) *sliceList {
	items := l.copyElements()
	out := newSliceList(items)
	if size := l.base.byteSize.Load(); size > 0 {
		delta := l.sizeDelta - cachedValueBytes(items[index-1]) + cachedValueBytes(value)
		out.byteSize.Store(size + int64(delta))
	}
	items[index-1] = value
	out.finalizableInitial = finalizableAfterAdd(finalizableNone, value)
	return out
}

func (v Value) setIndexedList(index int, value Value) Value {
	l := v.indexedList()
	if value.MayHoldFinalizable() {
		return listValue(l.replace(index, value))
	}
	if l.slot == index {
		if l.replacements == value {
			return v
		}
		return l.base.setListSlot(index, value)
	}
	previous := l.get(index)
	if previous == value {
		return v
	}
	if !previous.IsInt() || !value.IsInt() || (l.slot != 0 && !l.replacements.IsInt()) {
		// Fold boxed edits into a new base, clearing the target in the
		// same copy so that subsequent writes can share it.
		return l.replace(index, NewInt(0)).setListSlot(index, value)
	}
	if l.slot == 0 {
		return l.setInteger(index, value)
	}
	if l.base.Len() < indexedListMinLength {
		return listValue(l.replace(index, value))
	}
	edits := NewMap([][2]Value{
		{NewInt(int64(l.slot)), l.replacements},
		{NewInt(int64(index)), value},
	})
	return indexedListValue(l.base, 0, edits, index)
}

func (l *indexedList) setInteger(index int, value Value) Value {
	key := NewInt(int64(index))
	if l.base.get(index) != value {
		return indexedListValue(l.base, 0, l.replacements.MapSet(key, value), index)
	}
	edits := l.replacements.MapDelete(key)
	if edits.Len() == 1 {
		// The surviving position is different from the write that a
		// property comparison should check. A shrunken map may be indexed.
		var remaining mapEntry
		edits.visitStoredMapPairs(func(entry *mapEntry) bool {
			remaining = *entry
			return false
		})
		return indexedListValue(l.base, int(remaining.key.Int()), remaining.val, index)
	}
	return indexedListValue(l.base, 0, edits, index)
}
