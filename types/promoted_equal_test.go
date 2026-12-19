package types

import (
	"math"
	"testing"
)

func TestPromotedEqual(t *testing.T) {
	one, oneF := NewInt(1), NewFloat(1)
	pairs := func(kv ...Value) Value {
		var entries [][2]Value
		for i := 0; i < len(kv); i += 2 {
			entries = append(entries, [2]Value{kv[i], kv[i+1]})
		}
		return NewMap(entries)
	}
	tests := []struct {
		name string
		a, b Value
		want bool
	}{
		{"int float", one, oneF, true},
		{"float int", oneF, one, true},
		{"unequal", one, NewFloat(1.5), false},
		{"nan", one, NewFloat(math.NaN()), false},
		{"bool float", NewBool(true), oneF, false},
		{"nested list", NewList([]Value{NewList([]Value{one})}), NewList([]Value{NewList([]Value{oneF})}), true},
		{"length", NewList([]Value{one}), NewList([]Value{oneF, one}), false},
		{"map value", pairs(NewStr("a"), one), pairs(NewStr("a"), oneF), true},
		{"map key", pairs(one, NewStr("x")), pairs(oneF, NewStr("x")), true},
		// Integer keys sort before float keys, so entries pair by position.
		{"map key order", pairs(one, NewStr("a"), oneF, NewStr("b")), pairs(one, NewStr("b"), oneF, NewStr("a")), false},
		{"string case", NewList([]Value{NewStr("A")}), NewList([]Value{NewStr("a")}), true},
	}
	for _, test := range tests {
		if got := PromotedEqual(test.a, test.b, Value.Equal); got != test.want {
			t.Errorf("%s: PromotedEqual(%v, %v) = %v, want %v", test.name, test.a, test.b, got, test.want)
		}
	}
}
