package types

import (
	"slices"
	"testing"
)

func TestReverseListPreservesMetadata(t *testing.T) {
	first, last := NewInt(1), NewStr("last")
	for _, tc := range []struct {
		name   string
		middle Value
		warm   bool
		state  int8
	}{
		{"cold", NewInt(2), false, finalizableUnknown},
		{"clean", NewInt(2), true, finalizableNone},
		{"finalizable", NewSingletonList(NewAnon(123)), true, finalizableMaybe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := NewList([]Value{first, tc.middle, last})
			var size int64
			if tc.warm {
				size = int64(source.ByteSize())
				_ = source.MayHoldFinalizable()
			}
			got := source.Reverse()
			if !got.Equal(NewList([]Value{last, tc.middle, first})) || source.Get(1) != first || source.Get(3) != last {
				t.Fatal("reversal changed the source or returned the wrong order")
			}
			for _, list := range []Value{source, got} {
				if list.sliceList().byteSize.Load() != size || list.sliceList().cachedFinalizableState() != tc.state {
					t.Fatalf("list size cache or finalization cache changed: %v", list)
				}
			}
		})
	}
	for _, list := range []Value{NewEmptyList(), NewSingletonList(first)} {
		if list.Reverse() != list {
			t.Fatal("reversing a trivial list should reuse it")
		}
	}
}

func TestListSliceKeepsCleanProofWithoutResolvingColdSource(t *testing.T) {
	base := NewList([]Value{NewInt(1), NewInt(2), NewInt(3)})
	selected := base.Slice(1, 1)
	if base.sliceList().cachedFinalizableState() != finalizableUnknown || selected.sliceList().cachedFinalizableState() != finalizableNone {
		t.Fatal("slicing a cold list should resolve only the selected elements")
	}
	if base.MayHoldFinalizable() {
		t.Fatal("source unexpectedly holds a finalizable value")
	}
	selected = base.Slice(2, 2)
	if selected.sliceList().cachedFinalizableState() != finalizableNone || selected.Get(1).Int() != 2 {
		t.Fatal("slice failed to preserve the known clean proof or selected value")
	}
}

func TestReplaceListRangeMetadata(t *testing.T) {
	one := NewInt(1)
	two := NewInt(2)
	tainted := NewSingletonList(NewAnon(123))
	word := NewStr("three")
	for _, cached := range []bool{false, true} {
		for _, tc := range []struct {
			name            string
			prefix, suffix  int
			replacement     Value
			want            []Value
			wantFinalizable bool
		}{
			{"remove reference", 1, 2, NewSingletonList(two), []Value{one, two, word}, false},
			{"retain reference", 2, 3, NewSingletonList(two), []Value{one, tainted, two}, true},
			{"overlap", 2, 1, NewSingletonList(two), []Value{one, tainted, two, tainted, word}, true},
			{"replace all", 0, 3, NewSingletonList(tainted), []Value{tainted}, true},
			{"delete all", 0, 3, NewEmptyList(), nil, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				base := NewList([]Value{one, tainted, word})
				if cached {
					_ = base.ByteSize()
				}
				result := base.ReplaceListRange(tc.prefix, tc.suffix, tc.replacement)
				want := NewList(tc.want)
				if !result.Equal(want) || result.ByteSize() != want.ByteSize() || result.MayHoldFinalizable() != tc.wantFinalizable {
					t.Fatalf("result = %v, %d bytes, finalizable %v; want %v, %d bytes, finalizable %v",
						result, result.ByteSize(), result.MayHoldFinalizable(), want, want.ByteSize(), tc.wantFinalizable)
				}
			})
		}
	}
}

func TestReplaceSmallListRangeKeepsColdSourceAndAliases(t *testing.T) {
	one, two := NewInt(1), NewInt(2)
	ref := NewAnon(123)
	for _, tc := range []struct {
		name           string
		source         []Value
		prefix, suffix int
		replacement    Value
		want           []Value
	}{
		{"pair with insertion", []Value{one, ref, two}, 1, 3, NewSingletonList(two), []Value{one, two}},
		{"pair with suffix", []Value{one, ref, two}, 0, 1, NewEmptyList(), []Value{ref, two}},
		{"overlapping source", []Value{ref}, 1, 0, NewEmptyList(), []Value{ref, ref}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := NewList(slices.Clone(tc.source))
			got := base.ReplaceListRange(tc.prefix, tc.suffix, tc.replacement)
			want := NewList(tc.want)
			if base.sliceList().cachedFinalizableState() != finalizableUnknown || base.sliceList().byteSize.Load() != 0 {
				t.Fatal("replacement resolved cold source metadata")
			}
			if !got.Equal(want) || got.sliceList().byteSize.Load() != int64(want.ByteSize()) || got.sliceList().cachedFinalizableState() != want.sliceList().finalizableState() {
				t.Fatalf("small result and its metadata differ from %v: %v", want, got)
			}
			appended := got.Append(NewInt(3))
			if appended.Len() != 3 || appended.Get(3).Int() != 3 || !got.Equal(want) || !base.Equal(NewList(tc.source)) {
				t.Fatal("appending to result changed the result or base snapshot")
			}
			if allocs := testing.AllocsPerRun(100, func() { _ = base.ReplaceListRange(tc.prefix, tc.suffix, tc.replacement) }); allocs != 1 {
				t.Fatalf("small result allocations = %g, want 1", allocs)
			}
		})
	}
}
