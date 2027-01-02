package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// BenchmarkTxnTopologyFlush measures the staged move flushed before a coarse
// builtin, with and without subsequent reads in the same transaction.
func BenchmarkTxnTopologyFlush(b *testing.B) {
	for _, postReads := range []bool{false, true} {
		name := "without_reads"
		if postReads {
			name = "with_reads"
		}
		b.Run(name, func(b *testing.B) {
			store := buildBenchStore(b)
			if err := store.Add(NewObject(1, 0)); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tx := store.BeginSnapshot(0)
				where := types.ObjNothing
				if i%2 == 0 {
					where = 0
				}
				if ec := tx.MoveObject(1, where, 0); ec != types.E_NONE {
					b.Fatal(ec)
				}
				tx.PrepareLiveMutation()
				if ec := tx.FlushStagedToLive(); ec != types.E_NONE {
					b.Fatal(ec)
				}
				tx.MarkLiveMutated()
				if postReads {
					if _, ec := tx.Location(1); ec != types.E_NONE {
						b.Fatal(ec)
					}
					if _, ec := tx.FindProperty(0, "counter"); ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
				if ec := tx.Commit(); ec != types.E_NONE {
					b.Fatal(ec)
				}
				tx.Release()
			}
		})
	}
}

// buildBenchStore creates a single object carrying a writable "counter" property.
func buildBenchStore(b *testing.B) *Store {
	b.Helper()
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		b.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "counter", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		b.Fatalf("DefineProperty failed: %v", errCode)
	}
	return store
}

// BenchmarkTxnPropertyWriteCommit measures the dominant write path: begin a txn,
// stage one property write, and commit. This is the path whose per-commit
// write-staging-map allocations the lazy-init change targets.
func BenchmarkTxnPropertyWriteCommit(b *testing.B) {
	store := buildBenchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx := store.BeginSnapshot(0)
		if errCode := tx.SetPropertyValue(0, "counter", types.NewInt(int64(i))); errCode != types.E_NONE {
			b.Fatalf("SetPropertyValue failed: %v", errCode)
		}
		if errCode := tx.Commit(); errCode != types.E_NONE {
			b.Fatalf("Commit failed: %v", errCode)
		}
		tx.Release()
	}
}

func BenchmarkLocalPropertyEdit(b *testing.B) {
	for _, size := range []int{500, 4000} {
		for _, kind := range []string{"list", "last", "map"} {
			b.Run(fmt.Sprintf("%s/%d", kind, size), func(b *testing.B) {
				s := buildBenchStore(b)
				v := types.NewList(make([]types.Value, size))
				if kind == "map" {
					v = types.NewEmptyMap()
					for i := 1; i <= size; i++ {
						key := types.NewInt(int64(i))
						v = v.MapSet(key, key)
					}
				}
				if ec := s.DirectTxn().SetPropertyValue(0, "counter", v); ec != types.E_NONE {
					b.Fatal(ec)
				}
				tx := s.BeginSnapshot(0)
				defer tx.Release()
				i := 0
				for b.Loop() {
					i++
					pos := 1 + i%50
					if kind == "last" {
						pos = size
					}
					value := types.NewInt(-int64(i))
					if kind == "map" {
						v = v.MapSet(types.NewInt(int64(pos)), value)
					} else {
						v = v.Set(pos, value)
					}
					_, outcome, ec, err := tx.WriteLocalProperty(0, "counter", v, func(PropertyView) error { return nil })
					if outcome != LocalWriteDone || ec != types.E_NONE || err != nil {
						b.Fatal(outcome, ec, err)
					}
				}
			})
		}
	}
}

// BenchmarkTxnReadOnlyCommit measures the common read-only task path: begin a
// txn, read a property, and commit (a no-op commit, since no writes were
// staged). With lazy write-staging maps this path allocates zero write maps.
func BenchmarkTxnReadOnlyCommit(b *testing.B) {
	store := buildBenchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx := store.BeginSliceSnapshot(true)
		if _, errCode := tx.FindProperty(0, "counter"); errCode != types.E_NONE {
			b.Fatalf("FindProperty failed: %v", errCode)
		}
		if errCode := tx.Commit(); errCode != types.E_NONE {
			b.Fatalf("Commit failed: %v", errCode)
		}
		tx.ReturnSliceSnapshot()
	}
}

func BenchmarkSliceReads(b *testing.B) {
	for _, n := range []int{1, 10, 24, 100} {
		for _, write := range []bool{false, true} {
			b.Run(fmt.Sprintf("%d/write=%t", n, write), func(b *testing.B) {
				s := buildBenchStore(b)
				for i := 1; i < n; i++ {
					id := types.ObjID(i)
					if err := s.Add(NewObject(id, 0)); err != nil {
						b.Fatal(err)
					}
					if ec := s.DirectTxn().DefineProperty(id, "counter", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
				b.ReportAllocs()
				var value int64
				for b.Loop() {
					tx := s.BeginSliceSnapshot(!write)
					for id := range types.ObjID(n) {
						if !tx.Valid(id) {
							b.Fatal(id)
						}
						if _, ec := tx.FindProperty(id, "counter"); ec != types.E_NONE {
							b.Fatal(ec)
						}
					}
					if write {
						value++
						if ec := tx.SetPropertyValue(0, "counter", types.NewInt(value)); ec != types.E_NONE {
							b.Fatal(ec)
						}
					}
					if ec := tx.Commit(); ec != types.E_NONE {
						b.Fatal(ec)
					}
					tx.ReturnSliceSnapshot()
				}
			})
		}
	}
}

func TestReadOnlyCommitKeepsFirstPropertyMemoHitLocal(t *testing.T) {
	s := siteWorld(t)
	warm := s.BeginSnapshot(0)
	if _, ec := warm.FindProperty(2, "p"); ec != types.E_NONE {
		warm.Release()
		t.Fatal(ec)
	}
	warm.Release()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, ec := tx.FindProperty(2, "p"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	m := tx.meta
	if m == nil || len(m.propMemoHits) != 1 || &m.propMemoHits[0] != &m.firstPropMemoHit[0] {
		t.Fatal("first memo hit did not use local storage")
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx.Release()
	next := s.BeginSnapshotAfter(tx)
	defer next.ReturnSliceSnapshot()
	if m.firstPropMemoHit[0] != (propMemoHit{}) || next.meta != nil && next.meta.propMemoHits != nil {
		t.Fatal("first memo hit storage survived snapshot handoff")
	}
}
