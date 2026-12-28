package types

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestMapDiffGivesTheOtherMap(t *testing.T) {
	random := rand.New(rand.NewPCG(rand.Uint64(), 0))
	key := func(n int) Value {
		switch random.IntN(3) {
		case 0:
			return NewInt(int64(random.IntN(n)))
		case 1:
			return NewStr(string(rune('a'+random.IntN(26))) + "k")
		}
		return NewStr(string(rune('A'+random.IntN(26))) + "K") // equal to one above but for its case
	}
	change := func(m Value, n, times int) Value {
		for range times {
			if k := key(n); random.IntN(3) == 0 {
				if _, ok := m.MapGet(k); ok {
					m = m.MapDelete(k)
				}
			} else {
				m = m.MapSet(k, NewInt(int64(random.IntN(4))))
			}
		}
		return m
	}
	for range 400 {
		n := []int{4, 60, 2000}[random.IntN(3)]
		prev := change(NewEmptyMap(), n, random.IntN(2*n))
		next := change(prev, n, random.IntN(8))
		if random.IntN(10) == 0 {
			next = change(NewEmptyMap(), n, random.IntN(2*n))
		}
		got, sets := prev, 0
		var pairs [][3]Value
		MapDiff(prev, next, func(k, old, value Value) { pairs = append(pairs, [3]Value{k, old, value}) }, func(k Value) { got = got.MapDelete(k) })
		for _, p := range pairs {
			if old, ok := prev.MapGet(p[0]); ok && !p[1].IsNone() && !old.Identical(p[1]) {
				t.Fatalf("key %v: old value %v, want %v", p[0], p[1], old)
			}
			got = got.MapSet(p[0], p[2])
			sets++
		}
		// Nothing shows the order in which keys were added.
		same := func(a, b [2]Value) bool { return a[0].Identical(b[0]) && a[1].Identical(b[1]) }
		if !slices.EqualFunc(got.Pairs(), next.Pairs(), same) {
			t.Fatalf("after %d sets\ngot  %v\nwant %v", sets, got, next)
		}
	}
}
