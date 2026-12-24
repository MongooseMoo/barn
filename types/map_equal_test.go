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
	for _, shape := range []struct {
		name string
		size int
	}{{"Flat1", 1}, {"Flat16", 16}, {"Bulk200", 200}} {
		b.Run(shape.name+"/SamePtr", func(b *testing.B) {
			pairs := make([][2]Value, shape.size)
			for i := range pairs {
				pairs[i] = [2]Value{NewStr(fmt.Sprintf("k%d", i)), NewInt(int64(i))}
			}
			m := NewMap(pairs)
			b.ReportAllocs()
			for b.Loop() {
				if !m.Equal(m) {
					b.Fatal("ordinary map is not equal to itself")
				}
			}
		})
	}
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

func TestMapEqualEquivalentStringKeyRepresentations(t *testing.T) {
	for _, c := range []struct{ left, right string }{{"À", "à"}, {"K", "K"}, {"a~09b", "a\tb"}} {
		makeMap := func(key string, size int) Value {
			pairs := [][2]Value{{NewStr(key), NewInt(1)}}
			for i := 1; i < size; i++ {
				pairs = append(pairs, [2]Value{NewInt(int64(i)), NewInt(int64(i))})
			}
			return NewMap(pairs)
		}
		for _, size := range []int{1, 20} {
			a, b := makeMap(c.left, size), makeMap(c.right, size)
			for _, left := range []Value{a, forcedIndexed(a)} {
				for _, right := range []Value{b, forcedIndexed(b)} {
					if !left.Equal(right) || !right.Equal(left) {
						t.Errorf("maps with %q and %q keys (size %d) must compare equal in both directions", c.left, c.right, size)
					}
				}
			}
		}
	}

	// Equality retains the first key when two raw keys fold alike.
	unicodeKey, asciiKey := NewStr("K"), NewStr("K")
	one, two, three := NewInt(1), NewInt(2), NewInt(3)
	left := NewMap([][2]Value{{unicodeKey, one}, {asciiKey, two}})
	sameOrder := NewMap([][2]Value{{unicodeKey, one}, {asciiKey, three}})
	reversed := NewMap([][2]Value{{asciiKey, two}, {unicodeKey, one}})
	if !left.Equal(sameOrder) || !sameOrder.Equal(left) || left.Equal(reversed) || reversed.Equal(left) {
		t.Fatal("map equality did not preserve the ordered representative of folded keys")
	}
	if pairs := left.AppendPairs(nil); len(pairs) != 2 || pairs[0][0].Str() != "K" || pairs[1][0].Str() != "K" {
		t.Fatalf("equality's folded representative affected serialization: %v", pairs)
	}
}

func TestSharedEquality(t *testing.T) {
	row := NewList2(NewInt(1), NewStr("abc"))
	if !row.Equal(row) || row.StrictSelfEqualProven() {
		t.Fatal("ordinary equality changed the strict proof")
	}
	nan := NewList2(row, NewFloat(math.NaN()))
	base := NewEmptyMap()
	for i := range int64(2000) {
		base = base.MapSet(NewInt(i), NewInt(i))
	}
	changed := base.MapSet(NewInt(1), NewInt(-1))
	if base.Equal(changed) || base.mapHasToastRoot() || changed.mapHasToastRoot() {
		t.Fatal("a value difference at integer key 1 should not require ordered maps")
	}
	for range 3 {
		if !base.Equal(changed.MapSet(NewInt(1), NewInt(1))) {
			t.Fatal("restoring a changed value did not restore equality")
		}
		withNaN := base.MapSet(NewInt(44), nan)
		alias := withNaN.MapSet(NewInt(1), NewInt(1))
		if nan.Equal(nan) || withNaN.Equal(alias) {
			t.Fatal("shared storage masked a nested NaN")
		}
	}
}

func BenchmarkSharedEquality(b *testing.B) {
	rows := make([]Value, 300)
	for i := range rows {
		n := NewInt(int64(i))
		rows[i] = NewList3(n, NewList3(n, n, n), NewStr("abc"))
	}
	l := NewList(rows)
	m := l.Set(300, NewList(slices.Clone(rows[299].Elements())))
	b.Run("rows", func(b *testing.B) {
		for b.Loop() {
			if !l.Equal(m) {
				b.Fatal("unequal lists")
			}
		}
	})
	base := NewEmptyMap()
	for i := range int64(2000) {
		base = base.MapSet(NewInt(i), NewInt(i))
	}
	for _, key := range []int64{1, 2} {
		other := base.MapSet(NewInt(key), NewInt(-1))
		b.Run(fmt.Sprint(key), func(b *testing.B) {
			for b.Loop() {
				if base.Equal(other) {
					b.Fatal("equal maps")
				}
			}
		})
	}
}

func TestMapEqualNaNKey(t *testing.T) {
	nan := NewFloat(math.NaN())
	withNaN := NewMap([][2]Value{{NewFloat(2), NewInt(1)}, {nan, NewInt(1)}})
	withStr := NewMap([][2]Value{{NewFloat(2), NewInt(1)}, {NewStr("x"), NewInt(1)}})
	withUnicode := NewMap([][2]Value{{NewStr("À"), NewInt(1)}, {NewFloat(2), NewInt(1)}, {nan, NewInt(1)}})
	// The lookup tree drops a NaN key, so the old lockstep comparison read past
	// the shorter side or ignored the NaN entry.
	for _, c := range [][2]Value{{withNaN, withStr}, {withStr, withNaN}, {withNaN, withNaN}, {withUnicode, withUnicode}} {
		if c[0].Equal(c[1]) {
			t.Fatalf("%s == %s is true; a map holding a NaN key equals nothing", c[0], c[1])
		}
	}
}

func TestFlatMapSelfComparisonPreservesEqualityAndFinalization(t *testing.T) {
	key := NewStr("nested")
	ordinary := NewMap([][2]Value{{key, NewList2(NewFloat(1.5), NewWaif(1, 2))}})
	withNaN := ordinary.MapSet(key, NewList2(NewFloat(math.NaN()), NewWaif(1, 2)))
	for range 2 {
		if !ordinary.Equal(ordinary) || !ordinary.MayHoldFinalizable() {
			t.Fatal("a self-comparison lost equality or WAIF metadata")
		}
		if !withNaN.MayHoldFinalizable() || withNaN.Equal(withNaN) || ordinary.Equal(withNaN) {
			t.Fatal("a derived map inherited an equality proof despite the nested NaN")
		}
	}
	if ordinary.flatMap().metadata.Load()&mapEqualitySelf == 0 || withNaN.flatMap().metadata.Load()&mapEqualitySelf != 0 {
		t.Fatal("flat maps did not cache successful self-comparisons independently")
	}
	if clean := ordinary.MapSet(key, NewFloat(1.5)); clean.MayHoldFinalizable() || !clean.Equal(clean) {
		t.Fatal("replacing the nested WAIF did not produce a clean, self-equal map")
	}
}

func TestMapEqualDoesNotBuildLookupTree(t *testing.T) {
	for _, c := range mapEqualCases() {
		left, right := c.left(), c.right()
		left.Equal(right)
		if left.mapHasToastRoot() || right.mapHasToastRoot() {
			t.Fatalf("%s: == built a lookup tree", c.name)
		}
		if allocs := testing.AllocsPerRun(10, func() { left.Equal(right) }); allocs != 0 {
			t.Fatalf("%s: == allocates %v times", c.name, allocs)
		}
	}
}

func TestMapEqualityFingerprintRejectsOnlyDifferentContents(t *testing.T) {
	a, reordered := NewEmptyMap(), NewEmptyMap()
	for i := 1; i <= 200; i++ {
		a = a.MapSet(NewStr(fmt.Sprintf("k%d", i)), NewInt(int64(i)))
		j := 201 - i
		reordered = reordered.MapSet(NewStr(fmt.Sprintf("K%d", j)), NewInt(int64(j)))
	}
	different := reordered.MapSet(NewStr("K1"), NewInt(999))
	for _, original := range []Value{a, reordered} {
		if original.Equal(different) || different.Equal(original) {
			t.Fatal("a changed value compares equal")
		}
		if original.goMap().equalityProof.Load() < firstMapFingerprint {
			t.Fatal("the indexed string-to-integer map did not retain a fingerprint")
		}
	}
	if a.goMap().equalityProof.Load() != reordered.goMap().equalityProof.Load() || !a.Equal(reordered) || !reordered.Equal(a) {
		t.Fatal("insertion order or ASCII key case changed map equality")
	}
	if !different.MapSet(NewStr("K1"), NewInt(1)).Equal(a) {
		t.Fatal("a derived map reused its parent's fingerprint")
	}
	if allocs := testing.AllocsPerRun(10, func() {
		a.goMap().equalityProof.Store(mapEqualityUnchecked)
		different.goMap().equalityProof.Store(mapEqualityUnchecked)
		if a.Equal(different) {
			t.Fatal("cold comparison reported equality")
		}
	}); allocs != 0 {
		t.Fatalf("cold fingerprint comparison allocates %v times", allocs)
	}
}

func TestMapEqualityProofsSurviveFingerprintAndUpdates(t *testing.T) {
	base := mapEqualCases()[2].left()
	for _, original := range []Value{base, forcedIndexed(base)} {
		if !original.Equal(original) {
			t.Fatal("ordinary map is not equal to itself")
		}
		m := original.goMap()
		const want = mapEqualitySelf | mapEqualityPlain
		if got := m.equalityProof.Load() & mapEqualityFlags; got != want {
			t.Fatalf("self comparison proofs = %#x, want %#x", got, want)
		}
		if m.index != nil {
			if got := m.stringMismatchProof(); got < firstMapFingerprint || got&mapEqualityFlags != 0 {
				t.Fatalf("indexed fingerprint = %#x", got)
			}
			if got := m.equalityProof.Load() & mapEqualityFlags; got != want {
				t.Fatalf("fingerprint replaced equality proofs: %#x", got)
			}
		}
		key := NewStr("nested")
		withNaN := original.MapSet(key, NewList([]Value{NewFloat(math.NaN())}))
		for i := 0; i < 2; i++ {
			if withNaN.Equal(withNaN) {
				t.Fatal("map containing a nested NaN compared equal to itself")
			}
		}
		if got := withNaN.goMap().equalityProof.Load() & mapEqualitySelf; got != 0 {
			t.Fatalf("NaN map cached a successful self comparison: %#x", got)
		}
		restored := withNaN.MapDelete(key)
		if !restored.Equal(restored) || !restored.Equal(original) {
			t.Fatal("removing the NaN did not restore equality")
		}
	}
}
