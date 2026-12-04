package store

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func BenchmarkHistoryFloorConcurrentReadersAndCommits(b *testing.B) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		b.Fatal(err)
	}
	var stop atomic.Bool
	var readCount atomic.Uint64
	var readers sync.WaitGroup
	var started sync.WaitGroup
	started.Add(4)
	for range 4 {
		readers.Go(func() {
			var localReads uint64
			defer func() { readCount.Add(localReads) }()
			tx := store.BeginSnapshot(0)
			_, ec := tx.ObjectName(0)
			tx.Release()
			if ec != types.E_NONE {
				b.Error(ec)
			}
			started.Done()
			for !stop.Load() {
				tx := store.BeginSnapshot(0)
				_, ec := tx.ObjectName(0)
				tx.Release()
				if ec != types.E_NONE {
					b.Error(ec)
					return
				}
				localReads++
			}
		})
	}
	join := sync.OnceFunc(func() {
		stop.Store(true)
		readers.Wait()
	})
	defer join()
	started.Wait()

	names := []string{"first", "second"}
	slot := 0
	for b.Loop() {
		tx := store.BeginSnapshot(0)
		ec := tx.SetObjectName(0, names[slot])
		if ec == types.E_NONE {
			ec = tx.Commit()
		}
		tx.Release()
		if ec != types.E_NONE {
			b.Fatal(ec)
		}
		slot = 1 - slot
	}
	join()
	b.ReportMetric(float64(readCount.Load())/b.Elapsed().Seconds(), "reads/s")
}

func BenchmarkHistoryFloorWithLiveReaders(b *testing.B) {
	store := NewStore()
	for range 4 {
		reader := store.BeginSnapshot(0)
		b.Cleanup(reader.Release)
	}
	for b.Loop() {
		store.historyFloor()
	}
}
