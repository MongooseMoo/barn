package types

import (
	"fmt"
	"math"
	"testing"
)

func BenchmarkMapGetWithCase(b *testing.B) {
	for _, size := range []int{100, 1_000, 5_000} {
		m := newBenchmarkMap(size)
		key := NewStr(fmt.Sprintf("key-%d", size/2))

		b.Run(fmt.Sprintf("size=%d/case-insensitive", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				m.GetWithCase(key, false)
			}
		})

		b.Run(fmt.Sprintf("size=%d/case-sensitive", size), func(b *testing.B) {
			m.GetWithCase(key, true) // Prime the lookup outside the timer.
			b.ResetTimer()
			b.ReportAllocs()
			for b.Loop() {
				m.GetWithCase(key, true)
			}
		})
	}
}

func BenchmarkMixedMapGetWithCase(b *testing.B) {
	keys := []Value{NewInt(3), NewObj(3), NewErr(E_RANGE), NewFloat(3), NewBool(true), NewAnon(3), NewStr("key")}
	pairs := make([][2]Value, 0, len(keys)+1000)
	for _, key := range keys {
		pairs = append(pairs, [2]Value{key, NewInt(1)})
	}
	for i := 0; i < 1000; i++ {
		pairs = append(pairs, [2]Value{NewInt(int64(i + 100)), NewInt(1)})
	}
	m := NewMap(pairs)
	for _, arm := range []struct {
		name string
		get  func(Value, bool) (Value, bool)
	}{
		{"ordered", m.getWithCaseFromTree},
		{"indexed", m.GetWithCase},
	} {
		b.Run(arm.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, key := range keys {
					if _, found := arm.get(key, true); !found {
						b.Fatalf("missing key %s", key)
					}
				}
			}
		})
	}
}

func TestMapGetWithCaseKeepsOrdinaryLookupsOutOfTheOrderedTree(t *testing.T) {
	for _, shape := range []string{"inline", "bulk", "indexed"} {
		t.Run(shape, func(t *testing.T) {
			pairs := [][2]Value{
				{NewInt(3), NewInt(1)}, {NewObj(3), NewInt(2)}, {NewErr(E_RANGE), NewInt(3)},
				{NewFloat(3), NewInt(4)}, {NewBool(true), NewInt(5)}, {NewAnon(3), NewInt(6)},
				{NewWaif(3, 3), NewInt(7)}, {NewStr("AlPhA"), NewInt(8)},
			}
			targets := len(pairs)
			if shape != "inline" {
				for i := int64(0); i < 25; i++ {
					pairs = append(pairs, [2]Value{NewInt(i + 100), NewInt(i)})
				}
			}
			m := NewMap(pairs)
			if shape == "indexed" {
				m = m.MapSet(NewStr("extra"), NewInt(0))
			}
			for _, pair := range pairs[:targets] {
				for _, exact := range []bool{false, true} {
					if got, ok := m.GetWithCase(pair[0], exact); !ok || !got.Identical(pair[1]) {
						t.Fatalf("key %s, exact %v: got %s, %v", pair[0], exact, got, ok)
					}
				}
			}
			if _, ok := m.GetWithCase(NewStr("alpha"), true); ok {
				t.Fatal("case-sensitive lookup accepted the folded spelling")
			}
			if m.mapHasToastRoot() {
				t.Fatal("ordinary hits or misses built the ordered tree")
			}
		})
	}
}

func TestMapGetWithCasePreservesExceptionalTreeSearch(t *testing.T) {
	for _, tc := range []struct{ key, query Value }{
		{NewFloat(math.NaN()), NewFloat(2)},
		{NewErr(ErrorCode(-1)), NewErr(E_RANGE)},
	} {
		pairs := [][2]Value{{tc.key, NewInt(42)}}
		for i := int64(0); i < 24; i++ {
			pairs = append(pairs, [2]Value{NewInt(i), NewInt(43)})
		}
		maps := []Value{NewMap(pairs[:1]), NewMap(pairs), NewMap(pairs[1:]).MapSet(tc.key, NewInt(42))}
		for _, m := range maps {
			got, ok := m.GetWithCase(tc.query, true)
			if !m.mapHasToastRoot() {
				t.Fatalf("ordered lookup was skipped with exceptional key %s", tc.key)
			}
			want, found := m.getWithCaseFromTree(tc.query, true)
			if ok != found || !got.Identical(want) {
				t.Fatalf("query %s with key %s: got %s, %v; tree returned %s, %v", tc.query, tc.key, got, ok, want, found)
			}
		}
	}
}
