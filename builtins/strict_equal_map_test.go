package builtins

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func strictEqualBenchPairs(n int, diff bool) [][2]types.Value {
	out := make([][2]types.Value, n)
	for i := range out {
		out[i] = [2]types.Value{types.NewStr(fmt.Sprintf("k%d", i)), types.NewInt(int64(i))}
	}
	if diff {
		out[1][1] = types.NewInt(-1)
	}
	return out
}

func strictEqualBenchGrown(n int, diff bool) types.Value {
	m := types.NewEmptyMap()
	for _, p := range strictEqualBenchPairs(n, diff) {
		m = m.MapSet(p[0], p[1])
	}
	return m
}

func BenchmarkStrictEqualMap(b *testing.B) {
	cases := []struct {
		name        string
		left, right types.Value
	}{
		{"Flat4/Same", types.NewMap(strictEqualBenchPairs(4, false)), types.NewMap(strictEqualBenchPairs(4, false))},
		{"Flat4/Diff1", types.NewMap(strictEqualBenchPairs(4, false)), types.NewMap(strictEqualBenchPairs(4, true))},
		{"Bulk200/Same", types.NewMap(strictEqualBenchPairs(200, false)), types.NewMap(strictEqualBenchPairs(200, false))},
		{"Bulk200/Diff1", types.NewMap(strictEqualBenchPairs(200, false)), types.NewMap(strictEqualBenchPairs(200, true))},
		{"Indexed200/Same", strictEqualBenchGrown(200, false), strictEqualBenchGrown(200, false)},
		{"Indexed200/Diff1", strictEqualBenchGrown(200, false), strictEqualBenchGrown(200, true)},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				strictEqual(c.left, c.right)
			}
		})
	}
	b.Run("Bulk200/SamePtr", func(b *testing.B) {
		m := types.NewMap(strictEqualBenchPairs(200, false))
		b.ReportAllocs()
		for b.Loop() {
			strictEqual(m, m)
		}
	})
}

// TestStrictEqualMapMatchesOrderedComparison checks the direct key pairing
// fast path against walking both maps in lookup-tree order.
func TestStrictEqualMapMatchesOrderedComparison(t *testing.T) {
	keys := []types.Value{
		types.NewInt(-1), types.NewInt(0), types.NewInt(1), types.NewInt(2),
		types.NewBool(false), types.NewBool(true),
		types.NewStr("a"), types.NewStr("A"), types.NewStr("ab"), types.NewStr("aB"), types.NewStr(""),
		types.NewFloat(0), types.NewFloat(math.Copysign(0, -1)), types.NewFloat(1.5),
		types.NewObj(1), types.NewObj(2), types.NewErr(types.E_TYPE), types.NewErr(types.E_PERM),
	}
	for i := 0; i < 40; i++ {
		keys = append(keys, types.NewStr(fmt.Sprintf("key%d", i)))
	}
	vals := []types.Value{
		types.NewInt(0), types.NewInt(1), types.NewBool(false), types.NewBool(true),
		types.NewStr("x"), types.NewStr("X"), types.NewFloat(1),
	}
	// Swapping a bool key for its int twin (or back) is a case the ordered
	// comparison can still call equal.
	twin := func(k types.Value) types.Value {
		switch {
		case k.Type() == types.TYPE_BOOL && k.Bool():
			return types.NewInt(1)
		case k.Type() == types.TYPE_BOOL:
			return types.NewInt(0)
		case k.Type() == types.TYPE_INT && k.Int() == 1:
			return types.NewBool(true)
		case k.Type() == types.TYPE_INT && k.Int() == 0:
			return types.NewBool(false)
		}
		return k
	}
	build := func(pairs [][2]types.Value, grown bool) types.Value {
		if !grown {
			return types.NewMap(pairs)
		}
		m := types.NewEmptyMap()
		for _, p := range pairs {
			m = m.MapSet(p[0], p[1])
		}
		return m
	}
	rng := rand.New(rand.NewPCG(1294, 2))
	var outcomes [2]int
	for iter := 0; iter < 6000; iter++ {
		n := rng.IntN(30)
		perm := rng.Perm(len(keys))
		pairs := make([][2]types.Value, 0, n)
		for _, k := range perm[:n] {
			pairs = append(pairs, [2]types.Value{keys[k], vals[rng.IntN(len(vals))]})
		}
		other := slices.Clone(pairs)
		for range rng.IntN(3) {
			if n == 0 {
				break
			}
			at := rng.IntN(n)
			switch rng.IntN(4) {
			case 0:
				other[at][1] = vals[rng.IntN(len(vals))]
			case 1:
				other[at][0] = keys[rng.IntN(len(keys))]
			case 2:
				if other[at][0].Type() == types.TYPE_STR {
					other[at][0] = types.NewStr(strings.ToUpper(other[at][0].Str()))
				}
			case 3:
				other[at][0] = twin(other[at][0])
			}
		}
		if rng.IntN(2) == 0 {
			rng.Shuffle(len(other), func(i, j int) { other[i], other[j] = other[j], other[i] })
		}
		a, b := build(pairs, rng.IntN(2) == 0), build(other, rng.IntN(2) == 0)
		if a.Len() != b.Len() {
			continue
		}
		want := orderedPairsStrictEqual(a.Pairs(), b.Pairs())
		if want {
			outcomes[1]++
		} else {
			outcomes[0]++
		}
		if got := strictEqual(a, b); got != want {
			t.Fatalf("equal(%s, %s) = %v, ordered comparison %v", a, b, got, want)
		}
		if got, want := strictEqual(b, a), orderedPairsStrictEqual(b.Pairs(), a.Pairs()); got != want {
			t.Fatalf("equal(%s, %s) = %v, ordered comparison %v", b, a, got, want)
		}
	}
	if outcomes[0] < 1000 || outcomes[1] < 1000 {
		t.Fatalf("unequal/equal cases = %v, want at least 1000 of each", outcomes)
	}
}

func TestStrictEqualMapCases(t *testing.T) {
	m := func(pairs ...types.Value) types.Value {
		var out [][2]types.Value
		for i := 0; i < len(pairs); i += 2 {
			out = append(out, [2]types.Value{pairs[i], pairs[i+1]})
		}
		return types.NewMap(out)
	}
	one, tru, a, upperA := types.NewInt(1), types.NewBool(true), types.NewStr("a"), types.NewStr("A")
	for _, c := range []struct {
		left, right types.Value
		want        bool
	}{
		{m(), m(), true},
		{m(one, one), m(tru, one), true},
		{m(a, one), m(upperA, one), false},
		{m(a, a), m(a, upperA), false},
		{m(a, one), m(a, one), true},
		{m(one, one), m(one, tru), true},
		{m(one, a, a, one), m(one, a, a, types.NewInt(2)), false},
	} {
		if got := strictEqual(c.left, c.right); got != c.want {
			t.Errorf("equal(%s, %s) = %v, want %v", c.left, c.right, got, c.want)
		}
	}
}

func TestStrictEqualMapNaNKeyDuringOrderedComparison(t *testing.T) {
	one, floatKey, nan := types.NewInt(1), types.NewFloat(2), types.NewFloat(math.NaN())
	boolMap := types.NewMap([][2]types.Value{{floatKey, one}, {types.NewBool(true), one}})
	nanMap := types.NewMap([][2]types.Value{{floatKey, one}, {nan, one}})
	unicodeMap := types.NewMap([][2]types.Value{{types.NewStr("À"), one}, {floatKey, one}, {nan, one}})
	for _, maps := range [][2]types.Value{{boolMap, nanMap}, {nanMap, boolMap}, {nanMap, nanMap}, {unicodeMap, unicodeMap}} {
		if strictEqual(maps[0], maps[1]) {
			t.Fatal("strict equality accepted a map with a NaN key")
		}
	}
}

func TestStrictEqualMapSamePointerWithNestedNaN(t *testing.T) {
	for _, original := range []types.Value{types.NewMap(strictEqualBenchPairs(50, false)), strictEqualBenchGrown(50, false)} {
		for attempt := 1; attempt <= 2; attempt++ {
			if !strictEqual(original, original) {
				t.Fatalf("ordinary map does not compare equal to itself on comparison %d", attempt)
			}
		}
		key := types.NewStr("nested")
		withNaN := original.MapSet(key, types.NewList([]types.Value{types.NewFloat(math.NaN())}))
		for attempt := 1; attempt <= 2; attempt++ {
			if strictEqual(withNaN, withNaN) {
				t.Fatalf("map containing a nested NaN compared equal to itself on comparison %d", attempt)
			}
		}
		restored := withNaN.MapDelete(key)
		if !strictEqual(restored, original) || !strictEqual(restored, restored) {
			t.Fatal("removing the NaN did not restore equality")
		}
	}
}

func TestMapEqualityWarmProofPreservesStringCase(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		leftPairs := strictEqualBenchPairs(50, false)
		rightPairs := slices.Clone(leftPairs)
		rightPairs[0][0] = types.NewStr("K0")
		build := func(pairs [][2]types.Value) types.Value {
			if !indexed {
				return types.NewMap(pairs)
			}
			m := types.NewEmptyMap()
			for _, pair := range pairs {
				m = m.MapSet(pair[0], pair[1])
			}
			return m
		}
		left, right := build(leftPairs), build(rightPairs)
		if !strictEqual(left, left) || !strictEqual(right, right) {
			t.Fatal("ordinary maps do not compare equal to themselves")
		}
		if !left.Equal(right) || strictEqual(left, right) {
			t.Fatal("warm equality did not preserve case rules for keys")
		}
	}
}

func TestStrictEqualMapFoldedKeyRepresentatives(t *testing.T) {
	unicodeKey, asciiKey := types.NewStr("K"), types.NewStr("K")
	one, two, three := types.NewInt(1), types.NewInt(2), types.NewInt(3)
	left := types.NewMap([][2]types.Value{{unicodeKey, one}, {asciiKey, two}})
	sameOrder := types.NewMap([][2]types.Value{{unicodeKey, one}, {asciiKey, three}})
	reversed := types.NewMap([][2]types.Value{{asciiKey, two}, {unicodeKey, one}})
	if !strictEqual(left, sameOrder) || !strictEqual(sameOrder, left) || strictEqual(left, reversed) || strictEqual(reversed, left) {
		t.Fatal("strict map equality did not preserve the ordered representative of folded keys")
	}
}

func TestStrictEqualMapDoesNotAllocate(t *testing.T) {
	left := types.NewMap(strictEqualBenchPairs(200, false))
	for _, right := range []types.Value{types.NewMap(strictEqualBenchPairs(200, false)), types.NewMap(strictEqualBenchPairs(200, true)), strictEqualBenchGrown(200, false)} {
		if allocs := testing.AllocsPerRun(10, func() { strictEqual(left, right) }); allocs != 0 {
			t.Fatalf("equal() on maps allocates %v times", allocs)
		}
	}
}
