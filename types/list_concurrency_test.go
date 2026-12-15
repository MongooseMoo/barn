package types

import (
	"sync"
	"testing"
)

func TestListBatchPrefixAndQuota(t *testing.T) {
	builder, ok := NewEmptyList().BeginListBatch(12)
	if !ok || !builder.Append(NewInt(1), 0) {
		t.Fatal("could not build prefix")
	}
	prefix := builder.Freeze()
	const workers = 16
	results := make(chan Value, workers)
	for i := range workers {
		go func() {
			batch, ok := prefix.BeginListBatch(10)
			alias := batch
			v := NewInt(int64(i + 2))
			limit := prefix.ByteSize() + ValueBytes(v)
			if !ok || batch.Append(v, limit-1) || !batch.Append(v, limit) || batch.Append(NewAnon(-7), 0) {
				results <- None
				return
			}
			out := batch.Freeze()
			if alias.Append(v, 0) || alias.Freeze() != None || out.ByteSize() != limit || out.Get(2) != v {
				results <- None
				return
			}
			results <- out.Append(NewInt(3))
		}()
	}
	seen := make(map[int64]bool)
	for range workers {
		result := <-results
		if result.Type() != TYPE_LIST || result.Len() != 3 || result.Get(1).Int() != 1 || result.Get(3).Int() != 3 {
			t.Fatalf("wrong branch %v", result)
		}
		seen[result.Get(2).Int()] = true
	}
	if len(seen) != workers || prefix.Len() != 1 || prefix.Get(1).Int() != 1 {
		t.Fatal("shared prefix or sibling was modified")
	}
}

func TestConcurrentAppendFromSharedListPreservesEachValue(t *testing.T) {
	const (
		workers = 32
		trials  = 100
	)

	for trial := 0; trial < trials; trial++ {
		shared := NewList([]Value{NewInt(0)}).Append(NewInt(1)).Append(NewInt(2))
		if got, want := cap(shared.sliceList().elements), shared.Len()+1; got < want {
			t.Fatalf("shared list capacity = %d, want at least %d to exercise in-place append", got, want)
		}

		start := make(chan struct{})
		results := make([]Value, workers)
		var wg sync.WaitGroup
		wg.Add(workers)
		for worker := 0; worker < workers; worker++ {
			go func() {
				defer wg.Done()
				<-start
				results[worker] = shared.Append(NewInt(int64(worker + 100)))
			}()
		}

		close(start)
		wg.Wait()

		for worker, result := range results {
			if got, want := result.Len(), shared.Len()+1; got != want {
				t.Fatalf("trial %d worker %d appended list length = %d, want %d", trial, worker, got, want)
			}
			if got, want := result.Get(result.Len()).Int(), int64(worker+100); got != want {
				t.Fatalf("trial %d worker %d appended value = %d, want %d", trial, worker, got, want)
			}
		}
	}
}
