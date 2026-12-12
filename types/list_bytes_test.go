package types

import "testing"

// ListBytes reads cached sizes in place; it must equal ValueBytes of the list.
func TestListBytesMatchesValueBytes(t *testing.T) {
	m := NewMap([][2]Value{{NewInt(1), NewStr("abc")}})
	args := []Value{m, NewInt(5), NewInt(-5), NewStr("hello"), NewFloat(1.5), NewList([]Value{NewInt(1), m}), NewErr(E_QUOTA), NewObj(3), NewBool(true), NewStr(""), NewEmptyList(), NewEmptyMap()}
	if got, want := ListBytes(args), ValueBytes(NewList(args)); got != want {
		t.Fatalf("ListBytes = %d, ValueBytes = %d", got, want)
	}
}

func TestMapValueBytesCountsEveryStoredEntry(t *testing.T) {
	m := NewEmptyMap()
	check := func(want int) {
		t.Helper()
		if got := ValueBytes(m); got != want {
			t.Errorf("map of %d entries = %d bytes, want %d", m.Len(), got, want)
		}
		if got := ListBytes([]Value{m}); got != want+32 {
			t.Errorf("argument list with map of %d entries = %d bytes, want %d", m.Len(), got, want+32)
		}
	}
	check(32)
	for i := range mapFlatLimit + 2 {
		m = m.MapSet(NewInt(int64(i)), NewInt(2))
		check(32 + (i+1)*56)
	}
	m = m.MapSet(NewInt(0), NewStr("abc"))
	check(36 + (mapFlatLimit+2)*56)
	m = m.MapDelete(NewInt(0))
	check(32 + (mapFlatLimit+1)*56)
}
