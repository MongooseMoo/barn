package types

import (
	"math"
	"math/rand"
	"runtime"
	"slices"
	"sync"
	"testing"
)

func TestNewMapAllocations(t *testing.T) {
	if allocs := testing.AllocsPerRun(100, func() { mapBenchmarkResult = NewEmptyMap() }); allocs != 0 {
		t.Errorf("NewEmptyMap allocated %v times, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { mapBenchmarkResult = NewMap(nil) }); allocs != 0 {
		t.Errorf("NewMap(nil) allocated %v times, want 0", allocs)
	}
	for size := 1; size <= mapFlatLimit; size++ {
		pairs := make([][2]Value, size)
		for i := range pairs {
			pairs[i] = [2]Value{NewInt(int64(i)), NewInt(int64(i))}
		}
		want := 2.0
		if newMapFusesSize[size] {
			want = 1
		}
		if allocs := testing.AllocsPerRun(100, func() { mapBenchmarkResult = NewMap(pairs) }); allocs != want {
			t.Errorf("NewMap of %d pairs allocated %v times, want %v", size, allocs, want)
		}
	}
}

var mapLayoutSink *goMap

// bytesPerCall returns the fewest bytes one call of f allocated over a few
// trials, so an allocation made elsewhere in the process does not count.
func bytesPerCall(f func()) uint64 {
	const calls = 10000
	best := uint64(math.MaxUint64)
	for trial := 0; trial < 5; trial++ {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := 0; i < calls; i++ {
			f()
		}
		runtime.ReadMemStats(&after)
		best = min(best, (after.TotalAlloc-before.TotalAlloc)/calls)
	}
	return best
}

// newMapFusesSize must pick the layout that allocates fewer bytes at every
// size; a Go release that changes the size classes fails here.
func TestNewMapLayoutIsTheSmaller(t *testing.T) {
	for size := 1; size <= mapFlatLimit; size++ {
		fused := bytesPerCall(func() { mapLayoutSink = newFlatMap(size) })
		split := bytesPerCall(func() { mapLayoutSink = &goMap{flat: make([]flatEntry, size), count: size} })
		if newMapFusesSize[size] != (fused <= split) {
			t.Errorf("size %d: fused %d bytes, header plus entries %d bytes, but newMapFusesSize is %v", size, fused, split, newMapFusesSize[size])
		}
	}
}

// NewMap must build the same map as setting its pairs one at a time into an
// empty map: later duplicates replace the value in the first key's position.
func TestNewMapMatchesSequentialSets(t *testing.T) {
	// NaN is left out: a map holding a NaN key never Equals another map.
	keys := slices.DeleteFunc(flatTestKeys(), func(k Value) bool {
		return k.Type() == TYPE_FLOAT && math.IsNaN(k.Float())
	})
	rng := rand.New(rand.NewSource(1261))
	for trial := 0; trial < 2000; trial++ {
		size := 1 + rng.Intn(mapFlatLimit)
		pairs := make([][2]Value, size)
		for i := range pairs {
			// Draw from a few keys so many pairs repeat a key.
			pairs[i] = [2]Value{keys[rng.Intn(1+rng.Intn(len(keys)))], NewStr(string(rune('a' + i)))}
		}
		built := NewMap(pairs)
		want := NewEmptyMap()
		for _, p := range pairs {
			want = want.MapSet(p[0], p[1])
		}
		m := built.goMap()
		if m.index != nil || m.bulk != nil {
			t.Fatalf("pairs %v: small map not built flat", pairs)
		}
		if len(m.flat) != cap(m.flat) || len(m.flat) != m.count {
			t.Fatalf("pairs %v: flat len %d cap %d count %d, want exact size", pairs, len(m.flat), cap(m.flat), m.count)
		}
		if !slices.Equal(m.insertionEntries(), want.goMap().insertionEntries()) {
			t.Fatalf("pairs %v: insertion order %v, want %v", pairs, m.insertionEntries(), want.goMap().insertionEntries())
		}
		if !built.Equal(want) || built.String() != want.String() || built.Len() != want.Len() {
			t.Fatalf("pairs %v: built %s, want %s", pairs, built, want)
		}
		recomputed := (&goMap{flat: m.flat}).mapBytes()
		if ValueBytes(built) != recomputed || ValueBytes(built) != ValueBytes(want) {
			t.Fatalf("pairs %v: bytes %d, recomputed %d, sequential %d", pairs, ValueBytes(built), recomputed, ValueBytes(want))
		}
		for _, k := range keys {
			got, gotOK := built.MapGet(k)
			exp, expOK := want.MapGet(k)
			if gotOK != expOK || (gotOK && !got.Equal(exp)) {
				t.Fatalf("pairs %v: get %s = %s,%v want %s,%v", pairs, k, got, gotOK, exp, expOK)
			}
		}
	}
}

func TestEmptyMapIsSharedAndNeverChanged(t *testing.T) {
	empties := []Value{NewEmptyMap(), NewMap(nil), NewMap([][2]Value{})}
	for _, e := range empties {
		if !SameMapValue(e, empties[0]) {
			t.Fatal("empty maps do not share one payload")
		}
		if e.Len() != 0 || e.String() != "[]" || ValueBytes(e) != listVarOverhead || e.MayHoldFinalizable() {
			t.Fatalf("empty map: len %d literal %s bytes %d finalizable %v", e.Len(), e, ValueBytes(e), e.MayHoldFinalizable())
		}
		if _, ok := e.MapBoundaryKey(false); ok {
			t.Fatal("empty map has a boundary key")
		}
	}
	one := empties[0].MapSet(NewStr("k"), NewInt(1))
	if one.Len() != 1 || SameMapValue(one, empties[0]) {
		t.Fatal("set on the empty map did not derive a new map")
	}
	if !SameMapValue(empties[0].MapDelete(NewStr("k")), empties[0]) {
		t.Fatal("deleting a missing key from the empty map built a new map")
	}
	if got := NewEmptyMap(); got.Len() != 0 || len(got.Keys()) != 0 || len(got.Pairs()) != 0 {
		t.Fatal("deriving from the shared empty map changed it")
	}
}

// Run under -race: every reader of the shared empty payload must be free of
// writes to it.
func TestEmptyMapConcurrentReaders(t *testing.T) {
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				e := NewEmptyMap()
				_ = e.Keys()
				_ = e.Pairs()
				_, _ = e.MapGet(NewInt(int64(i)))
				_, _ = e.MapBoundaryKey(i%2 == 0)
				_ = e.MayHoldFinalizable()
				_ = ValueBytes(e)
				_ = e.String()
				_ = e.Equal(NewMap(nil))
				if e.MapSet(NewInt(int64(i)), NewInt(1)).Len() != 1 {
					t.Error("set on the empty map lost its pair")
					return
				}
				_ = e.MapDelete(NewInt(1))
			}
		}()
	}
	wg.Wait()
}
