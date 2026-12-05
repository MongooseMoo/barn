package types

import "weak"

// ListSliceMemo reuses a copy for repeated reads of one range over an
// immutable list. Neither the source nor the copy is kept alive by the memo.
type ListSliceMemo struct {
	// The address is an admission hint. A hit still requires weak source
	// identity, so address reuse cannot return another list's slice.
	sourceHint     uintptr
	start, end     int
	source, result weak.Pointer[sliceList]
}

// SliceWithMemo is Slice with a reuse slot owned by the caller.
func (v Value) SliceWithMemo(start, end int, memo *ListSliceMemo) Value {
	// Short copies cost less than setting up and resolving weak handles.
	const minMemoizedLength = 32
	if end-start < minMemoizedLength-1 {
		return v.Slice(start, end)
	}
	source := v.sliceList()
	hint := uintptr(v.ref)
	if memo.sourceHint != hint || memo.start != start || memo.end != end {
		*memo = ListSliceMemo{sourceHint: hint, start: start, end: end}
		return listValue(source.slice(start, end))
	}
	if memo.source.Value() == source {
		if result := memo.result.Value(); result != nil {
			return listValue(result)
		}
	}

	result := source.slice(start, end)
	// Keep language finalization on its usual path for slices with WAIF
	// or anonymous references, including slices without a clean proof.
	if result.cachedFinalizableState() == finalizableNone {
		memo.source = weak.Make(source)
		memo.result = weak.Make(result)
	}
	return listValue(result)
}
