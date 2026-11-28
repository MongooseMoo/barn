package types

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// mapEqualCases builds the map pairs the equality benchmarks compare: a map
// and an equal or a one-entry-different copy, in each storage form.
func mapEqualCases() []struct {
	name        string
	left, right func() Value
} {
	pairs := func(n int, diff bool) [][2]Value {
		out := make([][2]Value, n)
		for i := range out {
			out[i] = [2]Value{NewStr(fmt.Sprintf("k%d", i)), NewInt(int64(i))}
		}
		if diff {
			out[1][1] = NewInt(-1)
		}
		return out
	}
	built := func(n int, diff bool) func() Value {
		return func() Value { return NewMap(pairs(n, diff)) }
	}
	grown := func(n int, diff bool) func() Value {
		return func() Value {
			m := NewEmptyMap()
			for _, p := range pairs(n, diff) {
				m = m.MapSet(p[0], p[1])
			}
			return m
		}
	}
	return []struct {
		name        string
		left, right func() Value
	}{
		{"Flat4/Same", built(4, false), built(4, false)},
		{"Flat4/Diff1", built(4, false), built(4, true)},
		{"Bulk200/Same", built(200, false), built(200, false)},
		{"Bulk200/Diff1", built(200, false), built(200, true)},
		{"Indexed200/Same", grown(200, false), grown(200, false)},
		{"Indexed200/Diff1", grown(200, false), grown(200, true)},
		{"Mixed200/Same", built(200, false), grown(200, false)},
	}
}

func BenchmarkMapEqual(b *testing.B) {
	for _, c := range mapEqualCases() {
		b.Run(c.name, func(b *testing.B) {
			left, right := c.left(), c.right()
			b.ReportAllocs()
			for b.Loop() {
				left.Equal(right)
			}
		})
	}
	b.Run("Bulk200/SamePtr", func(b *testing.B) {
		m := mapEqualCases()[2].left()
		b.ReportAllocs()
		for b.Loop() {
			m.Equal(m)
		}
	})
	// Fresh maps: neither side has been compared or listed before. Building
	// them is timed too; BuildOnly is that share.
	b.Run("FreshBulk200/Diff1", func(b *testing.B) {
		c := mapEqualCases()[3]
		b.ReportAllocs()
		for b.Loop() {
			c.left().Equal(c.right())
		}
	})
	b.Run("FreshBulk200/BuildOnly", func(b *testing.B) {
		c := mapEqualCases()[3]
		b.ReportAllocs()
		for b.Loop() {
			c.left()
			c.right()
		}
	})
}

// lockstepMapEqual is the comparison equal made before it paired entries by
// key: both maps' pairs in lookup-tree order, compared position by position.
func lockstepMapEqual(a, b Value) bool {
	if a.Len() != b.Len() {
		return false
	}
	left, right := a.Pairs(), b.Pairs()
	for i := range left {
		if !left[i][0].Equal(right[i][0]) || !left[i][1].Equal(right[i][1]) {
			return false
		}
	}
	return true
}

// randomEqualityMaps returns pairs of maps of one length that are equal,
// differ in a key's case, a value, a key, or a value's case, and are stored
// flat, bulk or indexed.
func randomEqualityMaps(t *testing.T, visit func(a, b Value)) {
	t.Helper()
	keys := []Value{
		NewInt(-1), NewInt(0), NewInt(1), NewInt(2), NewBool(false), NewBool(true),
		NewStr("a"), NewStr("A"), NewStr("ab"), NewStr("aB"), NewStr("b"), NewStr(""),
		NewFloat(0), NewFloat(math.Copysign(0, -1)), NewFloat(1.5),
		NewObj(1), NewObj(2), NewErr(E_TYPE), NewErr(E_PERM),
	}
	vals := []Value{NewInt(0), NewInt(1), NewBool(true), NewStr("x"), NewStr("X"), NewFloat(1)}
	for i := 0; i < 64; i++ {
		keys = append(keys, NewStr(fmt.Sprintf("key%d", i)))
	}
	rng := rand.New(rand.NewPCG(1294, 1))
	build := func(pairs [][2]Value, grown bool) Value {
		if !grown {
			return NewMap(pairs)
		}
		m := NewEmptyMap()
		for _, p := range pairs {
			m = m.MapSet(p[0], p[1])
		}
		return m
	}
	for iter := 0; iter < 4000; iter++ {
		n := rng.IntN(40)
		perm := rng.Perm(len(keys))
		pairs := make([][2]Value, 0, n)
		for _, k := range perm[:n] {
			pairs = append(pairs, [2]Value{keys[k], vals[rng.IntN(len(vals))]})
		}
		other := slices.Clone(pairs)
		if n > 0 && rng.IntN(4) != 0 {
			at := rng.IntN(n)
			switch rng.IntN(3) {
			case 0:
				other[at][1] = vals[rng.IntN(len(vals))]
			case 1:
				other[at][0] = keys[rng.IntN(len(keys))]
			case 2:
				if other[at][0].Type() == TYPE_STR {
					other[at][0] = NewStr(strings.ToUpper(other[at][0].Str()))
				}
			}
		}
		if rng.IntN(2) == 0 {
			rng.Shuffle(len(other), func(i, j int) { other[i], other[j] = other[j], other[i] })
		}
		visit(build(pairs, rng.IntN(2) == 0), build(other, rng.IntN(2) == 0))
	}
}

func TestMapEqualMatchesLockstep(t *testing.T) {
	var outcomes [2]int
	randomEqualityMaps(t, func(a, b Value) {
		want := lockstepMapEqual(a, b)
		if want {
			outcomes[1]++
		} else {
			outcomes[0]++
		}
		if got := a.Equal(b); got != want {
			t.Fatalf("%s == %s: got %v, lockstep %v", a, b, got, want)
		}
		if got := b.Equal(a); got != want {
			t.Fatalf("%s == %s: got %v, lockstep %v", b, a, got, want)
		}
	})
	if outcomes[0] < 1000 || outcomes[1] < 1000 {
		t.Fatalf("unequal/equal cases = %v, want at least 1000 of each", outcomes)
	}
}

func TestMapEqualNaNKey(t *testing.T) {
	nan := NewFloat(math.NaN())
	withNaN := NewMap([][2]Value{{NewFloat(2), NewInt(1)}, {nan, NewInt(1)}})
	withStr := NewMap([][2]Value{{NewFloat(2), NewInt(1)}, {NewStr("x"), NewInt(1)}})
	// The lookup tree drops a NaN key, so the old lockstep comparison read past
	// the shorter side or ignored the NaN entry.
	for _, c := range [][2]Value{{withNaN, withStr}, {withStr, withNaN}, {withNaN, withNaN}} {
		if c[0].Equal(c[1]) {
			t.Fatalf("%s == %s is true; a map holding a NaN key equals nothing", c[0], c[1])
		}
	}
}

func TestMapEqualDoesNotBuildLookupTree(t *testing.T) {
	for _, c := range mapEqualCases() {
		left, right := c.left(), c.right()
		left.Equal(right)
		if left.goMap().root != nil || right.goMap().root != nil {
			t.Fatalf("%s: == built a lookup tree", c.name)
		}
		if allocs := testing.AllocsPerRun(10, func() { left.Equal(right) }); allocs != 0 {
			t.Fatalf("%s: == allocates %v times", c.name, allocs)
		}
	}
}
