package store

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// BenchmarkRenewalReaderWait measures complete renewal rounds, alongside a
// separate store reader measuring only its read-lock acquisition.
func BenchmarkRenewalReaderWait(b *testing.B) {
	for _, mode := range []string{"renew-only", "with-reader"} {
		b.Run(mode, func(b *testing.B) {
			s := NewStore()
			obj := NewObjectBuilder(0)
			names := make([]string, 48)
			for i := range names {
				names[i] = fmt.Sprintf("hold%d", i)
				obj.SetProperty(names[i], NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true))
			}
			if err := s.Add(obj.Build()); err != nil {
				b.Fatal(err)
			}

			stop, done := make(chan struct{}), make(chan struct{})
			var wait time.Duration
			var reads int
			if mode == "with-reader" {
				go func() {
					defer close(done)
					for {
						select {
						case <-stop:
							return
						default:
						}
						start := time.Now()
						s.mu.RLock()
						wait += time.Since(start)
						_ = s.liveObjectLocked(0)
						s.mu.RUnlock()
						reads++
						runtime.Gosched()
					}
				}()
			}

			b.ResetTimer()
			for range b.N {
				tx := s.BeginSnapshot(0)
				for _, name := range names {
					if _, ec := tx.PropertyValue(0, name); ec != types.E_NONE {
						b.Error(ec)
					}
				}
				if next := tx.renewAtCurrentClock(nil); next != nil {
					next.Release()
				} else {
					tx.Release()
					b.Error("renewal refused for unchanged reads")
				}
			}
			b.StopTimer()
			if mode == "with-reader" {
				close(stop)
				<-done
				b.ReportMetric(float64(wait.Nanoseconds())/float64(max(reads, 1)), "reader-ns/acquire")
				b.ReportMetric(float64(reads), "read-probes")
			}
		})
	}
}
