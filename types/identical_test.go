package types

import (
	"math"
	"testing"
)

func TestIdentical(t *testing.T) {
	l := func(vs ...Value) Value { return NewList(vs) }
	m := func(pairs ...[2]Value) Value {
		v := NewMap(nil)
		for _, p := range pairs {
			v = v.MapSet(p[0], p[1])
		}
		return v
	}
	cases := []struct {
		name string
		a, b Value
		want bool
	}{
		{"int", NewInt(1), NewInt(1), true},
		{"int differs", NewInt(1), NewInt(2), false},
		{"int vs float", NewInt(1), NewFloat(1), false},
		{"float bits", NewFloat(1.5), NewFloat(1.5), true},
		{"neg zero", NewFloat(0), NewFloat(math.Copysign(0, -1)), false},
		{"str", NewStr("abc"), NewStr("abc"), true},
		{"str case", NewStr("abc"), NewStr("ABC"), false},
		{"obj", NewObj(5), NewObj(5), true},
		{"list", l(NewStr("a"), NewInt(1)), l(NewStr("a"), NewInt(1)), true},
		{"list case", l(NewStr("a")), l(NewStr("A")), false},
		{"list len", l(NewStr("a")), l(NewStr("a"), NewStr("a")), false},
		{"map", m([2]Value{NewStr("k"), NewInt(1)}), m([2]Value{NewStr("k"), NewInt(1)}), true},
		{"map val", m([2]Value{NewStr("k"), NewInt(1)}), m([2]Value{NewStr("k"), NewInt(2)}), false},
		{"map order", m([2]Value{NewStr("a"), NewInt(1)}, [2]Value{NewStr("b"), NewInt(2)}), m([2]Value{NewStr("b"), NewInt(2)}, [2]Value{NewStr("a"), NewInt(1)}), false},
	}
	for _, c := range cases {
		if got := c.a.Identical(c.b); got != c.want {
			t.Errorf("%s: Identical(%v, %v) = %v, want %v", c.name, c.a, c.b, got, c.want)
		}
		if c.want && !c.a.Equal(c.b) {
			t.Errorf("%s: Identical but not Equal", c.name)
		}
	}
}

func TestIdenticalSkipsSharedList(t *testing.T) {
	shared := NewList(make([]Value, indexedListMinLength)).Set(1, NewInt(1))
	if shared.n == 0 || shared.indexedList().materialized.Load() != nil {
		t.Fatal("expected an unmaterialized indexed list")
	}
	if !shared.Identical(shared) {
		t.Fatal("list differs from itself")
	}
	left := NewList2(shared, NewStr("a"))
	right := NewList2(shared, NewStr("A"))
	if left.Identical(right) {
		t.Fatal("missed a case difference after a shared list")
	}
	if shared.indexedList().materialized.Load() != nil {
		t.Fatal("comparing shared list storage materialized its elements")
	}
}

func TestIdenticalAfterPropertyEdit(t *testing.T) {
	list := NewList(make([]Value, 4000))
	first := list.Set(4000, NewInt(1))
	second := first.Set(1, NewInt(2))
	restored := second.Set(4000, NewInt(0))
	if restored.indexedList().slot != 1 || restored.indexedList().edited != 4000 ||
		restored.Identical(second) || second.Identical(restored) || !restored.Identical(list.Set(1, NewInt(2))) {
		t.Fatal("restoring the last position lost the surviving edit or mismatch witness")
	}
	other := list.Set(2, NewInt(3)).Set(1, NewInt(2))
	if second.Identical(other) || other.Identical(second) || restored.indexedList().materialized.Load() != nil {
		t.Fatal("matching last writes hid an earlier difference or materialized the list")
	}
	if list.Identical(first) || first.Identical(second) || second.Identical(first) {
		t.Fatal("missed a changed element")
	}
	if first.indexedList().materialized.Load() != nil || second.indexedList().materialized.Load() != nil {
		t.Fatal("property comparison materialized the list")
	}
	m := NewEmptyMap()
	for i := range int64(100) {
		m = m.MapSet(NewInt(i), NewInt(i))
	}
	last := NewInt(99)
	if m.Identical(m.MapSet(last, NewInt(-1))) || !m.Identical(m.MapSet(last, last)) {
		t.Fatal("missed an indexed map edit or rejected an unchanged entry")
	}
	if !m.Identical(m.MapDelete(last).MapSet(last, last)) ||
		m.Identical(m.MapDelete(NewInt(0)).MapSet(NewInt(0), NewInt(0))) {
		t.Fatal("insertion order must ignore sequence gaps but preserve relative order")
	}
}

func BenchmarkIdenticalSharedList(b *testing.B) {
	pairs := make([]Value, 3000)
	for i := range pairs {
		pairs[i] = NewList2(NewInt(int64(i+1)), NewInt(0))
	}
	list := NewList(pairs)
	for b.Loop() {
		if !list.Identical(list) {
			b.Fatal("list differs from itself")
		}
	}
}
