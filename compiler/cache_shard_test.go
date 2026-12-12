package compiler

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/sourcekey"
)

// sameShardKeys returns n distinct keys that select the same shard.
func sameShardKeys(n int) []sourcekey.Key {
	var cache programCache
	keys := []sourcekey.Key{sourcekey.Of([]string{"return 0;"})}
	target := cache.shardFor(keys[0])
	for i := 1; len(keys) < n; i++ {
		key := sourcekey.Of([]string{fmt.Sprintf("return %d;", i)})
		if cache.shardFor(key) == target {
			keys = append(keys, key)
		}
	}
	return keys
}

// A lookup must not wait on the lock of another key's shard.
func TestProgramCacheShardsDoNotShareALock(t *testing.T) {
	cache := newProgramCache(mooCacheCapacity)
	held := sourcekey.Of([]string{"return 0;"})
	other := held
	for i := 1; cache.shardFor(other) == cache.shardFor(held); i++ {
		if i > 1000 {
			t.Fatal("1000 distinct keys all selected the same shard")
		}
		other = sourcekey.Of([]string{fmt.Sprintf("return %d;", i)})
	}
	shard := cache.shardFor(held)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.get(other)
		_, call, _ := cache.beginCompile(other)
		call.program = &bytecode.Program{}
		cache.endCompile(other, call)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a key in another shard waited on the held shard's lock")
	}
}

func TestProgramCacheHitDoesNotWaitForOwnShardWriter(t *testing.T) {
	cache := newProgramCache(mooCacheCapacity)
	key := sourcekey.Of([]string{"return 7;"})
	call := ownCompilation(t, cache, key)
	program := &bytecode.Program{}
	call.program = program
	cache.endCompile(key, call)

	shard := cache.shardFor(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	done := make(chan *bytecode.Program, 1)
	go func() {
		got, _ := cache.get(key)
		done <- got
	}()
	select {
	case got := <-done:
		if got != program {
			t.Fatal("warm hit returned a different program")
		}
	case <-time.After(time.Second):
		t.Fatal("warm hit waited for the writer lock on its own shard")
	}
}

func TestProgramCacheConcurrentHitsAndEviction(t *testing.T) {
	cache := newProgramCache(2 * cacheShards)
	keys := sameShardKeys(4)
	programs := make([]bytecode.Program, len(keys))
	start := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			<-start
			for range 200 {
				for i, key := range keys {
					if got, ok := cache.get(key); ok && got != &programs[i] {
						t.Error("warm lookups observed the wrong program during eviction")
						return
					}
				}
			}
		})
	}
	close(start)
	for range 100 {
		for i, key := range keys {
			if _, call, owner := cache.beginCompile(key); owner {
				call.program = &programs[i]
				cache.endCompile(key, call)
			}
		}
	}
	readers.Wait()
	shard := cache.shardFor(keys[0])
	if count := cacheShardEntryCount(shard); count != 2 || len(shard.clock) != count {
		t.Fatalf("shard retained %d programs and %d clock entries, want 2", count, len(shard.clock))
	}
}

func BenchmarkProgramCacheChurn(b *testing.B) {
	cache := newProgramCache(16 * cacheShards)
	keys := sameShardKeys(32)
	program := &bytecode.Program{}
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		key := keys[i%len(keys)]
		i++
		_, call, owner := cache.beginCompile(key)
		if !owner {
			b.Fatal("old key was expected to be evicted")
		}
		call.program = program
		cache.endCompile(key, call)
	}
}

// The total capacity is split across the shards and still bounds the cache.
func TestProgramCacheEvictsAtTotalCapacity(t *testing.T) {
	cache := newProgramCache(mooCacheCapacity)
	for i := range 2 * mooCacheCapacity {
		key := sourcekey.Of([]string{fmt.Sprintf("return %d;", i)})
		_, call, _ := cache.beginCompile(key)
		call.program = &bytecode.Program{}
		cache.endCompile(key, call)
	}
	total := 0
	for i := range cache.shards {
		shard := &cache.shards[i]
		count := cacheShardEntryCount(shard)
		if count > mooCacheCapacity/cacheShards || len(shard.clock) != count {
			t.Fatalf("shard %d holds %d entries (clock %d), capacity %d", i, count, len(shard.clock), mooCacheCapacity/cacheShards)
		}
		total += count
	}
	if total != mooCacheCapacity {
		t.Fatalf("cache holds %d entries after %d inserts, want capacity %d", total, 2*mooCacheCapacity, mooCacheCapacity)
	}
}

func cacheShardEntryCount(shard *cacheShard) int {
	count := 0
	shard.entries.Range(func(_, _ any) bool {
		count++
		return true
	})
	return count
}
