package store

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// BenchmarkStoreGetParallel models the independent anonymous identities
// probed by concurrently completing or suspending task slices. The shared
// identity is a control for workloads that all read one object.
func BenchmarkStoreGetParallel(b *testing.B) {
	s := NewStore()
	var ids [rwLockShardCount]types.ObjID
	for i := range ids {
		id, ec := s.DirectTxn().CreateObject(nil, 0, true)
		if ec != types.E_NONE {
			b.Fatal(ec)
		}
		ids[i] = id
	}
	for _, mode := range []string{"distinct-identities", "shared-identity"} {
		b.Run(mode, func(b *testing.B) {
			var worker atomic.Uint64
			b.RunParallel(func(pb *testing.PB) {
				slot := worker.Add(1) - 1
				if mode == "shared-identity" {
					slot = 0
				}
				id := ids[slot%uint64(len(ids))]
				for pb.Next() {
					if view, ok := s.Get(id); !ok || !view.Anonymous {
						b.Error("live anonymous identity not found")
					}
				}
			})
		})
	}
}

// BenchmarkStoreGetShardAcquire isolates lock acquisition from object-view
// construction. Each worker uses a distinct anonymous key in the keyed arm.
func BenchmarkStoreGetShardAcquire(b *testing.B) {
	for _, mode := range []string{"unkeyed", "object-keyed"} {
		b.Run(mode, func(b *testing.B) {
			var mu shardedRWMutex
			var worker, totalNanos atomic.Uint64
			b.RunParallel(func(pb *testing.PB) {
				slot := worker.Add(1) - 1
				shard := uintptr(0)
				if mode == "object-keyed" {
					shard = uintptr(uint64(AnonymousIdentityBase) + slot)
				}
				var cumulative time.Duration
				for pb.Next() {
					start := time.Now()
					mu.RLockShard(shard)
					cumulative += time.Since(start)
					mu.RUnlockShard(shard)
				}
				totalNanos.Add(uint64(cumulative.Nanoseconds()))
			})
			b.ReportMetric(float64(totalNanos.Load())/float64(b.N), "reader-ns/acquire")
		})
	}
}
