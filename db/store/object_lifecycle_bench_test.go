package store

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func BenchmarkAnonymousChildSetGrowth(b *testing.B) {
	for _, count := range []int{1000, 4000, 16000} {
		for _, recycle := range []bool{false, true} {
			b.Run(fmt.Sprintf("children=%d/recycle=%t", count, recycle), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					s := NewStore()
					parent, _ := loadedClass(b, s, 0)
					tx := s.DirectTxn()
					ids := make([]types.ObjID, count)
					create := func() {
						for i := range ids {
							var errCode types.ErrorCode
							ids[i], errCode = tx.CreateObject([]types.ObjID{parent}, 1, true)
							if errCode != types.E_NONE {
								b.Fatal(errCode)
							}
						}
					}
					if recycle {
						create()
					}
					b.StartTimer()
					if recycle {
						for _, id := range ids {
							if err := s.Recycle(id); err != nil {
								b.Fatal(err)
							}
						}
					} else {
						create()
					}
					b.StopTimer()
					children, errCode := tx.AnonymousChildren(parent)
					want := count
					if recycle {
						want = 0
					}
					if errCode != types.E_NONE || len(children) != want {
						b.Fatalf("children=%d error=%v, want %d children", len(children), errCode, want)
					}
					b.StartTimer()
				}
				b.ReportMetric(float64(count), "objects/op")
			})
		}
	}
}

// BenchmarkRetainedCreatedObjects measures live heap after a full GC, separately
// from transient allocations. Time and alloc/op include GC and are not throughput
// results. Use -benchtime=1x; the retained-B/object metric is the comparison.
func BenchmarkRetainedCreatedObjects(b *testing.B) {
	const count = 1024
	for _, anonymous := range []bool{false, true} {
		b.Run(fmt.Sprintf("anon=%t", anonymous), func(b *testing.B) {
			for b.Loop() {
				s := NewStore()
				parent, _ := loadedClass(b, s, 150)
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				for range count {
					tx := s.BeginSnapshot(0)
					_, ec := tx.CreateObject([]types.ObjID{parent}, 1, anonymous)
					if ec != types.E_NONE {
						b.Fatal(ec)
					}
					ec = tx.Commit()
					tx.Release()
					if ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
				if active := s.ActiveReadTransactions(); active != 0 {
					b.Fatalf("cohort retained %d snapshots", active)
				}
				runtime.GC()
				runtime.ReadMemStats(&after)
				runtime.KeepAlive(s)
				b.ReportMetric(float64(int64(after.HeapAlloc)-int64(before.HeapAlloc))/count, "retained-B/object")
			}
		})
	}
}

// Each sample uses a fresh store and exactly 32 objects. In particular, recycle
// is measured with already committed objects, not with its creation included.
func BenchmarkObjectLifecycle(b *testing.B) {
	const count = 32
	for _, anonymous := range []bool{false, true} {
		for _, fixture := range []struct{ slots, parents int }{{0, 1}, {150, 1}, {150, 2}} {
			for _, operation := range []string{"Create", "Recycle", "Pair"} {
				b.Run(fmt.Sprintf("anon=%t/slots=%d/%s/parents=%d", anonymous, fixture.slots, operation, fixture.parents), func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						b.StopTimer()
						s := NewStore()
						parent, _ := loadedClass(b, s, fixture.slots)
						parents := []types.ObjID{parent}
						if fixture.parents == 2 {
							addLoaded(b, s, 3, nil, map[string]Property{"extra": NewProperty(types.NewInt(91), 1, PropRead, false, true)})
							parents = append(parents, 3)
							s.ShareLoadedPropertySlots(nil)
						}
						create := func() types.ObjID {
							tx := s.BeginSnapshot(0)
							defer tx.Release()
							id, ec := tx.CreateObject(parents, 1, anonymous)
							if ec != types.E_NONE {
								b.Fatal(ec)
							}
							if ec := tx.Commit(); ec != types.E_NONE {
								b.Fatal(ec)
							}
							return id
						}
						recycle := func(id types.ObjID) {
							if anonymous {
								if err := s.Recycle(id); err != nil {
									b.Fatal(err)
								}
								return
							}
							tx := s.BeginSnapshot(0)
							defer tx.Release()
							if handled, ec := tx.RecycleObject(id); !handled || ec != types.E_NONE {
								b.Fatalf("recycle: handled=%t error=%v", handled, ec)
							}
							if ec := tx.Commit(); ec != types.E_NONE {
								b.Fatal(ec)
							}
						}
						var ids [count]types.ObjID
						if operation == "Recycle" {
							for i := range ids {
								ids[i] = create()
							}
							// Creation has different transient allocation costs in the
							// two arms. Finish its GC before timing destruction alone.
							runtime.GC()
						}
						b.StartTimer()
						for i := range ids {
							if operation != "Recycle" {
								ids[i] = create()
							}
							if operation != "Create" {
								recycle(ids[i])
							}
						}
						b.StopTimer()
						if active := s.ActiveReadTransactions(); active != 0 {
							b.Fatalf("cohort retained %d snapshots", active)
						}
						for _, id := range ids {
							if got, want := s.DirectTxn().Valid(id), operation == "Create"; got != want {
								b.Fatalf("valid(%d) = %t, want %t", id, got, want)
							}
						}
						b.StartTimer()
					}
					b.ReportMetric(count, "objects/op")
				})
			}
		}
	}
}
