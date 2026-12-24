package types

import "testing"

func TestMapIteratorSeeksAndAdvances(t *testing.T) {
	var it MapIterator
	m := NewMap(nil)
	for i := 0; i <= 64; i++ {
		pairs := m.Pairs()
		if m.IterationLen() != len(pairs) {
			t.Fatalf("iteration length = %d, want %d", m.IterationLen(), len(pairs))
		}
		for start := len(pairs); start >= 1; start-- {
			for pos := start; pos <= len(pairs); pos++ {
				k, v, ok := it.PairAt(m, pos)
				if !ok || !k.Equal(pairs[pos-1][0]) || !v.Equal(pairs[pos-1][1]) {
					t.Fatalf("size %d start %d position %d: got %v, %v, %v", i, start, pos, k, v, ok)
				}
			}
		}
		if _, _, ok := it.PairAt(m, len(pairs)+1); ok {
			t.Fatal("read beyond last pair")
		}
		m = m.MapSet(NewInt(int64((i*37)%67)), NewInt(int64(i)))
	}
}

func TestMapColumnsPreserveTraversalAndIsolation(t *testing.T) {
	waif := NewWaif(0, 0)
	for _, entries := range [][][2]Value{
		nil,
		{{NewStr("z"), NewInt(1)}, {NewStr("a"), NewList([]Value{NewInt(2)})}},
		{{NewInt(1), NewStr("int")}, {NewFloat(1), NewStr("float")}, {NewObj(1), NewStr("obj")}},
		{{waif, NewInt(1)}, {NewBool(true), NewInt(2)}, {NewBool(false), NewInt(3)}},
	} {
		m := NewMap(entries)
		pairs := m.Pairs()
		values, keys := m.MapColumns()
		standalone := m.MapValues()
		if len(values) != len(pairs) || len(keys) != len(pairs) || len(standalone) != len(pairs) {
			t.Fatal("column lengths differ")
		}
		for i, pair := range pairs {
			if !keys[i].Equal(pair[0]) || !values[i].Equal(pair[1]) || !standalone[i].Equal(pair[1]) {
				t.Fatalf("column %d differs from map traversal", i)
			}
			keys[i], values[i] = None, None
			standalone[i] = None
		}
		again := m.Pairs()
		for i, pair := range pairs {
			if !again[i][0].Equal(pair[0]) || !again[i][1].Equal(pair[1]) {
				t.Fatal("column mutation changed source map")
			}
		}
	}
}
