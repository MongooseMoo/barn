package types

import (
	"runtime"
	"strings"
	"testing"
	"unsafe"
	"weak"
)

func TestListSliceMemoCopiesAndKeepsOnlyWeakReferences(t *testing.T) {
	var memo ListSliceMemo
	makeSlice := func() (Value, weak.Pointer[sliceList], weak.Pointer[byte]) {
		elements := make([]Value, 1024)
		for i := range elements {
			elements[i] = NewInt(int64(i))
		}
		unselected := NewStr(strings.Repeat("a", 4096))
		elements[0] = unselected
		source := NewList(elements)
		first := source.SliceWithMemo(51, 150, &memo)
		cached := source.SliceWithMemo(51, 150, &memo)
		reused := source.SliceWithMemo(51, 150, &memo)
		if !first.Identical(cached) || cached.ref != reused.ref {
			t.Fatal("repeated read did not reuse its copied range")
		}
		changed := source.Set(51, NewInt(-1))
		check := memo
		check.sourceHint = uintptr(changed.ref) // Simulate reuse of the admission address.
		if got := changed.SliceWithMemo(51, 150, &check); got.Get(1).Int() != -1 || reused.Get(1).Int() != 50 {
			t.Fatal("derived source changed the previously returned range")
		}
		return reused, weak.Make(source.sliceList()), weak.Make(unsafe.StringData(unselected.Str()))
	}
	result, source, outside := makeSlice()
	runtime.GC()
	if source.Value() != nil || outside.Value() != nil {
		t.Fatal("retaining the slice also retained the source or an unselected value")
	}
	if result.Len() != 100 || result.Get(100).Int() != 149 {
		t.Fatal("retained slice lost its visible values")
	}
	runtime.KeepAlive(&memo)
}

func TestListSliceMemoRecomputesCollectedResult(t *testing.T) {
	elements := make([]Value, 64)
	for i := range elements {
		elements[i] = NewInt(int64(i))
	}
	source := NewList(elements)
	var memo ListSliceMemo
	source.SliceWithMemo(2, 50, &memo)
	source.SliceWithMemo(2, 50, &memo)
	runtime.GC()
	if memo.result.Value() != nil {
		t.Fatal("the memo kept the unused result alive")
	}
	result := source.SliceWithMemo(2, 50, &memo)
	if result.Get(1).Int() != 1 || result.Get(49).Int() != 49 {
		t.Fatalf("recomputed range = %v", result)
	}
}

func TestListSliceMemoBypassesFinalizableRanges(t *testing.T) {
	for _, value := range []Value{NewWaif(1, 0), NewAnon(2)} {
		elements := make([]Value, 64)
		elements[15] = value
		source := NewList(elements)
		var memo ListSliceMemo
		first := source.SliceWithMemo(1, 48, &memo)
		second := source.SliceWithMemo(1, 48, &memo)
		if first.ref == second.ref || memo.result.Value() != nil ||
			!second.MayHoldFinalizable() || !second.Get(16).Identical(value) {
			t.Fatalf("finalizable element lost its ordinary slice path: %s", value.Type())
		}
	}
}
