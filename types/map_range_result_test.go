package types

import (
	"fmt"
	"testing"
)

func TestMapRangeByPositionPreservesOrderAndVersions(t *testing.T) {
	pairs := [][2]Value{
		{NewStr("~01"), NewInt(1)},
		{NewStr("\x01"), NewInt(2)},
		{NewStr("K"), NewInt(3)},
		{NewStr("k"), NewInt(4)},
		{NewObj(2), NewInt(5)},
		{NewInt(2), NewInt(6)},
	}
	for i := 90; i > 0; i-- {
		pairs = append(pairs, [2]Value{NewStr(fmt.Sprintf("r%04d", i)), NewInt(int64(i))})
	}
	base := NewMap(pairs)
	changed := base.MapSet(NewInt(2), NewInt(7)).MapDelete(NewStr("r0004"))
	for _, source := range []Value{NewEmptyMap(), NewMap(pairs[:6]), base, changed} {
		for _, bounds := range [][2]int{{1, 1}, {2, 4}, {1, 6}, {1, 56}, {1, 72}, {4, 2}} {
			first, last := bounds[0], bounds[1]
			want := NewMap(source.AppendMapPairs(nil, first, last))
			got := source.MapRangeByPosition(first, last)
			checkMapRangePairs(t, got, want)
			_ = got.MapSet(NewStr("range-only"), NewInt(10))
			checkMapRangePairs(t, source.MapRangeByPosition(first, last), want)
		}
	}
}

func checkMapRangePairs(t *testing.T, got, want Value) {
	t.Helper()
	left, right := got.PairsInInsertionOrder(), want.PairsInInsertionOrder()
	if len(left) != len(right) || got.mapBytes() != want.mapBytes() {
		t.Fatalf("range length/bytes = %d/%d, want %d/%d", len(left), got.mapBytes(), len(right), want.mapBytes())
	}
	for i, pair := range left {
		if !pair[0].Identical(right[i][0]) || !pair[1].Identical(right[i][1]) {
			t.Fatalf("entry %d = %v, want %v", i, pair, right[i])
		}
	}
}

func BenchmarkMapRangeResult(b *testing.B) {
	pairs := make([][2]Value, 2_000)
	for i := range pairs {
		pairs[i] = [2]Value{NewStr(fmt.Sprintf("k%04d", i)), NewInt(int64(i))}
	}
	m := NewMap(pairs)
	m.MapBoundaryKey(false)
	for _, count := range []int{6, 56, 200} {
		b.Run(fmt.Sprintf("%d_pairs/allocated_pairs", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if got := NewMap(m.AppendMapPairs(nil, 101, 100+count)); got.Len() != count {
					b.Fatalf("range has %d entries, want %d", got.Len(), count)
				}
			}
		})
		b.Run(fmt.Sprintf("%d_pairs/range_result", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if got := m.MapRangeByPosition(101, 100+count); got.Len() != count {
					b.Fatalf("range has %d entries, want %d", got.Len(), count)
				}
			}
		})
	}
}
