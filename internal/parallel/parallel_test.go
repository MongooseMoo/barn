package parallel

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestEachCallsEveryItemOnce(t *testing.T) {
	for _, procs := range []int{1, 2, 16} {
		for _, n := range []int{0, 1, chunk, chunk + 1, 10*chunk - 1, 1000} {
			t.Run(fmt.Sprintf("%d processors, %d items", procs, n), func(t *testing.T) {
				defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(procs))
				calls := make([]atomic.Int32, n)
				var workers atomic.Int32
				Each(n, func() func(int) {
					workers.Add(1)
					own := 0 // the race detector reports this if goroutines share it
					return func(i int) {
						own++
						calls[i].Add(1)
					}
				})
				for i := range calls {
					if got := calls[i].Load(); got != 1 {
						t.Errorf("item %d: %d calls", i, got)
					}
				}
				if got := int(workers.Load()); got > min(procs, maxWorkers) {
					t.Errorf("%d workers", got)
				}
			})
		}
	}
}
