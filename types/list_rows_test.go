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
