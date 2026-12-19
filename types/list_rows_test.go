package types

import "testing"

func TestAppendListRowsMatchesNewList(t *testing.T) {
	values := []Value{NewInt(1), NewStr("a"), NewInt(2), NewStr("b"), NewInt(3), NewStr("c")}
	want := []Value{
		NewList([]Value{NewInt(1), NewStr("a")}),
		NewList([]Value{NewInt(2), NewStr("b")}),
		NewList([]Value{NewInt(3), NewStr("c")}),
	}
	rows := AppendListRows([]Value{NewInt(0)}, values, 2)
	if len(rows) != 4 || !rows[0].Equal(NewInt(0)) {
		t.Fatalf("rows = %v, want the prefix kept and three lists appended", rows)
	}
	for i, row := range rows[1:] {
		if !row.Equal(want[i]) {
			t.Fatalf("row %d = %s, want %s", i, row, want[i])
		}
	}
	// Appending to one row must not write into its neighbour's elements.
	grown := rows[1].Append(NewInt(99))
	if !rows[2].Equal(want[1]) || grown.Len() != 3 {
		t.Fatalf("append to row 0 gave %s and changed row 1 to %s", grown, rows[2])
	}
}

func TestNewListOfRowsUsesSpareCapacity(t *testing.T) {
	values := make([]Value, 0, 4+2+1)
	values = append(values, NewInt(1), NewInt(2), NewInt(3), NewInt(4))
	tail := NewList([]Value{NewStr("t")})
	got := NewListOfRows(values, 2, tail)
	want := NewList([]Value{
		NewList([]Value{NewInt(1), NewInt(2)}),
		NewList([]Value{NewInt(3), NewInt(4)}),
		tail,
	})
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
	// Appending to a row or to the outer list must copy, not write into the
	// shared array.
	row := got.Get(1)
	_ = row.Append(NewInt(9))
	_ = got.Append(NewInt(9))
	if !got.Equal(want) {
		t.Fatalf("append changed the list to %s", got)
	}
	if empty := NewListOfRows(nil, 5); empty.Len() != 0 {
		t.Fatalf("no rows and no tail = %s, want {}", empty)
	}
}

func TestAppendBuiltinRowMatchesBuiltinActivation(t *testing.T) {
	frame := ActivationFrame{This: 7, Player: 3, Programmer: 2, VerbLoc: 7, Verb: "v",
		BuiltinCaller: "sort", BuiltinPC: 12, ThisValue: NewObj(7)}
	for _, lines := range []bool{false, true} {
		builtin := frame.BuiltinActivation()
		want := builtin.ToList(lines, false)
		if got := NewList(frame.AppendBuiltinRow(nil, lines)); !got.Equal(want) {
			t.Fatalf("lines=%v: got %s, want %s", lines, got, want)
		}
	}
}
