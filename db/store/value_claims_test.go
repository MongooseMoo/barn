package store

import (
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

func claimFixture(t testing.TB, n int) *Store {
	t.Helper()
	s := NewStore()
	for id := range types.ObjID(n) {
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
		for name, v := range map[string]types.Value{
			"m": types.NewMap(nil), "n": types.NewInt(0), "set": types.NewList(nil),
		} {
			if ec := s.DirectTxn().DefineProperty(id, name, NewProperty(v, 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
		}
	}
	return s
}

func projectDelta(tx *StoreTxn, id types.ObjID, name string, arg types.Value, remove bool) bool {
	plan := &slotop.Plan{Kind: slotop.Add}
	if name == "set" {
		plan.Kind = slotop.SetAdd
		if remove {
			plan.Kind = slotop.SetRemove
		}
	}
	view, ok := tx.ProjectProperty(id, name, plan, arg, types.None)
	if !ok {
		return false
	}
	var next types.Value
	if remove {
		next = view.Value.DeleteAt(1)
	} else if name == "set" {
		next = view.Value.Append(arg)
	} else {
		next = types.NewInt(view.Value.Int() + arg.Int())
	}
	_, handled, err := tx.WriteProjected(id, name, plan, next, 0, func(PropertyView) error { return nil })
	return handled && err == nil
}

// Holding a reader on the structural barrier prevents even a single fallback
// to exclusive publication. Start every writer before any of them can commit.
func TestSharedValueClaims(t *testing.T) {
	s := claimFixture(t, 1)
	w := types.NewWaif(0, 0)
	const count = 8
	var writers []*StoreTxn
	for i := range count {
		key := strconv.Itoa(i)
		for _, name := range []string{"m", "n", "set", "waif"} {
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			switch name {
			case "m":
				keyedWrite(t, tx, key, int64(i+1))
			case "waif":
				mustOK(t, tx.SetWaifProperty(w, key, types.NewInt(int64(i+1))))
			case "set", "n":
				if !projectDelta(tx, 0, name, types.NewInt(int64(i+1)), false) {
					t.Fatalf("could not stage %s", name)
				}
			}
			writers = append(writers, tx)
		}
	}
	s.commitMu.RLock()
	unlock := time.AfterFunc(2*time.Second, s.commitMu.RUnlock)
	var wg sync.WaitGroup
	for _, tx := range writers {
		wg.Go(func() {
			if ec := tx.Commit(); ec != types.E_NONE {
				t.Errorf("commit: %v %v", ec, tx.Conflicts())
			}
		})
	}
	wg.Wait()
	if unlock.Stop() {
		s.commitMu.RUnlock()
	} else {
		t.Error("a value commit needed the exclusive publication barrier")
	}
	n, ec := s.DirectTxn().PropertyValue(0, "n")
	if ec != types.E_NONE || n.Int() != count*(count+1)/2 {
		t.Fatalf("counter = %v, %v", n, ec)
	}
	set, ec := s.DirectTxn().PropertyValue(0, "set")
	if ec != types.E_NONE || set.Len() != count {
		t.Fatalf("set = %v, %v", set, ec)
	}
	for i := range count {
		key := strconv.Itoa(i)
		want := int64(i + 1)
		field, present, err := s.DirectTxn().WaifProperty(w, key)
		if entry, ok := liveEntry(t, s, key); !ok || entry != want || !present || err != types.E_NONE || field.Int() != want || set.SetIndex(types.NewInt(want)) == 0 {
			t.Errorf("missing update %d, entry=%d field=%v err=%v", want, entry, field, err)
		}
	}
}

// One writer reads the WAIF and writes a map, the other reads the map and
// writes the WAIF. No serial order can admit both.
func TestSharedValueSkew(t *testing.T) {
	s := claimFixture(t, 1)
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
	for i := int64(1); i <= 50; i++ {
		a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
		if _, ok, ec := a.WaifProperty(w, "n"); !ok || ec != types.E_NONE {
			t.Fatalf("WAIF read: %v, %v", ok, ec)
		}
		keyedWrite(t, a, "x", i)
		keyedRead(t, b, "x")
		mustOK(t, b.SetWaifProperty(w, "n", types.NewInt(i)))
		done := make(chan types.ErrorCode, 1)
		go func() { done <- a.Commit() }()
		bErr, aErr := b.Commit(), <-done
		if (aErr == types.E_NONE) == (bErr == types.E_NONE) || !a.ValidationFailed() && !b.ValidationFailed() {
			t.Fatalf("expected one validation conflict: %v, %v", aErr, bErr)
		}
		a.Release()
		b.Release()
	}
}

func TestSharedMapFinalizerRebase(t *testing.T) {
	s := mapKeyStore(t, kv("x", 0))
	w := types.NewWaif(0, 0)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	keyedWrite(t, tx, "x", 1)
	m, ec := s.DirectTxn().PropertyValue(0, "m")
	mustOK(t, ec)
	mustOK(t, s.DirectTxn().SetPropertyValue(0, "m", m.MapSet(types.NewStr("w"), w)))
	requireRoots(t, s, w)
	var inline [8]slotClaim
	if claims := tx.claimValues(inline[:0]); claims != nil {
		releaseValues(claims)
		s.commitMu.RUnlock()
		t.Fatal("rebasing a finalizable reference needs the reference-graph barrier")
	}
	mustCommit(t, tx)
	requireRoots(t, s, w)
	if n, ok := liveEntry(t, s, "x"); !ok || n != 1 {
		t.Fatalf("merged x: %d, %v", n, ok)
	}
}

func TestSharedMemoClearIntermediateCut(t *testing.T) {
	s := propMemoStore(t)
	warmPropMemo(t, s, 2, "p")
	mustOK(t, s.DirectTxn().SetPropertyValue(1, "p", types.NewStr("intermediate")))
	middle := s.BeginSnapshot(0)
	defer middle.Release()
	mustOK(t, s.DirectTxn().ClearPropertyOverride(1, "p"))
	fresh := s.BeginSnapshot(0)
	defer fresh.Release()
	if p, ec := fresh.PropertyValue(2, "p"); ec != types.E_NONE || p.Str() != "root" || !fresh.usedPropMemo {
		t.Fatalf("fresh lookup failed to revalidate the original path: %v, %v", p, ec)
	}
	if p, ec := middle.PropertyValue(2, "p"); ec != types.E_NONE || p.Str() != "intermediate" {
		t.Fatalf("intermediate snapshot missed its override: %v, %v", p, ec)
	}
}

func TestSharedMemoChurnThenNearerVerb(t *testing.T) {
	s, tx := memoUserTxn(t)
	defer tx.Release()
	if _, ec := s.DirectTxn().CreateObject(nil, 0, false); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if _, id := lookTimes(t, tx, 1); id != 0 || !tx.usedVerbMemo || tx.verbScans.len() != 0 {
		t.Fatalf("unrelated creation discarded memo, definer #%d", id)
	}
	addVerbT(t, s, 1, []string{"look"}, VerbRead|VerbExecute)
	if _, id := lookTimes(t, tx, 1); id != 0 || tx.verbScans.len() != 3 {
		t.Fatalf("changed path resolved to #%d with %d scans", id, tx.verbScans.len())
	}
	mustOK(t, tx.SetPropertyValue(2, "p", types.NewInt(1)))
	if tx.Commit() == types.E_NONE {
		t.Fatal("committed after a nearer verb was added")
	}
}

func TestSharedMemoDuringObjectChurn(t *testing.T) {
	s := propMemoStore(t)
	addVerbT(t, s, 0, []string{"look"}, VerbRead|VerbExecute)
	read := func(tx *StoreTxn) {
		if _, id, err := tx.FindCallableVerb(2, "look"); err != nil || id != 0 {
			t.Fatalf("verb: %v %v", id, err)
		}
		if p, ec := tx.PropertyValue(2, "p"); ec != types.E_NONE || p.Str() != "root" {
			t.Fatalf("property: %v %v", p, ec)
		}
	}
	warm := s.BeginSnapshot(0)
	read(warm)
	warm.Release()
	var verbs, props int
	for range 50 {
		before := s.BeginSnapshot(0)
		id, ec := s.DirectTxn().CreateObject([]types.ObjID{3}, 0)
		mustOK(t, ec)
		middle := s.BeginSnapshot(0)
		writer := s.BeginSnapshot(0)
		handled, ec := writer.RecycleObject(id)
		if !handled || ec != types.E_NONE {
			t.Fatalf("recycle = %v %v", handled, ec)
		}
		mustCommit(t, writer)
		writer.Release()
		for _, tx := range []*StoreTxn{middle, before} {
			read(tx)
			if tx.usedVerbMemo {
				verbs++
			}
			if tx.usedPropMemo {
				props++
			}
			tx.Release()
		}
	}
	t.Logf("in-flight memo hits per 100: verb=%d property=%d", verbs, props)
	if verbs != 100 || props != 100 {
		t.Fatal("unrelated create/recycle discarded shared paths")
	}
}

func BenchmarkSharedValueClaims(b *testing.B) {
	for _, name := range []string{"map", "counter", "set", "waif"} {
		b.Run(name, func(b *testing.B) {
			s := claimFixture(b, max(128, runtime.GOMAXPROCS(0)))
			var worker atomic.Int32
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				id := types.ObjID(worker.Add(1) - 1)
				w := types.NewWaif(0, 0)
				key := types.NewStr("key")
				var i int64
				for pb.Next() {
					i++
					tx := s.BeginSnapshot(0)
					switch name {
					case "map":
						view, _, ec := tx.MapPropertyForKey(id, "m", true)
						if ec != types.E_NONE || tx.SetPropertyMapKey(id, "m", key, view.Value.MapSet(key, types.NewInt(i)), 0) != types.E_NONE {
							panic("map write")
						}
					case "counter":
						if !projectDelta(tx, id, "n", types.NewInt(1), false) {
							panic("counter write")
						}
					case "set":
						if !projectDelta(tx, id, "set", types.NewInt(1), i%2 == 0) {
							panic("set write")
						}
					case "waif":
						if tx.SetWaifProperty(w, "n", types.NewInt(i)) != types.E_NONE {
							panic("waif write")
						}
					}
					if ec := tx.Commit(); ec != types.E_NONE {
						panic(ec)
					}
					tx.Release()
				}
			})
		})
	}
}
