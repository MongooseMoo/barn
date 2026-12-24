package types

import (
	"cmp"
	"hash/maphash"
	"slices"
	"sync/atomic"
)

var mapIndexSeed = maphash.MakeSeed()

// mapIndex is an immutable hash trie. An update copies only the path to its
// leaf; older MOO values can keep sharing every untouched branch safely.
// Leaves hold a collision bucket (normally one entry). Sixteen hash nibbles
// exhaust a uint64, at which point distinct keys share the bucket.
type mapIndex struct {
	children *[16]*mapIndex
	entries  []mapIndexEntry
	// A cloned path starts without the old subtree's equality proofs.
	selfEqual atomic.Uint32
}

// Only branches carry child storage. Keep it in the same allocation as the
// branch header, while leaves avoid sixteen unused, GC-scanned pointers.
type mapIndexBranch struct {
	node     mapIndex
	children [16]*mapIndex
}

func newMapIndexBranch() *mapIndex {
	branch := &mapIndexBranch{}
	branch.node.children = &branch.children
	return &branch.node
}

func cloneMapIndexBranch(n *mapIndex) *mapIndex {
	clone := newMapIndexBranch()
	*clone.children = *n.children
	return clone
}

func mapIndexFinalizable(n *mapIndex) bool {
	if n == nil {
		return false
	}
	for _, e := range n.entries {
		if e.entry.key.MayHoldFinalizable() || e.entry.val.MayHoldFinalizable() {
			return true
		}
	}
	if n.children != nil {
		for _, child := range n.children {
			if mapIndexFinalizable(child) {
				return true
			}
		}
	}
	return false
}

func mapIndexBytes(n *mapIndex) int {
	if n == nil {
		return 0
	}
	size := 0
	for _, e := range n.entries {
		size += cachedValueBytes(e.entry.key) + cachedValueBytes(e.entry.val)
	}
	if n.children != nil {
		for _, child := range n.children {
			size += mapIndexBytes(child)
		}
	}
	return size
}

type mapIndexEntry struct {
	hash  mapHash
	entry indexedMapEntry
}

type indexedMapEntry struct {
	mapEntry
	seq uint64
}

// The bulk constructor packs leaves in small blocks to
// avoid allocating several heap objects per pair. Branches deliberately have
// separate allocations: putting a root in an arena with its descendants could
// keep the entire old trie alive when just one shared descendant survives.
// A retained leaf block contains at most 32 entries and no branch links.
type mapBuildLeaf struct {
	node  mapIndex
	entry [1]mapIndexEntry
}

type mapBuilder struct {
	leaves    []mapBuildLeaf
	blockSize int
}

func (b *mapBuilder) leaf(hash mapHash, entry indexedMapEntry) *mapIndex {
	if len(b.leaves) == 0 {
		b.leaves = make([]mapBuildLeaf, b.blockSize)
	}
	leaf := &b.leaves[0]
	b.leaves = b.leaves[1:]
	return leaf.init(hash, entry)
}

func (leaf *mapBuildLeaf) init(hash mapHash, entry indexedMapEntry) *mapIndex {
	leaf.entry[0] = mapIndexEntry{hash, entry}
	leaf.node.entries = leaf.entry[:]
	return &leaf.node
}

// put mutates only a constructor's unpublished trie and returns the replaced
// entry, if any. Splitting a leaf reuses that leaf instead of copying it.
func (b *mapBuilder) put(root **mapIndex, hash mapHash, entry indexedMapEntry, bits uint64) (indexedMapEntry, bool) {
	for depth := uint(0); ; depth++ {
		n := *root
		if n == nil {
			*root = b.leaf(hash, entry)
			return indexedMapEntry{}, false
		}
		if n.entries != nil {
			for i, existing := range n.entries {
				if existing.hash == hash {
					entry.seq = existing.entry.seq
					n.entries[i].entry = entry
					return existing.entry, true
				}
			}
			if depth == 16 {
				n.entries = append(n.entries, mapIndexEntry{hash, entry})
				return indexedMapEntry{}, false
			}
			branch := newMapIndexBranch()
			oldBits := maphash.Comparable(mapIndexSeed, n.entries[0].hash) >> (depth * 4)
			branch.children[oldBits&15] = n
			*root = branch
			n = branch
		}
		root = &n.children[bits&15]
		bits >>= 4
	}
}

func mapIndexGet(n *mapIndex, hash mapHash, bits uint64) (indexedMapEntry, bool) {
	for n != nil {
		if n.entries != nil {
			return mapIndexLeafGet(n, hash)
		}
		n = n.children[bits&15]
		bits >>= 4
	}
	return indexedMapEntry{}, false
}

// mapIndexLeafGet returns the entry for hash in leaf n's bucket.
func mapIndexLeafGet(n *mapIndex, hash mapHash) (indexedMapEntry, bool) {
	for _, e := range n.entries {
		if e.hash == hash {
			return e.entry, true
		}
	}
	return indexedMapEntry{}, false
}

// original is the published trie at the same path. A batch only copies a
// shared node on first touch. A split rebuilds its branches from entries
// rather than reattaching the old leaf, so no shared node ever changes path.
func mapIndexSet(n *mapIndex, hash mapHash, entry indexedMapEntry, bits uint64, depth uint, original *mapIndex) *mapIndex {
	if n == nil {
		return new(mapBuildLeaf).init(hash, entry)
	}
	if n.entries != nil {
		for i, e := range n.entries {
			if e.hash == hash {
				if n != original {
					n.entries[i].entry = entry
					return n
				}
				if len(n.entries) == 1 {
					return new(mapBuildLeaf).init(hash, entry)
				}
				entries := append([]mapIndexEntry(nil), n.entries...)
				entries[i].entry = entry
				return &mapIndex{entries: entries}
			}
		}
		if depth == 16 {
			entries := make([]mapIndexEntry, len(n.entries)+1)
			copy(entries, n.entries)
			entries[len(n.entries)] = mapIndexEntry{hash, entry}
			return &mapIndex{entries: entries}
		}
		branch := newMapIndexBranch()
		for _, e := range n.entries {
			oldBits := maphash.Comparable(mapIndexSeed, e.hash) >> (depth * 4)
			i := oldBits & 15
			branch.children[i] = mapIndexSet(branch.children[i], e.hash, e.entry, oldBits>>4, depth+1, nil)
		}
		n = branch
		original = nil
	}
	if n == original {
		n = cloneMapIndexBranch(n)
	}
	i := bits & 15
	if original != nil && original.children != nil {
		original = original.children[i]
	} else {
		original = nil
	}
	n.children[i] = mapIndexSet(n.children[i], hash, entry, bits>>4, depth+1, original)
	return n
}

// mapIndexDelete removes a key and returns the stored pair in one descent.
// A batch keeps track of private branch copies so its later deletions can
// edit them without copying any branch shared with the input map.
func mapIndexDelete(n *mapIndex, hash mapHash, bits uint64, removed *mapEntry, owned map[*mapIndex]struct{}) (*mapIndex, bool) {
	if n == nil {
		return nil, false
	}
	if n.entries != nil {
		for i, e := range n.entries {
			if e.hash == hash {
				*removed = e.entry.mapEntry
				if len(n.entries) == 1 {
					return nil, true
				}
				entries := make([]mapIndexEntry, len(n.entries)-1)
				copy(entries[:i], n.entries[:i])
				copy(entries[i:], n.entries[i+1:])
				return &mapIndex{entries: entries}, true
			}
		}
		return n, false
	}
	i := int(bits & 15)
	child, found := mapIndexDelete(n.children[i], hash, bits>>4, removed, owned)
	if !found {
		return n, false
	}
	if child == nil {
		empty := true
		for j, sibling := range n.children {
			if j != i && sibling != nil {
				empty = false
				break
			}
		}
		if empty {
			return nil, true
		}
	}
	if _, private := owned[n]; !private {
		n = cloneMapIndexBranch(n)
		if owned != nil {
			owned[n] = struct{}{}
		}
	}
	n.children[i] = child
	return n, true
}

func appendMapIndexEntries(entries []*indexedMapEntry, n *mapIndex) []*indexedMapEntry {
	if n != nil {
		for i := range n.entries {
			entries = append(entries, &n.entries[i].entry)
		}
		if n.children != nil {
			for _, child := range n.children {
				entries = appendMapIndexEntries(entries, child)
			}
		}
	}
	return entries
}

// insertionEntries returns the pairs in insertion order.
func (m *goMap) insertionEntries() []mapEntry {
	entries := make([]mapEntry, m.count)
	if m.index != nil {
		ordered := m.insertionIndexEntries()
		for i, e := range ordered {
			entries[i] = e.mapEntry
		}
		return entries
	}
	for i := range m.flat {
		entries[i] = m.flat[i].mapEntry
	}
	return entries
}

func (m *goMap) insertionIndexEntries() []*indexedMapEntry {
	ordered := appendMapIndexEntries(make([]*indexedMapEntry, 0, m.count), m.index)
	slices.SortFunc(ordered, func(a, b *indexedMapEntry) int { return cmp.Compare(a.seq, b.seq) })
	return ordered
}
