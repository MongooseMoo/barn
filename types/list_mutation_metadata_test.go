package types

import (
	"slices"
	"strconv"
	"testing"
)

func TestListEditsRetainIndependentVersions(t *testing.T) {
	var edits ListEdits
	var versions []Value
	list := NewList2(NewInt(1), NewList2(NewInt(0), NewInt(3)))
	size := ValueBytes(list)
	for i := range 100 {
		versions = append(versions, list)
		child, ok := edits.Set(list.Get(2), 1, NewInt(int64(i+1)), size)
		if !ok {
			t.Fatal("child")
		}
		next, ok := edits.Set(list, 2, child, size)
		if !ok || ValueBytes(next) != size {
			t.Fatal("parent")
		}
		list = next
	}
	for i, old := range versions {
		if old.Get(2).Get(1) != NewInt(int64(i)) {
			t.Fatal("mutated version", i)
		}
	}
	if _, ok := edits.Set(list, 2, list.Get(2), size-1); ok {
		t.Fatal("quota")
	}
	for n := 1; n <= 10; n++ {
		base := NewList(make([]Value, n))
		for index := 0; index <= n+1; index++ {
			v := NewInt(17)
			got, ok := edits.Set(base, index, v, 0)
			if ok != (index > 0 && index <= n) || ok && !got.Identical(base.Set(index, v)) {
				t.Fatalf("length %d index %d", n, index)
			}
		}
	}
}

func TestInlineListsKeepFinalizableMetadata(t *testing.T) {
	integer := NewInt(1)
	anonymous := NewAnon(9)
	four := NewList4(integer, integer, integer, anonymous)
	nine := NewList9([9]Value{integer, integer, integer, integer, integer, integer, integer, integer, four})
	for _, list := range []Value{four, nine} {
		if !list.CouldHoldFinalizable() || !list.MayHoldFinalizable() {
			t.Fatalf("list lost its finalizable element: %v", list)
		}
		if got, want := ValueBytes(list), uncachedListBytes(list); got != want {
			t.Fatalf("list size = %d, want %d", got, want)
		}
	}
}

func TestListMutationByteSize(t *testing.T) {
	first, last := NewInt(1), NewStr("last")
	removed := NewList2(NewStr("nested"), NewAnon(9))
	for _, warm := range []bool{false, true} {
		t.Run(map[bool]string{false: "cold", true: "cached"}[warm], func(t *testing.T) {
			sourceElements := []Value{first, removed, last}
			source := NewList(slices.Clone(sourceElements))
			alias := NewList(source.Elements()[:2])
			added := NewSingletonList(NewFloat(1.5))
			var sourceCache int64
			if warm {
				sourceCache = int64(ValueBytes(source))
			}

			inserted := source.InsertAt(2, added)
			deleted := source.DeleteAt(2)
			for _, tc := range []struct {
				name string
				got  Value
				want []Value
			}{
				{"insert", inserted, []Value{first, added, removed, last}},
				{"delete", deleted, []Value{first, last}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if !slices.Equal(tc.got.Elements(), tc.want) {
						t.Fatalf("elements = %v, want %v", tc.got.Elements(), tc.want)
					}
					wantSize := uncachedListBytes(NewList(tc.want))
					var wantCache int64
					if warm {
						wantCache = int64(wantSize)
					}
					if got := tc.got.sliceList().byteSize.Load(); got != wantCache {
						t.Errorf("cached size before ValueBytes = %d, want %d", got, wantCache)
					}
					if got := ValueBytes(tc.got); got != wantSize {
						t.Errorf("ValueBytes = %d, want %d", got, wantSize)
					}
				})
			}
			if got := source.sliceList().byteSize.Load(); got != sourceCache {
				t.Errorf("source cached size = %d, want %d", got, sourceCache)
			}
			if !slices.Equal(source.Elements(), sourceElements) || !slices.Equal(alias.Elements(), sourceElements[:2]) {
				t.Fatal("list mutation changed the source or its alias")
			}
			if !inserted.MayHoldFinalizable() || deleted.MayHoldFinalizable() {
				t.Fatal("mutation result has incorrect finalization metadata")
			}
		})
	}
}

func TestListMutationEmptySingleton(t *testing.T) {
	empty := NewEmptyList()
	withCapacity := []Value{NewInt(7)}[:0]
	singleton := NewSingletonList(NewAnon(9))
	two := NewList2(NewInt(1), NewInt(2))
	for _, tc := range []struct {
		name string
		run  func() Value
	}{
		{"nil constructor", func() Value { return NewList(nil) }},
		{"empty constructor with capacity", func() Value { return NewList(withCapacity) }},
		{"reversed slice", func() Value { return two.Slice(2, 1) }},
		{"slice past end", func() Value { return two.Slice(3, 5) }},
		{"slice before start", func() Value { return two.Slice(-2, 0) }},
		{"slice of empty", func() Value { return empty.Slice(1, 1) }},
		{"delete singleton", func() Value { return singleton.DeleteAt(1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.run(); got != empty {
				t.Error("result did not reuse the empty singleton")
			}
			if allocs := testing.AllocsPerRun(100, func() { listMetadataValueSink = tc.run() }); allocs != 0 {
				t.Errorf("allocations = %g, want 0", allocs)
			}
		})
	}
	if singleton.DeleteAt(0) != singleton || singleton.DeleteAt(2) != singleton || empty.DeleteAt(1) != empty {
		t.Fatal("out-of-range deletion changed the source")
	}
	inserted := empty.InsertAt(1, NewInt(1))
	if got, want := inserted.sliceList().byteSize.Load(), int64(listVarOverhead+valueVarSize); got != want {
		t.Errorf("cached size after insertion into empty list = %d, want %d", got, want)
	}
}

func BenchmarkListMutationByteSize(b *testing.B) {
	for _, length := range []int{32, 1024} {
		elements := make([]Value, length)
		for i := range elements {
			elements[i] = NewInt(int64(i))
		}
		source := NewList(elements)
		size := ValueBytes(source)
		source.MayHoldFinalizable()
		index := length / 2
		value := NewInt(42)
		b.Run("Insert/"+strconv.Itoa(length), func(b *testing.B) {
			b.ReportAllocs()
			var got int
			for b.Loop() {
				got = ValueBytes(source.InsertAt(index, value))
			}
			if got != size+valueVarSize {
				b.Fatalf("size = %d, want %d", got, size+valueVarSize)
			}
		})
		b.Run("Delete/"+strconv.Itoa(length), func(b *testing.B) {
			b.ReportAllocs()
			var got int
			for b.Loop() {
				got = ValueBytes(source.DeleteAt(index))
			}
			if got != size-valueVarSize {
				b.Fatalf("size = %d, want %d", got, size-valueVarSize)
			}
		})
	}
}
