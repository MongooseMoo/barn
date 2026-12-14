package types

import (
	"hash/maphash"
	"strings"
	"sync"
)

// MaxInternBytes is the largest string for which InternStr owns its backing bytes.
const MaxInternBytes = 64

type stringInternShard struct {
	mu    sync.Mutex
	slots [256]string
}

var shortStrings = struct {
	seed   maphash.Seed
	shards [64]stringInternShard
}{seed: maphash.MakeSeed()}

// InternStr creates a string Value using a bounded pool of exact short strings.
// It is for repetitive producers, not general string construction. The pool
// owns at most 16,384 short strings and at most 64 text bytes per entry;
// replacing a slot never changes a Value already returned. Empty and longer
// strings use NewStr. Sharing and eviction are not observable MOO behavior.
func InternStr(s string) Value {
	if len(s) == 0 || len(s) > MaxInternBytes {
		return NewStr(s)
	}
	h := maphash.String(shortStrings.seed, s)
	shard := &shortStrings.shards[h&63]
	index := (h >> 6) & 255
	shard.mu.Lock()
	defer shard.mu.Unlock()
	text := shard.slots[index]
	if text != s {
		// A short substring must not keep its much larger input allocation.
		text = strings.Clone(s)
		shard.slots[index] = text
	}
	return NewStr(text)
}
