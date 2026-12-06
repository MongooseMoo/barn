package store

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestWaifImageReaderKeepsSnapshotDuringPublication(t *testing.T) {
	s := NewStore()
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
	const updates = 32
	start := make(chan struct{})
	firstWrite := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		tx := s.BeginSnapshot(0)
		readers.Go(func() {
			defer tx.Release()
			<-start
			<-firstWrite
			for range updates {
				v, found, ec := tx.WaifProperty(w, "n")
				if ec != types.E_NONE || !found || v.Int() != 0 {
					t.Errorf("old snapshot reader got %v, %v, %v", v, found, ec)
					return
				}
			}
		})
	}
	close(start)
	defer readers.Wait()
	direct := s.DirectTxn()
	for i := int64(1); i <= updates; i++ {
		ec := direct.SetWaifProperty(w, "n", types.NewInt(i))
		if i == 1 {
			close(firstWrite)
		}
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	copy, ec := direct.WaifProperties(w)
	if ec != types.E_NONE || copy["n"].Int() != updates {
		t.Fatalf("live image properties = %v, %v", copy, ec)
	}
	copy["n"] = types.NewInt(-1)
	waifNumber(t, direct, w, updates)
}

func BenchmarkStoreWaifImageReaders(b *testing.B) {
	for _, writes := range []bool{false, true} {
		name := "readers"
		if writes {
			name = "readers-with-writes"
		}
		b.Run(name, func(b *testing.B) {
			s := NewStore()
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
			direct := s.DirectTxn()
			if _, _, ec := direct.WaifProperty(w, "n"); ec != types.E_NONE {
				b.Fatal(ec)
			}
			var publications atomic.Uint64
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				var i uint64
				for pb.Next() {
					i++
					if writes && i%64 == 0 {
						if ec := direct.SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
							b.Error(ec)
							return
						}
						publications.Add(1)
					} else if _, found, ec := direct.WaifProperty(w, "n"); ec != types.E_NONE || !found {
						b.Errorf("WAIF read: found %v, error %v", found, ec)
						return
					}
				}
			})
			b.ReportMetric(float64(publications.Load()*1000)/float64(b.N), "writes/kop")
		})
	}
}
