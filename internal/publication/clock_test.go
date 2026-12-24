package publication

import (
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Enumerate all merges of A's three installs, B followed by its dependent C,
// and a reader. Keep the sampled cut through displacements and slot reuse.
func TestCompletionOrder(t *testing.T) {
	var explore func([]byte, int, int, bool)
	explore = func(path []byte, a, b int, sampled bool) {
		if a < 5 {
			explore(append(path, 'A'), a+1, b, sampled)
		}
		if b < 4 {
			explore(append(path, 'B'), a, b+1, sampled)
		}
		if !sampled {
			explore(append(path, 'R'), a, b, true)
		}
		if a != 5 || b != 4 || !sampled {
			return
		}
		var c Clock
		var obj [5]*Record
		var stamp [5]uint64
		var seen [5]bool
		var cut uint64
		var slots, snapshot [2]uint64
		var x, y int
		tx := c.Prepare()
		for _, step := range path {
			switch step {
			case 'A':
				switch x {
				case 0, 1, 2:
					obj[x] = tx
				case 3:
					if !tx.Publish(c.Load() + 1) {
						t.Fatal("publish")
					}
					slots[0]++
					for i := range 3 {
						stamp[i] = c.Load()
					}
				case 4:
					if !tx.Visible() {
						t.Fatalf("%s: disappeared", path)
					}
				}
				x++
			case 'B':
				i := 3 + y/2
				if y%2 == 0 {
					obj[i] = c.Prepare()
				} else {
					if !obj[i].Publish(c.Load() + 1) {
						t.Fatal("publish")
					}
					slots[1]++
					stamp[i] = c.Load()
				}
				y++
			case 'R':
				cut = c.Load()
				snapshot = slots
				for i, r := range obj {
					seen[i] = r != nil && r.Visible()
				}
			}
		}
		for i, r := range obj {
			want := snapshot[0] > 0
			if i >= 3 {
				want = snapshot[1] >= uint64(i-2)
			}
			if !r.Visible() || seen[i] != want || (stamp[i] <= cut) != want {
				t.Fatalf("%s: %d cut %d stamps %v seen %v slots %v", path, i, cut, stamp, seen, snapshot)
			}
		}
	}
	explore(nil, 0, 0, false)
}

func TestRacingHandoff(t *testing.T) {
	var c Clock
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 1000 {
				r := c.Prepare()
				for !r.Publish(c.Load() + 1) {
				}
				if !r.Visible() || c.Load() < r.ts {
					t.Error("decision lost")
					return
				}
			}
		})
	}
	wg.Wait()
	if c.Load() != 8000 {
		t.Fatal(c.Load())
	}
}

// Even with stable slots, a single pass can see C without B. A scalar
// count cannot tell which of two independent writers had completed.
func TestDistributedCut(t *testing.T) {
	var slots [2]atomic.Uint64
	var first, second [2]uint64
	first[0] = slots[0].Load()
	slots[0].Add(1) // B
	slots[1].Add(1) // C read B
	first[1] = slots[1].Load()
	for i := range slots {
		second[i] = slots[i].Load()
	}
	if first != [2]uint64{0, 1} || first == second {
		t.Fatal(first, second)
	}
	if first[0]+first[1] != 1 || first == [2]uint64{1, 0} {
		t.Fatal("expected ambiguous numeric cut")
	}
}

// The distributed prototype gives every worker a permanent padded slot
// and reuses reader buffers. This excludes growth and allocation costs.
func BenchmarkCapture(b *testing.B) {
	for _, interval := range []int{1, 10} {
		for _, vector := range []bool{false, true} {
			b.Run(fmt.Sprintf("writeEvery%d/vector%t", interval, vector), func(b *testing.B) {
				var c Clock
				var worker, retries atomic.Int64
				type slot struct {
					seq atomic.Uint64
					_   [56]byte
				}
				table := make([]slot, runtime.GOMAXPROCS(0))
				var lock sync.Mutex
				var samples []int64
				b.ReportAllocs()
				b.RunParallel(func(pb *testing.PB) {
					id := worker.Add(1) - 1
					buf := make([]uint64, len(table))
					var count int
					var retry int64
					var local []int64
					for pb.Next() {
						count++
						sample := count%128 == 0
						var start time.Time
						if sample {
							start = time.Now()
						}
						if vector {
						collect:
							for {
								for i := range table {
									buf[i] = table[i].seq.Load()
								}
								for i := range table {
									if buf[i] != table[i].seq.Load() {
										retry++
										continue collect
									}
								}
								break
							}
						} else {
							_ = c.Load()
						}
						if sample {
							local = append(local, time.Since(start).Nanoseconds())
						}
						if count%interval != 0 {
							continue
						}
						if vector {
							table[id].seq.Add(1)
						} else {
							r := c.Prepare()
							for !r.Publish(c.Load() + 1) {
								retry++
							}
						}
					}
					retries.Add(retry)
					lock.Lock()
					samples = append(samples, local...)
					lock.Unlock()
				})
				b.StopTimer()
				slices.Sort(samples)
				if len(samples) > 0 {
					b.ReportMetric(float64(samples[len(samples)*99/100]), "ns/p99-begin")
				}
				b.ReportMetric(float64(retries.Load())/float64(b.N), "retries/op")
			})
		}
	}
}
