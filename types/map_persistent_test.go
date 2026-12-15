package types

import (
	"fmt"
	"math/rand"
	"sync"
	"testing"

	"pgregory.net/rapid"
)

func TestMapUpdatesPreserveSnapshotsAndInsertionOrder(t *testing.T) {
	rapid.Check(t, mapUpdatesPreserveSnapshotsAndInsertionOrder)
}

func TestMapBatchPreservesPublishedPaths(t *testing.T) {
	root := NewEmptyMap()
	for i := int64(0); i < 200; i++ {
		root = root.MapSet(NewInt(i), NewInt(i))
	}
	for _, base := range []Value{NewEmptyMap(), NewMap([][2]Value{{NewStr("A"), NewInt(0)}}), root} {
		batch, ok := base.BeginMapBatch()
		if !ok {
			t.Fatal("could not begin")
		}
		alias := batch
		before := base.String()
		expected := base
		for i := int64(0); i < 750; i++ {
			k, v := NewInt(i%311), NewInt(-i)
			if i%8 == 0 {
				k = NewStr("a")
			}
			expected = expected.MapSet(k, v)
			size := ValueBytes(expected)
			if batch.Put(k, v, size-1) || !batch.Put(k, v, size) {
				t.Fatalf("incorrect quota boundary at %d", i)
			}
		}
		if alias.Put(NewInt(600), NewAnon(-7), 0) {
			t.Fatal("accepted a finalizable value")
		}
		got := batch.Freeze()
		if alias.Put(NewInt(0), NewInt(42), 0) {
			t.Fatal("copy remained writable after freeze")
		}
		if base.String() != before || !got.Equal(expected) || ValueBytes(got) != ValueBytes(expected) ||
			fmt.Sprint(got.PairsInInsertionOrder()) != fmt.Sprint(expected.PairsInInsertionOrder()) {
			t.Fatal("batch changed an alias, contents, byte size or order")
		}
	}
}

func FuzzMapUpdatesPreserveSnapshotsAndInsertionOrder(f *testing.F) {
	// MakeFuzz interprets bytes as Rapid choices, not serialized operations.
	// Keep enough choice data for complete bounded histories; exhausted inputs
	// are skipped by Rapid rather than treated as checked histories.
	f.Add(make([]byte, 128))
	seed := make([]byte, 16*1024)
	_, _ = rand.New(rand.NewSource(743)).Read(seed)
	f.Add(seed)
	f.Fuzz(rapid.MakeFuzz(mapUpdatesPreserveSnapshotsAndInsertionOrder))
}

type mapHistoryOperation struct {
	delete bool
	key    int64
	upper  bool
	value  Value
}

// A logical key ID determines an independent typed key. String spelling may
// change on overwrite while its case-insensitive identity stays the same.
func mapHistoryKey(id int64, upper bool) Value {
	n := id / 4
	switch id % 4 {
	case 0:
		return NewInt(n)
	case 1:
		prefix := "k"
		if upper {
			prefix = "K"
		}
		return NewStr(fmt.Sprintf("%s%d", prefix, n))
	case 2:
		return NewFloat(float64(n))
	default:
		return NewObj(ObjID(n))
	}
}

// This single property runs under both Rapid's shrinking/replay runner and
// Go's coverage-guided fuzzer. Rapid logs generation choices; the explicit
// action log also keeps the concrete history readable if generators change.
func mapUpdatesPreserveSnapshotsAndInsertionOrder(t *rapid.T) {
	operation := rapid.Custom(func(t *rapid.T) mapHistoryOperation {
		op := mapHistoryOperation{
			delete: rapid.SampledFrom([]bool{false, false, false, true}).Draw(t, "delete"),
			key:    rapid.Int64Range(0, 119).Draw(t, "key"),
			upper:  rapid.Bool().Draw(t, "uppercase key"),
		}
		if !op.delete {
			value := NewInt(rapid.Int64().Draw(t, "value"))
			switch rapid.IntRange(0, 2).Draw(t, "value shape") {
			case 0:
				op.value = value
			case 1:
				op.value = NewList([]Value{value, NewStr("nested")})
			case 2:
				op.value = NewMap([][2]Value{{NewStr("nested"), NewList([]Value{value})}})
			}
		}
		return op
	})
	// Vary the minimum length so generation also explores longer histories,
	// while shrinking it lets SliceOfN remove groups of operations. Keeping
	// the upper bound fixed avoids an exact-length constraint on those removals.
	minimum := rapid.IntRange(1, 128).Draw(t, "minimum history length")
	operations := rapid.SliceOfN(operation, minimum, 256).Draw(t, "operations")
	m := NewEmptyMap()
	reference := map[int64]Value{}
	spellings := map[int64]Value{}
	var order []int64
	snapshots := []Value{m}
	expected := [][][2]Value{nil}
	step := -1
	check := func(version int, m Value, pairs [][2]Value) {
		t.Helper()
		got := m.PairsInInsertionOrder()
		if len(got) != len(pairs) || m.Len() != len(pairs) {
			t.Fatalf("after op %d snapshot %d: map length %d/%d, want %d", step, version, len(got), m.Len(), len(pairs))
		}
		for i, p := range pairs {
			if !got[i][0].Identical(p[0]) || !got[i][1].Identical(p[1]) {
				t.Fatalf("after op %d snapshot %d: insertion pair %d = %v, want %v", step, version, i, got[i], p)
			}
			value, ok := m.MapGet(p[0])
			if !ok || !value.Identical(p[1]) {
				t.Fatalf("after op %d snapshot %d: lookup %v = %v/%v, want %v", step, version, p[0], value, ok, p[1])
			}
		}
		if ValueBytes(m) != ValueBytes(NewMap(pairs)) {
			t.Fatalf("after op %d snapshot %d: cached size %d, want %d", step, version, ValueBytes(m), ValueBytes(NewMap(pairs)))
		}
	}
	for i, op := range operations {
		step = i
		key := op.key
		typedKey := mapHistoryKey(key, op.upper)
		if op.delete {
			t.Logf("op %d: delete(%s)", step, typedKey.String())
			m = m.MapDelete(typedKey)
			delete(reference, key)
			delete(spellings, key)
			for j, k := range order {
				if k == key {
					order = append(order[:j], order[j+1:]...)
					break
				}
			}
			if _, ok := m.MapGet(typedKey); ok {
				t.Fatalf("after op %d: deleted key %d remains", step, key)
			}
		} else {
			value := op.value
			t.Logf("op %d: set(%s, %s)", step, typedKey.String(), value.String())
			if _, exists := reference[key]; !exists {
				order = append(order, key)
			}
			reference[key] = value
			spellings[key] = typedKey
			m = m.MapSet(typedKey, value)
		}
		pairs := make([][2]Value, len(order))
		for j, k := range order {
			pairs[j] = [2]Value{spellings[k], reference[k]}
		}
		// Force the lazy Toast tree before later aliases change, as in the
		// original fixed-seed test. Expected pairs come only from the model.
		_ = m.Pairs()
		snapshots = append(snapshots, m)
		expected = append(expected, pairs)
		for version, snapshot := range snapshots {
			check(version, snapshot, expected[version])
		}
	}
}

func TestMapOverwriteCaseAndDeleteReinsert(t *testing.T) {
	base := NewMap([][2]Value{{NewStr("A"), NewInt(1)}, {NewStr("b"), NewInt(2)}})
	updated := base.MapSet(NewStr("a"), NewInt(3))
	if got := updated.PairsInInsertionOrder(); len(got) != 2 || got[0][0].Str() != "a" || got[0][1].Int() != 3 {
		t.Fatalf("overwrite: %v", got)
	}
	if got := base.PairsInInsertionOrder(); got[0][0].Str() != "A" || got[0][1].Int() != 1 {
		t.Fatalf("alias mutated: %v", got)
	}
	reinserted := updated.MapDelete(NewStr("A")).MapSet(NewStr("A"), NewInt(4))
	if got := reinserted.PairsInInsertionOrder(); len(got) != 2 || got[0][0].Str() != "b" || got[1][0].Str() != "A" {
		t.Fatalf("reinsert: %v", got)
	}
}

func TestMapIndexFullHashCollision(t *testing.T) {
	a, b := keyHash(NewInt(1)), keyHash(NewInt(2))
	// At depth 16 the hash has been exhausted: only exact typed keys decide.
	n := mapIndexSet(nil, a, indexedMapEntry{mapEntry: mapEntry{key: NewInt(1), val: NewInt(10)}}, 0, 16, nil)
	collision := mapIndexSet(n, b, indexedMapEntry{mapEntry: mapEntry{key: NewInt(2), val: NewInt(20)}}, 0, 16, n)
	updated := mapIndexSet(collision, a, indexedMapEntry{mapEntry: mapEntry{key: NewInt(1), val: NewInt(30)}}, 0, 16, collision)
	for _, tc := range []struct {
		n    *mapIndex
		key  mapHash
		want int64
	}{{n, a, 10}, {collision, a, 10}, {collision, b, 20}, {updated, a, 30}} {
		got, ok := mapIndexGet(tc.n, tc.key, 0)
		if !ok || got.val.Int() != tc.want {
			t.Fatalf("collision lookup %v/%v want %d", got, ok, tc.want)
		}
	}
	var removed mapEntry
	deleted, found := mapIndexDelete(updated, a, 0, &removed, nil)
	if !found || removed.key.Int() != 1 || removed.val.Int() != 30 {
		t.Fatalf("removed collision entry = %v/%v", removed, found)
	}
	if _, ok := mapIndexGet(deleted, a, 0); ok {
		t.Fatal("deleted collision key remains")
	}
	if got, ok := mapIndexGet(deleted, b, 0); !ok || got.val.Int() != 20 {
		t.Fatal("deleted wrong collision entry")
	}
}

func TestMapConcurrentAliasUpdates(t *testing.T) {
	base := NewMap([][2]Value{{NewStr("a"), NewInt(1)}, {NewStr("b"), NewInt(2)}})
	var wg sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				updated := base.MapSet(NewInt(int64(i)), NewInt(int64(i)))
				_ = base.MayHoldFinalizable()
				_ = updated.Pairs()
				if updated.MapDelete(NewStr("a")).Len() != 2 {
					t.Error("bad derived length")
				}
			}
		}()
	}
	wg.Wait()
	if base.Len() != 2 {
		t.Fatal("shared map changed")
	}
}

func TestMapBulkBuilderPublishesIndependentLeaves(t *testing.T) {
	pairs := make([][2]Value, 513)
	for i := range pairs {
		pairs[i] = [2]Value{NewInt(int64(i)), NewInt(int64(i))}
	}
	// Duplicate replacement must not add an order record or retain its old value.
	pairs = append(pairs, [2]Value{NewInt(256), NewInt(999)})
	base := NewMap(pairs)
	updated := base
	for i := 0; i < 513; i++ {
		updated = updated.MapSet(NewInt(int64(i)), NewInt(-1))
		if i%2 == 0 {
			updated = updated.MapDelete(NewInt(int64(i)))
		}
	}
	if base.Len() != 513 || updated.Len() != 256 {
		t.Fatalf("lengths %d/%d", base.Len(), updated.Len())
	}
	for i := 0; i < 513; i++ {
		want := int64(i)
		if i == 256 {
			want = 999
		}
		if got, ok := base.MapGet(NewInt(int64(i))); !ok || got.Int() != want {
			t.Fatalf("bulk alias key %d = %v/%v", i, got, ok)
		}
		got, ok := updated.MapGet(NewInt(int64(i)))
		if ok != (i%2 == 1) || (ok && got.Int() != -1) {
			t.Fatalf("updated key %d = %v/%v", i, got, ok)
		}
	}
	order := base.PairsInInsertionOrder()
	for i, pair := range order {
		if pair[0].Int() != int64(i) {
			t.Fatalf("bulk order %d = %v", i, pair[0])
		}
	}
}

func TestMapFinalizationScanDoesNotAllocate(t *testing.T) {
	pairs := make([][2]Value, 2000)
	for i := range pairs {
		pairs[i] = [2]Value{NewInt(int64(i)), NewInt(int64(i))}
	}
	for _, tainted := range []bool{false, true} {
		if tainted {
			pairs[len(pairs)-1][1] = NewAnon(47)
		}
		m := NewMap(pairs).goMap()
		allocs := testing.AllocsPerRun(20, func() {
			// Force the first scan, not the cheap cached follow-up.
			m.finalizableResolved.Store(int32(finalizableUnknown))
			if got := m.mayHoldFinalizable(); got != tainted {
				t.Fatalf("finalizable=%v, want %v", got, tainted)
			}
		})
		if allocs != 0 {
			t.Fatalf("first finalization scan allocated %v times", allocs)
		}
	}
}
