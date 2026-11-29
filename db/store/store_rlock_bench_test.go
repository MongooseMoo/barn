package store

import (
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Benchmarks for the three paths of #1259, each of which took store.mu.RLock
// before looking at state that is immutable or private to the transaction.

// BenchmarkWaifPropertyParallel is 64 reads of a WAIF property the
// transaction has already read, on every core at once.
func BenchmarkWaifPropertyParallel(b *testing.B) {
	s, _ := immutFixture(b, 0)
	waif := types.NewWaif(0, 0)
	waif.SetProperty("x", types.NewInt(1))
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		tx := s.BeginSnapshot(0)
		defer tx.Release()
		if _, ok, ec := tx.WaifProperty(waif, "x"); ec != types.E_NONE || !ok {
			b.Errorf("first read: ok=%v ec=%v", ok, ec)
			return
		}
		for pb.Next() {
			for range 64 {
				if _, _, ec := tx.WaifProperty(waif, "x"); ec != types.E_NONE {
					b.Errorf("read: %v", ec)
					return
				}
			}
		}
	})
}

// BenchmarkFindPropertyRenewingNotHot is a fresh transaction reading eight
// properties that are not hot, in a store where another property is, on every
// core at once. Each read is the transaction's first read of that slot, so
// each one runs renewAtStaleHotRead.
func BenchmarkFindPropertyRenewingNotHot(b *testing.B) {
	s, ids := immutFixture(b, 2)
	hotObj, obj := ids[0], ids[1]
	if ec := s.DirectTxn().DefineProperty(hotObj, "handle", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		b.Fatal(ec)
	}
	s.MarkHotProperty(hotObj, "handle")
	names := make([]string, 8)
	for i := range names {
		names[i] = "p" + strconv.Itoa(i)
		if ec := s.DirectTxn().DefineProperty(obj, names[i], NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			tx := s.BeginSnapshot(0)
			for _, name := range names {
				_, ec, next := tx.FindPropertyRenewing(obj, name)
				if ec != types.E_NONE || next != tx {
					b.Errorf("read %s: ec=%v renewed=%v", name, ec, next != tx)
					tx.Release()
					return
				}
			}
			tx.Release()
		}
	})
}

// BenchmarkRenewAtStaleHotReadNotHot is renewAtStaleHotRead on a lookup that
// read one slot that is not hot, on every core at once, alone and beside a
// writer that keeps taking store.mu exclusively.
func BenchmarkRenewAtStaleHotReadNotHot(b *testing.B) {
	for _, writer := range []bool{false, true} {
		b.Run(map[bool]string{false: "idle", true: "coarse_writer"}[writer], func(b *testing.B) {
			s, ids := immutFixture(b, 2)
			hotObj, obj := ids[0], ids[1]
			if ec := s.DirectTxn().DefineProperty(hotObj, "handle", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				b.Fatal(ec)
			}
			if ec := s.DirectTxn().DefineProperty(obj, "p", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				b.Fatal(ec)
			}
			s.MarkHotProperty(hotObj, "handle")
			key := propertyReadKey{objID: obj, name: propertyNameKey("p")}
			stop := make(chan struct{})
			stopped := make(chan struct{})
			if writer {
				go func() {
					defer close(stopped)
					for i := 0; ; i++ {
						select {
						case <-stop:
							return
						default:
						}
						s.DirectTxn().SetPropertyValue(hotObj, "handle", types.NewInt(int64(i)))
					}
				}()
			} else {
				close(stopped)
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				tx := s.BeginSnapshot(0)
				defer tx.Release()
				tx.ensureMeta().newReads = append(tx.ensureMeta().newReads[:0], key)
				for pb.Next() {
					if tx.renewAtStaleHotRead() != nil {
						b.Error("renewed")
						return
					}
				}
			})
			b.StopTimer()
			close(stop)
			<-stopped
		})
	}
}

// BenchmarkCommitNumberedWriteParallel is one property write and commit per
// iteration, each goroutine writing its own numbered object.
func BenchmarkCommitNumberedWriteParallel(b *testing.B) {
	s, ids := immutFixture(b, 64)
	for _, id := range ids {
		if ec := s.DirectTxn().DefineProperty(id, "counter", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	var next atomic.Int64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		id := ids[int(next.Add(1)-1)%len(ids)]
		for i := 1; pb.Next(); i++ {
			tx := s.BeginSnapshot(0)
			if ec := tx.SetPropertyValue(id, "counter", types.NewInt(int64(i))); ec != types.E_NONE {
				b.Errorf("set: %v", ec)
				tx.Release()
				return
			}
			if ec := tx.Commit(); ec != types.E_NONE {
				b.Errorf("commit: %v", ec)
				tx.Release()
				return
			}
			tx.Release()
		}
	})
}
