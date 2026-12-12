package types

import (
	"math"
	"math/rand"
	"runtime"
	"slices"
	"sync"
	"testing"
	"unsafe"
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
		if allocs := testing.AllocsPerRun(100, func() { mapBenchmarkResult = NewMap(pairs) }); allocs != 1 {
			t.Errorf("NewMap of %d pairs allocated %v times, want 1", size, allocs)
		}
		built := NewMap(pairs)
		wantDel := 1.0
		if size == 1 {
			wantDel = 0
		}
		if allocs := testing.AllocsPerRun(100, func() { mapBenchmarkResult = built.MapDelete(NewInt(0)) }); allocs != wantDel {
			t.Errorf("MapDelete on %d-pair flat map allocated %v times, want %v", size, allocs, wantDel)
		}
	}
}

var (
	flatLayoutSink *flatMapHeader
	mapLayoutSink  *goMap
)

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

// TestNewMapLayoutIsTheSmaller checks the compact flatMapHeader size, inline
// entry alignment across all sizes 1..16 (plus captureMapStorage), and that
// fused compact flat maps never allocate more bytes than split goMap storage.
func TestNewMapLayoutIsTheSmaller(t *testing.T) {
	wantHeader := uintptr(24)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		wantHeader = 16
	}
	if got := unsafe.Sizeof(flatMapHeader{}); got != wantHeader {
		t.Fatalf("unsafe.Sizeof(flatMapHeader{}) = %d, want %d", got, wantHeader)
	}
	offsets := []uintptr{
		unsafe.Offsetof(flatMapStorage[[1]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[2]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[3]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[4]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[5]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[6]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[7]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[8]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[9]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[10]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[11]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[12]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[13]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[14]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[15]flatEntry]{}.entries),
		unsafe.Offsetof(flatMapStorage[[16]flatEntry]{}.entries),
		unsafe.Offsetof(captureMapStorage{}.entries),
	}
	for i, off := range offsets {
		if off != flatMapEntriesOffset || off != unsafe.Sizeof(flatMapHeader{}) {
			t.Fatalf("layout %d entries offset = %d, flatMapEntriesOffset = %d, header size = %d",
				i+1, off, flatMapEntriesOffset, unsafe.Sizeof(flatMapHeader{}))
		}
	}
	for size := 1; size <= mapFlatLimit; size++ {
		fused := bytesPerCall(func() { flatLayoutSink = newFlatMap(size) })
		split := bytesPerCall(func() { mapLayoutSink = &goMap{flat: make([]flatEntry, size), count: size} })
		if fused > split {
			t.Errorf("size %d: compact fused %d bytes > split goMap %d bytes", size, fused, split)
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
		if !built.isFlatMap() || !want.isFlatMap() {
			t.Fatalf("pairs %v: small map not built as compact flat map", pairs)
		}
		entries := built.flatMap().entries()
		if len(entries) != cap(entries) || len(entries) != built.Len() {
			t.Fatalf("pairs %v: flat len %d cap %d count %d, want exact size", pairs, len(entries), cap(entries), built.Len())
		}
		if !slices.Equal(built.mapInsertionEntries(), want.mapInsertionEntries()) {
			t.Fatalf("pairs %v: insertion order %v, want %v", pairs, built.mapInsertionEntries(), want.mapInsertionEntries())
		}
		if !built.Equal(want) || built.String() != want.String() || built.Len() != want.Len() {
			t.Fatalf("pairs %v: built %s, want %s", pairs, built, want)
		}
		uncached := mapValue(&goMap{flat: entries, count: len(entries)})
		recomputed := ValueBytes(uncached)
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

func TestCompactFlatMapConcurrentReaders(t *testing.T) {
	for _, size := range []int{1, 4, 8, 16} {
		pairs := make([][2]Value, size)
		for i := range pairs {
			pairs[i] = [2]Value{NewStr(string(rune('a' + i))), NewInt(int64(i))}
		}
		m := NewMap(pairs)
		const readers = 16
		roots := make([]*toastLookupNode, readers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for r := range readers {
			wg.Go(func() {
				<-start
				roots[r] = m.mapToastRoot()
				for i := range 100 {
					key := pairs[i%size][0]
					if got, ok := m.MapGet(key); !ok || got.Int() != int64(i%size) {
						t.Errorf("size %d: MapGet mismatch", size)
						return
					}
					if m.MayHoldFinalizable() {
						t.Errorf("size %d: unexpected finalizable", size)
						return
					}
					_ = m.Keys()
					_ = m.Pairs()
					_ = ValueBytes(m)
					_ = m.MapSet(NewStr("extra"), NewInt(int64(i)))
					_ = m.MapDelete(key)
				}
			})
		}
		close(start)
		wg.Wait()
		for i, root := range roots[1:] {
			if root == nil || root != roots[0] {
				t.Fatalf("size %d: reader %d observed different toastRoot", size, i+1)
			}
		}
	}
}

func TestNewList2AndNewCaptureMap(t *testing.T) {
	if allocs := testing.AllocsPerRun(100, func() {
		mapBenchmarkResult = NewList2(NewInt(1), NewInt(5))
	}); allocs != 1 {
		t.Fatalf("NewList2 allocated %v times, want 1", allocs)
	}
	pair := NewList2(NewInt(1), NewInt(5))
	wantList := NewList([]Value{NewInt(1), NewInt(5)})
	if !pair.Equal(wantList) || !pair.Identical(wantList) || ValueBytes(pair) != ValueBytes(wantList) || pair.MayHoldFinalizable() {
		t.Fatalf("NewList2 mismatch: got %v (bytes %d), want %v (bytes %d)", pair, ValueBytes(pair), wantList, ValueBytes(wantList))
	}
	if appended := pair.Append(NewInt(9)); appended.Len() != 3 || pair.Len() != 2 {
		t.Fatalf("NewList2.Append mutated or failed: pair=%v appended=%v", pair, appended)
	}

	matchKey, posKey := NewStr("match"), NewStr("position")
	for _, tc := range []struct {
		name       string
		match      string
		start, end int64
		matched    bool
	}{
		{"matched", "dog 12345", 41, 49, true},
		{"empty-match", "", 1, 0, true},
		{"unmatched", "", -1, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if allocs := testing.AllocsPerRun(100, func() {
				mapBenchmarkResult = NewCaptureMap(matchKey, tc.match, posKey, tc.start, tc.end, tc.matched)
			}); allocs != 1 {
				t.Fatalf("NewCaptureMap(%s) allocated %v times, want 1", tc.name, allocs)
			}
			got := NewCaptureMap(matchKey, tc.match, posKey, tc.start, tc.end, tc.matched)
			wantMatch := NewStr("")
			wantPos := NewEmptyList()
			if tc.matched {
				wantMatch = NewStr(tc.match)
				wantPos = NewList([]Value{NewInt(tc.start), NewInt(tc.end)})
			}
			want := NewMap([][2]Value{{matchKey, wantMatch}, {posKey, wantPos}})
			if !got.Equal(want) || !got.Identical(want) || ValueBytes(got) != ValueBytes(want) || got.MayHoldFinalizable() {
				t.Fatalf("NewCaptureMap mismatch: got %s (bytes %d) want %s (bytes %d)", got, ValueBytes(got), want, ValueBytes(want))
			}
			mv, ok := got.MapGet(matchKey)
			if !ok || mv.Str() != tc.match || mv.StrAppend(NewStr("!")).Str() != tc.match+"!" {
				t.Fatalf("capture match value invalid: %v ok=%v", mv, ok)
			}
			pv, ok := got.MapGet(posKey)
			if !ok || pv.Append(NewInt(99)).Len() != pv.Len()+1 {
				t.Fatalf("capture pos value invalid: %v ok=%v", pv, ok)
			}
		})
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
