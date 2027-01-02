package types

import (
	"math"
	"testing"
)

// A NaN key is stored and listed after every other float and displaces no
// entry, and no lookup finds it: Toast's compare() (utils.cc) never calls a
// NaN equal to anything.
func TestMapNaNKeyIsListedAndNeverFound(t *testing.T) {
	nan := NewFloat(math.NaN())
	pairs := [][2]Value{
		{nan, NewInt(1)}, {NewFloat(2), NewInt(2)}, {NewFloat(math.Inf(1)), NewInt(3)},
		{NewFloat(-1), NewInt(4)}, {NewStr("a"), NewInt(5)}, {NewInt(5), NewInt(6)},
	}
	want := []string{"5", "-1.0", "2.0", "inf.0", "nan.0", "\"a\""}
	bulk := NewMap(pairs)
	for i := range 40 {
		bulk = bulk.MapSet(NewStr("k"+string(rune('a'+i))), NewInt(0))
	}
	for _, m := range []Value{NewMap(pairs), bulk} {
		keys := m.Keys()
		for i, k := range want {
			if keys[i].String() != k {
				t.Fatalf("key %d = %s, want %s in %v", i, keys[i], k, keys)
			}
		}
		if len(keys) != m.Len() {
			t.Fatalf("%d keys listed of %d", len(keys), m.Len())
		}
		for _, p := range pairs[1:] {
			if v, ok := m.GetWithCase(p[0], false); !ok || !v.Equal(p[1]) {
				t.Fatalf("%s: got %s, %v", p[0], v, ok)
			}
		}
		if _, ok := m.GetWithCase(nan, false); ok {
			t.Fatal("GetWithCase found a NaN key")
		}
		if _, ok := m.MapDeleteIfPresent(nan); ok {
			t.Fatal("MapDeleteIfPresent found a NaN key")
		}
		if _, _, code := m.MapDeleteKeys([]Value{nan}); code != E_RANGE {
			t.Fatalf("MapDeleteKeys: %v, want E_RANGE", code)
		}
		if got := m.MapDelete(nan).Len(); got != m.Len()-1 {
			t.Fatalf("MapDelete left %d of %d entries; the log replay removes a stored NaN key with it", got, m.Len())
		}
	}
}
