package types

import (
	"fmt"
	"slices"
	"testing"
)

func BenchmarkListRangeReplacementWidths(b *testing.B) {
	for _, length := range []int{64, 1000, 8192} {
		values := make([]Value, length)
		for i := range values {
			values[i] = NewInt(int64(i))
		}
		for _, width := range []int{2, length / 2, length - 8} {
			for _, warm := range []bool{false, true} {
				b.Run(fmt.Sprintf("%d/remove_%d/warm_%t", length, width, warm), func(b *testing.B) {
					b.ReportAllocs()
					base := NewList(values)
					if warm {
						base.ByteSize()
						base.MayHoldFinalizable()
					}
					replacement := NewList2(NewInt(91), NewInt(92))
					prefix := (length - width) / 2
					for b.Loop() {
						source := base
						if !warm {
							source = NewList(values)
						}
						result := source.ReplaceListRange(prefix, prefix+width, replacement)
						if result.Len() != length-width+2 || result.MayHoldFinalizable() {
							b.Fatal("invalid range result")
						}
					}
				})
			}
		}
	}
}

func BenchmarkListRangeTailGrowth(b *testing.B) {
	values := make([]Value, 1000)
	for i := range values {
		values[i] = NewInt(int64(i))
	}
	base := NewList(values)
	base.ByteSize()
	base.MayHoldFinalizable()
	for _, pair := range []bool{false, true} {
		b.Run(fmt.Sprintf("literal_pair_%t", pair), func(b *testing.B) {
			b.ReportAllocs()
			replacement := NewList2(NewInt(91), NewInt(92))
			for b.Loop() {
				result := base
				for range 100 {
					end := result.Len()
					if pair {
						result = result.ReplaceListRangeWithIntPair(end, end, 91, 92)
					} else {
						result = result.ReplaceListRange(end, end, replacement)
					}
				}
				if result.Len() != 1200 || result.Get(1200).Int() != 92 || base.Len() != 1000 {
					b.Fatal("invalid tail replacement")
				}
			}
		})
	}
}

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

func TestReplaceWideListRangeResolvesOnlyKeptFinalizers(t *testing.T) {
	for _, position := range []int{0, 32, 63} {
		values := make([]Value, 64)
		for i := range values {
			values[i] = NewInt(int64(i))
		}
		ref := NewSingletonList(NewWaif(0, 0))
		values[position] = ref
		base := NewList(values)
		insert := NewList2(NewInt(91), NewInt(92))
		result := base.ReplaceListRange(4, 60, insert)
		want := NewList(slices.Concat(values[:4], insert.Elements(), values[60:]))
		if !result.Equal(want) || result.ByteSize() != want.ByteSize() || result.MayHoldFinalizable() != (position != 32) {
			t.Fatalf("reference at %d: incorrect replacement %v", position, result)
		}
		if base.sliceList().cachedFinalizableState() != finalizableUnknown || base.Get(position+1) != ref {
			t.Fatalf("reference at %d: replacement inspected or modified the source", position)
		}
	}
}

func TestReplaceListRangeTailGrowthPreservesAliases(t *testing.T) {
	base := NewList([]Value{NewInt(1), NewInt(2), NewInt(3), NewInt(4)})
	prefix := base.ReplaceListRange(4, 4, NewList2(NewInt(5), NewInt(6)))
	tainted := prefix.ReplaceListRange(6, 6, NewSingletonList(NewWaif(0, 0)))
	first := prefix.ReplaceListRangeWithIntPair(6, 6, 21, 22)
	second := prefix.ReplaceListRangeWithIntPair(6, 6, 31, 32)
	if tainted.Get(7).Type() != TYPE_WAIF || !tainted.MayHoldFinalizable() ||
		first.Get(7).Int() != 21 || second.Get(7).Int() != 31 || first.MayHoldFinalizable() || second.MayHoldFinalizable() ||
		base.Len() != 4 || prefix.String() != "{1, 2, 3, 4, 5, 6}" ||
		first.ByteSize() != ListBytes(first.Elements()) || second.ByteSize() != ListBytes(second.Elements()) {
		t.Fatal("tail replacements changed aliases, values, byte size, or finalization")
	}
}
