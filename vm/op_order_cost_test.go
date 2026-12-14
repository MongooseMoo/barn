package vm

import (
	"cmp"
	"math"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestMapInOrderedValues(t *testing.T) {
	m := types.NewMap([][2]types.Value{
		{types.NewInt(7), types.NewInt(2)},
		{types.NewStr("z"), types.NewStr("A")},
		{types.NewStr("b"), types.NewStr("a")},
		{types.NewFloat(4), types.NewInt(1)},
		{types.NewFloat(math.NaN()), types.NewInt(15)},
	})
	for _, tc := range []struct {
		needle types.Value
		want   int64
	}{
		{types.NewStr("a"), 3}, {types.NewStr("b"), 0},
		{types.NewBool(true), 2}, {types.NewInt(15), 0},
	} {
		machine := &VM{}
		machine.Push(tc.needle)
		machine.Push(m)
		err := machine.executeIn()
		if got := machine.Pop().Int(); err != nil || got != tc.want {
			t.Fatalf("%v in map = %d, %v; want %d", tc.needle, got, err, tc.want)
		}
	}
	machine := &VM{Context: promoteCtx()}
	machine.Push(types.NewFloat(2))
	machine.Push(m)
	err := machine.executeIn()
	if got := machine.Pop().Int(); err != nil || got != 1 {
		t.Fatalf("promoted membership = %d, %v; want 1", got, err)
	}
}

func TestStringOrderPreservesLowercaseComparison(t *testing.T) {
	for _, a := range []string{"", "Alpha", "alPH", "alpHa", "a~00", "a~Ff", "É", "é", "K", "k", "\xff", "\xfeA", "a\x00Z", "a\x00b", "\xc3", "ê", "ß"} {
		for _, b := range []string{"", "alpha", "ALPH", "alPha", "A~00", "A~ff", "É", "é", "K", "k", "\xff", "\xfea", "a\x00z", "A\x00B", "\xc3", "ê", "ẞ"} {
			got, err := compareValues(types.NewStr(a), types.NewStr(b), false)
			if want := cmp.Compare(strings.ToLower(a), strings.ToLower(b)); err != nil || got != want {
				t.Fatalf("compare %q with %q = %d, %v; want %d", a, b, got, err, want)
			}
		}
	}
}

func TestOrderedOpcodeAllocations(t *testing.T) {
	machine := &VM{Stack: make([]types.Value, 2)}
	left, right := types.NewStr("Name"), types.NewStr("NAME")
	m := types.NewMap([][2]types.Value{
		{types.NewInt(7), types.NewStr("later")},
		{types.NewInt(2), right},
	})
	// Warm the ordered index once. Membership must not materialize pairs
	// on subsequent searches, including a hit at the first sorted key.
	n := testing.AllocsPerRun(50, func() {
		if order, err := compareValues(left, right, false); order != 0 || err != nil {
			t.Fatal("ASCII comparison changed")
		}
		machine.Push(left)
		machine.Push(m)
		if err := machine.executeIn(); err != nil || machine.Pop().Int() != 1 {
			t.Fatal("wrong map position")
		}
	})
	if n != 0 {
		t.Fatalf("ASCII comparison and warm map membership allocated %.0f times", n)
	}
}

func BenchmarkStringOrderCosts(b *testing.B) {
	for _, tc := range []struct{ name, a, b string }{
		{"uppercase", "Alpha_String_Value_123456", "Alpha_String_Value_123457"},
		{"lowercase", "alpha_string_value_123456", "alpha_string_value_123457"},
		{"unicode", "Éléphant", "éléphant"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			a, z := types.NewStr(tc.a), types.NewStr(tc.b)
			b.ReportAllocs()
			for b.Loop() {
				compareValues(a, z, false)
			}
		})
	}
}

func BenchmarkMapInOrderedPositions(b *testing.B) {
	m := types.NewEmptyMap()
	for i := int64(1); i <= 500; i++ {
		m = m.MapSet(types.NewInt(i), types.NewInt(i))
	}
	m.VisitMapPairs(func(_, _ types.Value) bool { return false })
	for _, tc := range []struct {
		name         string
		needle, want int64
	}{{"first", 1, 1}, {"last", 500, 500}, {"missing", 501, 0}} {
		b.Run(tc.name, func(b *testing.B) {
			machine := &VM{Stack: make([]types.Value, 2)}
			key := types.NewInt(tc.needle)
			b.ReportAllocs()
			for b.Loop() {
				machine.Push(key)
				machine.Push(m)
				err := machine.executeIn()
				if got := machine.Pop().Int(); err != nil || got != tc.want {
					b.Fatalf("position = %d, %v; want %d", got, err, tc.want)
				}
			}
		})
	}
}
