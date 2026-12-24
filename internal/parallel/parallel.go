// Package parallel splits a loop over independent items across processors.
package parallel

import (
	"runtime"
	"sync"
	"sync/atomic"
)

const (
	// maxWorkers bounds the goroutines of one loop. The loops here allocate
	// most of the time, and more goroutines mostly wait for the allocator.
	maxWorkers = 8
	// chunk is how many items a goroutine takes at a time.
	chunk = 16
)

// Each calls do(i) once for every i from 0 to n-1, on up to maxWorkers
// goroutines, in no particular order, and returns when all calls have. Each
// goroutine gets its do from one call of worker, so scratch space made there
// is not shared.
func Each(n int, worker func() (do func(i int))) {
	workers := min(maxWorkers, runtime.GOMAXPROCS(0), (n+chunk-1)/chunk)
	if workers < 2 {
		do := worker()
		for i := range n {
			do(i)
		}
		return
	}
	var next atomic.Int64
	var running sync.WaitGroup
	for range workers {
		running.Go(func() {
			do := worker()
			for {
				end := int(next.Add(chunk))
				first := end - chunk
				if first >= n {
					return
				}
				for i := first; i < min(end, n); i++ {
					do(i)
				}
			}
		})
	}
	running.Wait()
}
