package store

import (
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// BenchmarkWaifMaintenanceStoreWait measures acquisition time for unrelated
// reader and writer probes while ordinary WAIF maintenance runs concurrently.
func BenchmarkWaifMaintenanceStoreWait(b *testing.B) {
	for _, mode := range []string{"registry", "registry-with-class-renames", "history-pruning"} {
		b.Run(mode, func(b *testing.B) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				b.Fatal(err)
			}
			direct := s.DirectTxn()
			if ec := direct.DefineProperty(0, ":before", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				b.Fatal(ec)
			}
			var waifs [24]types.Value
			for i := range waifs {
				waifs[i] = types.NewWaif(0, 0)
				s.RegisterWaif(0, waifs[i])
				if ec := direct.SetWaifProperty(waifs[i], "before", types.NewInt(0)); ec != types.E_NONE {
					b.Fatal(ec)
				}
			}
			type waits struct {
				count    int
				duration time.Duration
			}
			var readerWait, writerWait waits
			var probes sync.WaitGroup
			start, stop := make(chan struct{}), make(chan struct{})
			probe := func(lock, unlock func(), result *waits) {
				defer probes.Done()
				<-start
				for {
					select {
					case <-stop:
						return
					default:
					}
					t0 := time.Now()
					lock()
					result.duration += time.Since(t0)
					unlock()
					result.count++
					runtime.Gosched()
				}
			}
			probes.Add(2)
			go probe(s.mu.RLock, s.mu.RUnlock, &readerWait)
			go probe(s.mu.Lock, s.mu.Unlock, &writerWait)
			b.ResetTimer()
			close(start)
			for i := 0; i < b.N; i++ {
				switch mode {
				case "registry", "registry-with-class-renames":
					for range 24 {
						value := types.NewWaif(0, 0)
						s.RegisterWaif(0, value)
						// Exercise the cleanup callback's body deterministically.
						s.unregisterWaif(0, value.WaifIdentity())
						runtime.KeepAlive(value)
					}
					if mode == "registry-with-class-renames" {
						from, to := ":before", ":after"
						if i%2 != 0 {
							from, to = to, from
						}
						if ec := direct.RenameProperty(0, from, to); ec != types.E_NONE {
							b.Error(ec)
						}
					}
				case "history-pruning":
					reader := s.BeginSnapshot(0)
					for _, value := range waifs {
						if ec := direct.SetWaifProperty(value, "before", types.NewInt(int64(i))); ec != types.E_NONE {
							b.Error(ec)
						}
					}
					reader.Release()
				}
			}
			close(stop)
			probes.Wait()
			b.StopTimer()
			b.ReportMetric(float64(readerWait.duration.Nanoseconds())/float64(max(readerWait.count, 1)), "reader-ns/wait")
			b.ReportMetric(float64(writerWait.duration.Nanoseconds())/float64(max(writerWait.count, 1)), "writer-ns/wait")
			b.ReportMetric(float64(readerWait.count+writerWait.count), "probes")
		})
	}
}
