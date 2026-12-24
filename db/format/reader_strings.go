package format

import (
	"hash/maphash"
	"sync"

	"github.com/MongooseMoo/barn/types"
)

// loadedStringPool holds one string value per distinct content read during a
// load, so equal strings in the file share one value. The goroutines parsing a
// file share a pool; each content belongs to one shard.
type loadedStringPool struct {
	seed   maphash.Seed
	shards [64]struct {
		mu     sync.Mutex
		values map[string]types.Value
	}
}

func newLoadedStringPool() *loadedStringPool {
	return &loadedStringPool{seed: maphash.MakeSeed()}
}

// value returns the string value for text, reusing the value made for an
// earlier equal string. It copies text only the first time.
func (pool *loadedStringPool) value(text []byte) types.Value {
	shard := &pool.shards[maphash.Bytes(pool.seed, text)%uint64(len(pool.shards))]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if value, ok := shard.values[string(text)]; ok {
		return value
	}
	content := string(text)
	value := types.NewStr(content)
	if shard.values == nil {
		shard.values = make(map[string]types.Value)
	}
	shard.values[content] = value
	return value
}

// distinct returns how many different strings the pool holds.
func (pool *loadedStringPool) distinct() int {
	count := 0
	for i := range pool.shards {
		shard := &pool.shards[i]
		shard.mu.Lock()
		count += len(shard.values)
		shard.mu.Unlock()
	}
	return count
}
