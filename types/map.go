package types

import (
	"bytes"
	"cmp"
	"fmt"
	"hash/maphash"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

// mapEntry stores a key-value pair.
type mapEntry struct {
	key Value
	val Value
}

// mapHash is the internal, comparable representation of a MOO map key. The
// identity field stores WAIF identity directly, without exposing or formatting
// the underlying pointer.
type mapHash struct {
	typeCode TypeCode
	scalar   uint64
	text     string
	identity WaifIdentity
}

// mapFlatLimit is the largest map kept in flat form. Most MOO maps are small
// records; a scan of this many keys costs about what one hash-trie lookup
// does, and a flat entry is a fifth the size of an indexed one.
const mapFlatLimit = 16

// goMap is the heap payload behind a TYPE_MAP Value. It has two forms.
//
// Flat (index == nil): the pairs sit in 'flat' in insertion order. With at
// most mapFlatLimit pairs lookup is a scan. NewMap also builds a larger map
// flat, with 'bulk' giving the pairs' positions in key-hash order for a binary
// search: a map that is loaded or built whole and only read never pays for
// the index.
//
// Indexed (index != nil): keys use a typed, comparable hash into 'index' and
// insertion order is tracked by each entry's sequence. A flat map becomes indexed when a set
// would take it past mapFlatLimit, and a bulk map on its first set or delete;
// an indexed map never goes back, except that deleting its last pair leaves
// the empty flat form.
type goMap struct {
	flat     []flatEntry
	bulk     *bulkIndex
	nextSeq  uint64
	index    *mapIndex
	count    int
	rootOnce sync.Once
	// equalityProof caches the ordered-key check and can rule out equality
	// for indexed maps with ordinary string keys and integer values.
	equalityProof atomic.Uint32
	root          *toastLookupNode
	// finalizable caches whether any key or value (transitively) is an
	// anonymous object or WAIF; see finalizableUnknown/None/Maybe.
	finalizable         int8 // immutable constructor-supplied proof
	finalizableResolved atomic.Int32
	// byteSize caches ValueBytes(map) (always > 0 when known; 0 = not
	// computed). set/delete derive the new map's size from the old one, so
	// the per-write quota check is O(1) instead of a walk of every pair —
	// and never through the ordered lookup tree, which a size sum does not
	// need. Never written after the map is shared.
	byteSize int
}

// mapBytes returns the Toast-equivalent byte size of the map, from the cache
// when set/delete/NewMap computed it, else by summing the pairs in hash order.
func (m *goMap) mapBytes() int {
	if m.byteSize > 0 {
		return m.byteSize
	}
	size := listVarOverhead + mapIndexBytes(m.index)
	for _, e := range m.flat {
		size += ValueBytes(e.key) + ValueBytes(e.val)
	}
	return size
}

// MapKeysEqual reports whether a and b address the same map entry, under the
// same rule a map lookup uses (strings compare without ASCII case).
func MapKeysEqual(a, b Value) bool { return mapKeyMatches(a, b) }

// SameMapValue reports whether a and b are the same map payload, not merely
// equal ones. Maps are immutable, so the same payload means the same contents.
func SameMapValue(a, b Value) bool {
	return a.Type() == TYPE_MAP && b.Type() == TYPE_MAP && a.ref == b.ref
}

// mapKeyMatches reports whether a and b are the same map key: exactly when
// keyHash(a) == keyHash(b), without building either hash.
func mapKeyMatches(a, b Value) bool {
	if a.Type() != b.Type() {
		return false
	}
	switch a.Type() {
	case TYPE_INT:
		return a.Int() == b.Int()
	case TYPE_OBJ:
		return a.Obj() == b.Obj()
	case TYPE_ANON, TYPE_ERR, TYPE_BOOL:
		return specialMapKeyScalar(a) == specialMapKeyScalar(b)
	case TYPE_STR:
		return equalFoldedASCII(a.Str(), b.Str())
	case TYPE_FLOAT:
		fa, fb := a.Float(), b.Float()
		if fa == 0 {
			fa = 0
		}
		if fb == 0 {
			fb = 0
		}
		return math.Float64bits(fa) == math.Float64bits(fb)
	case TYPE_WAIF:
		return a.WaifIdentity() == b.WaifIdentity()
	default:
		return a.String() == b.String()
	}
}

func specialMapKeyScalar(v Value) uint64 {
	// Persisted maps can contain unknown error codes. These all used the
	// same E_UNKNOWN map key before scalar hashing.
	if v.Type() == TYPE_ERR && v.n > uint64(E_INTRPT) {
		return uint64(E_INTRPT) + 1
	}
	return v.n
}

// flatEntry is one pair of a flat map with its key's flatKeyHash, so a scan
// compares integers and looks at a key only when its hash matches.
type flatEntry struct {
	hash uint64
	mapEntry
}

// Each small update owns a new header and entry array. Keeping both in one
// typed allocation halves their object count without sharing mutable storage.
// Exact-sized arrays avoid retaining unused entries in long-lived values.
type flatMapEntries interface {
	[1]flatEntry | [2]flatEntry | [3]flatEntry | [4]flatEntry |
		[5]flatEntry | [6]flatEntry | [7]flatEntry | [8]flatEntry |
		[9]flatEntry | [10]flatEntry | [11]flatEntry | [12]flatEntry |
		[13]flatEntry | [14]flatEntry | [15]flatEntry | [16]flatEntry
}

func allocateFlatMap[E flatMapEntries]() *goMap {
	storage := new(struct {
		header  goMap
		entries E
	})
	storage.header.flat = unsafe.Slice(&storage.entries[0], len(storage.entries))
	storage.header.count = len(storage.entries)
	return &storage.header
}

func newFlatMap(size int) *goMap {
	switch size {
	case 1:
		return allocateFlatMap[[1]flatEntry]()
	case 2:
		return allocateFlatMap[[2]flatEntry]()
	case 3:
		return allocateFlatMap[[3]flatEntry]()
	case 4:
		return allocateFlatMap[[4]flatEntry]()
	case 5:
		return allocateFlatMap[[5]flatEntry]()
	case 6:
		return allocateFlatMap[[6]flatEntry]()
	case 7:
		return allocateFlatMap[[7]flatEntry]()
	case 8:
		return allocateFlatMap[[8]flatEntry]()
	case 9:
		return allocateFlatMap[[9]flatEntry]()
	case 10:
		return allocateFlatMap[[10]flatEntry]()
	case 11:
		return allocateFlatMap[[11]flatEntry]()
	case 12:
		return allocateFlatMap[[12]flatEntry]()
	case 13:
		return allocateFlatMap[[13]flatEntry]()
	case 14:
		return allocateFlatMap[[14]flatEntry]()
	case 15:
		return allocateFlatMap[[15]flatEntry]()
	case 16:
		return allocateFlatMap[[16]flatEntry]()
	default:
		panic("flat map allocation outside 1..16 entries")
	}
}

func newFlatEntry(k, v Value) flatEntry {
	return flatEntry{hash: flatKeyHash(k), mapEntry: mapEntry{key: k, val: v}}
}

// flatKeyHash hashes a map key so that keys which mapKeyMatches treats as the
// same key hash alike. It does not allocate for the common key types.
func flatKeyHash(v Value) uint64 {
	const (
		offset = 14695981039346656037
		prime  = 1099511628211
		mix    = 0x9E3779B97F4A7C15
	)
	var h uint64
	switch v.Type() {
	case TYPE_INT:
		h = uint64(v.Int()) * mix
	case TYPE_OBJ:
		h = uint64(v.Obj()) * mix
	case TYPE_ANON, TYPE_ERR, TYPE_BOOL:
		h = specialMapKeyScalar(v) * mix
	case TYPE_STR:
		s := v.Str()
		h = offset
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			h = (h ^ uint64(c)) * prime
		}
	case TYPE_FLOAT:
		f := v.Float()
		if f == 0 {
			f = 0
		}
		h = math.Float64bits(f) * mix
	case TYPE_WAIF:
		identity := v.WaifIdentity()
		h = offset
		for _, c := range identity.swiss {
			h = (h ^ uint64(c)) * prime
		}
	default:
		s := v.String()
		h = offset
		for i := 0; i < len(s); i++ {
			h = (h ^ uint64(s[i])) * prime
		}
	}
	return h ^ uint64(v.Type())*mix
}

// bulkIndex lists the positions of a large flat map's pairs in ascending
// order of key hash.
type bulkIndex struct {
	sorted []uint32
	// indexed caches the map's indexed form once a write has needed it, so
	// that code which keeps deriving maps from one bulk map converts it once.
	indexed atomic.Pointer[goMap]
}

// newBulkIndex sorts the positions of flat by key hash. It reports false when
// two pairs have the same key, which the flat form cannot hold.
func newBulkIndex(flat []flatEntry) (*bulkIndex, bool) {
	sorted := make([]uint32, len(flat))
	for i := range sorted {
		sorted[i] = uint32(i)
	}
	slices.SortFunc(sorted, func(a, b uint32) int {
		return cmp.Compare(flat[a].hash, flat[b].hash)
	})
	for i := 1; i < len(sorted); i++ {
		for j := i - 1; j >= 0 && flat[sorted[j]].hash == flat[sorted[i]].hash; j-- {
			if mapKeyMatches(flat[sorted[j]].key, flat[sorted[i]].key) {
				return nil, false
			}
		}
	}
	return &bulkIndex{sorted: sorted}, true
}

// find returns the position in flat of key k with hash, or -1.
func (b *bulkIndex) find(flat []flatEntry, k Value, hash uint64) int {
	lo, hi := 0, len(b.sorted)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if flat[b.sorted[mid]].hash < hash {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	for ; lo < len(b.sorted); lo++ {
		at := b.sorted[lo]
		if flat[at].hash != hash {
			break
		}
		if mapKeyMatches(flat[at].key, k) {
			return int(at)
		}
	}
	return -1
}

// flatFind returns the position of key k in a flat map, or -1.
func (m *goMap) flatFind(k Value) int {
	if len(m.flat) == 0 {
		return -1
	}
	return m.flatFindHash(k, flatKeyHash(k))
}

// flatFindHash is flatFind for a key whose flatKeyHash is already known.
func (m *goMap) flatFindHash(k Value, hash uint64) int {
	if m.bulk != nil {
		return m.bulk.find(m.flat, k, hash)
	}
	for i := range m.flat {
		if m.flat[i].hash == hash && mapKeyMatches(m.flat[i].key, k) {
			return i
		}
	}
	return -1
}

// indexed returns the indexed form of a flat map, for a set that takes it past
// mapFlatLimit.
func (m *goMap) indexed() *goMap {
	if m.bulk != nil {
		if p := m.bulk.indexed.Load(); p != nil {
			return p
		}
		// Racing writers may each build it; the forms are equal and either
		// may be kept.
		p := m.buildIndexed(nil)
		m.bulk.indexed.Store(p)
		return p
	}
	return m.buildIndexed(nil)
}

// added, when non-nil, is a missing key that triggers promotion. Build its
// final map privately instead of immediately path-copying the new trie.
func (m *goMap) buildIndexed(added *mapEntry) *goMap {
	p := &goMap{count: m.count, finalizable: m.finalizableState(), byteSize: m.mapBytes()}
	if added != nil {
		p.count++
		p.byteSize += ValueBytes(added.key) + ValueBytes(added.val)
		p.finalizable = finalizableAfterAdd(finalizableAfterAdd(p.finalizable, added.key), added.val)
	}
	builder := mapBuilder{blockSize: min(32, p.count)}
	for i := 0; i < p.count; i++ {
		var entry mapEntry
		if i < len(m.flat) {
			entry = m.flat[i].mapEntry
		} else {
			entry = *added
		}
		hash := keyHash(entry.key)
		builder.put(&p.index, hash, indexedMapEntry{mapEntry: entry, seq: uint64(i)}, maphash.Comparable(mapIndexSeed, hash))
	}
	p.nextSeq = uint64(p.count)
	return p
}

// finalizableState returns the cached tri-state, resolving finalizableUnknown
// with an immutable scan. Derived maps (set/delete) start from this resolved state
// so a clean proof propagates along a chain of updates; see
// (*sliceList).finalizableState for why the raw field is not enough.
func (m *goMap) finalizableState() int8 {
	if m.finalizable != finalizableUnknown {
		return m.finalizable
	}
	if state := m.finalizableResolved.Load(); state != int32(finalizableUnknown) {
		return int8(state)
	}
	state := finalizableNone
	if mapIndexFinalizable(m.index) {
		state = finalizableMaybe
	}
	for _, e := range m.flat {
		if e.key.MayHoldFinalizable() || e.val.MayHoldFinalizable() {
			state = finalizableMaybe
			break
		}
	}
	// As with lists, concurrent cold readers may duplicate this immutable
	// scan and publish the same result. No reader mutates the constructor proof.
	m.finalizableResolved.Store(int32(state))
	return state
}

func (m *goMap) mayHoldFinalizable() bool {
	return m.finalizableState() == finalizableMaybe
}

type toastLookupNode struct {
	entry             mapEntry
	red               bool
	nonASCIIStringKey bool
	size              int
	link              [2]*toastLookupNode
}

func (n *toastLookupNode) subtreeSize() int {
	if n == nil {
		return 0
	}
	return n.size
}

func (n *toastLookupNode) countSubtree() int {
	if n == nil {
		return 0
	}
	n.size = 1 + n.link[0].countSubtree() + n.link[1].countSubtree()
	n.nonASCIIStringKey = n.entry.key.Type() == TYPE_STR && containsNonASCII(n.entry.key.Str())
	for _, child := range n.link {
		n.nonASCIIStringKey = n.nonASCIIStringKey || (child != nil && child.nonASCIIStringKey)
	}
	return n.size
}

func containsNonASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// toastTypeOrdinal returns Toast's RUNTIME type value for cross-type map key
// comparison (structures.h var_type: pointer-carrying types have
// TYPE_COMPLEX_FLAG 0x80 OR'd in, floats and bools do not). Barn's own tag
// ordinals differ (STR=2 sorts before ERR/FLOAT here but after in Toast), so
// the tree comparator must translate.
func toastTypeOrdinal(t TypeCode) int {
	switch t {
	case TYPE_INT:
		return 0
	case TYPE_OBJ:
		return 1
	case TYPE_ERR:
		return 3
	case TYPE_FLOAT:
		return 9
	case TYPE_BOOL:
		return 14
	case TYPE_STR:
		return 2 | 0x80
	case TYPE_LIST:
		return 4 | 0x80
	case TYPE_MAP:
		return 10 | 0x80
	case TYPE_ANON:
		return 12 | 0x80
	case TYPE_WAIF:
		return 13 | 0x80
	default:
		return int(t)
	}
}

// boolOrdinal ranks false before true, as Toast's compare() does.
func boolOrdinal(b bool) int {
	if b {
		return 1
	}
	return 0
}

func toastMapCompare(a, b Value, caseSensitive bool) int {
	if a.Type() != b.Type() {
		return toastTypeOrdinal(a.Type()) - toastTypeOrdinal(b.Type())
	}
	switch a.Type() {
	case TYPE_INT:
		return cmp.Compare(a.Int(), b.Int())
	case TYPE_OBJ:
		return cmp.Compare(a.Obj(), b.Obj())
	case TYPE_ERR:
		return int(a.ErrCode()) - int(b.ErrCode())
	case TYPE_STR:
		if caseSensitive {
			return strings.Compare(a.Str(), b.Str())
		}
		return compareFoldedASCII(a.Str(), b.Str())
	case TYPE_FLOAT:
		if a.Float() < b.Float() {
			return -1
		} else if a.Float() > b.Float() {
			return 1
		}
		return 0
	// Toast 2.8 (c0966e5) orders waifs and anonymous objects by address and
	// bools as false < true. Barn has no stable addresses; a waif's identity
	// token and an anonymous object's id are fixed for the value's lifetime,
	// so they give the same kind of arbitrary but total order.
	case TYPE_WAIF:
		ai, bi := a.WaifIdentity(), b.WaifIdentity()
		return bytes.Compare(ai.swiss[:], bi.swiss[:])
	case TYPE_ANON:
		return cmp.Compare(a.ID(), b.ID())
	case TYPE_BOOL:
		return boolOrdinal(a.Bool()) - boolOrdinal(b.Bool())
	default:
		return 0
	}
}

func toastLookupRotate(root *toastLookupNode, dir int) *toastLookupNode {
	save := root.link[1-dir]
	root.link[1-dir] = save.link[dir]
	save.link[dir] = root
	root.red = true
	save.red = false
	return save
}

func toastLookupDoubleRotate(root *toastLookupNode, dir int) *toastLookupNode {
	root.link[1-dir] = toastLookupRotate(root.link[1-dir], 1-dir)
	return toastLookupRotate(root, dir)
}

func toastLookupInsert(root *toastLookupNode, entry mapEntry) *toastLookupNode {
	if root == nil {
		return &toastLookupNode{entry: entry}
	}

	head := &toastLookupNode{}
	var grandparent, parent *toastLookupNode
	greatGrandparent := head
	direction, lastDirection := 0, 0
	head.link[1] = root
	current := root

	for {
		if current == nil {
			current = &toastLookupNode{entry: entry, red: true}
			parent.link[direction] = current
		} else if current.link[0] != nil && current.link[0].red && current.link[1] != nil && current.link[1].red {
			current.red = true
			current.link[0].red = false
			current.link[1].red = false
		}

		if current.red && parent != nil && parent.red {
			directionFromGreat := 0
			if greatGrandparent.link[1] == grandparent {
				directionFromGreat = 1
			}
			if current == parent.link[lastDirection] {
				greatGrandparent.link[directionFromGreat] = toastLookupRotate(grandparent, 1-lastDirection)
			} else {
				greatGrandparent.link[directionFromGreat] = toastLookupDoubleRotate(grandparent, 1-lastDirection)
			}
		}

		comparison := toastMapCompare(current.entry.key, entry.key, false)
		if comparison == 0 {
			break
		}

		lastDirection = direction
		if comparison < 0 {
			direction = 1
		} else {
			direction = 0
		}
		if grandparent != nil {
			greatGrandparent = grandparent
		}
		grandparent, parent = parent, current
		current = current.link[direction]
	}

	root = head.link[1]
	root.red = false
	return root
}

// keyHash converts a value to a comparable typed key for the Go map.
//
// LANDMINE: the old representation namespaced keys with %T (the Go dynamic
// type), which kept int 1, float 1.0 and str "1" distinct. With a single struct
// type %T is constant for every value, so it must namespace by v.Type() (the
// numeric tag) instead. MOO strings hash case-insensitively.
func keyHash(v Value) mapHash {
	if v.Type() == TYPE_INT {
		return mapHash{typeCode: v.Type(), scalar: uint64(v.Int())}
	}
	if v.Type() == TYPE_OBJ {
		return mapHash{typeCode: v.Type(), scalar: uint64(v.Obj())}
	}
	if v.Type() == TYPE_STR {
		return mapHash{typeCode: v.Type(), text: foldASCII(v.Str())}
	}
	if v.Type() == TYPE_FLOAT {
		f := v.Float()
		if f == 0 {
			f = 0
		}
		return mapHash{typeCode: v.Type(), scalar: math.Float64bits(f)}
	}
	if v.Type() == TYPE_WAIF {
		return mapHash{typeCode: v.Type(), identity: v.WaifIdentity()}
	}
	switch v.Type() {
	case TYPE_ANON, TYPE_ERR, TYPE_BOOL:
		return mapHash{typeCode: v.Type(), scalar: specialMapKeyScalar(v)}
	}
	return mapHash{typeCode: v.Type(), text: v.String()}
}

func (m *goMap) Len() int {
	return m.count
}

func (m *goMap) toastRoot() *toastLookupNode {
	m.rootOnce.Do(func() {
		for _, entry := range m.insertionEntries() {
			m.root = toastLookupInsert(m.root, entry)
		}
		m.root.countSubtree()
	})
	return m.root
}

// get returns the value for a key, or (None, false) if absent.
func (m *goMap) get(k Value) (Value, bool) {
	if m.index == nil {
		if i := m.flatFind(k); i >= 0 {
			return m.flat[i].val, true
		}
		return None, false
	}
	hash := keyHash(k)
	if e, ok := mapIndexGet(m.index, hash, maphash.Comparable(mapIndexSeed, hash)); ok {
		return e.val, true
	}
	return None, false
}

func (m *goMap) set(k, v Value) *goMap {
	if m.index == nil {
		if m.bulk != nil {
			return m.indexed().set(k, v)
		}
		i := m.flatFind(k)
		if i < 0 && len(m.flat) >= mapFlatLimit {
			return m.buildIndexed(&mapEntry{key: k, val: v})
		}
		fin := finalizableAfterAdd(finalizableAfterAdd(finalizableAfterRemove(m.finalizableState()), k), v)
		bytes := m.mapBytes() + ValueBytes(k) + ValueBytes(v)
		size := len(m.flat)
		var hash uint64
		if i >= 0 {
			bytes -= ValueBytes(m.flat[i].key) + ValueBytes(m.flat[i].val)
			hash = m.flat[i].hash
		} else {
			size++
			i = len(m.flat)
			hash = flatKeyHash(k)
		}
		result := newFlatMap(size)
		copy(result.flat, m.flat)
		result.flat[i] = flatEntry{hash: hash, mapEntry: mapEntry{key: k, val: v}}
		result.finalizable, result.byteSize = fin, bytes
		return result
	}
	hash := keyHash(k)
	bits := maphash.Comparable(mapIndexSeed, hash)
	old, exists := mapIndexGet(m.index, hash, bits)
	seq, nextSeq, count := old.seq, m.nextSeq, m.count
	if !exists {
		seq = nextSeq
		nextSeq++
		count++
	}

	fin := finalizableAfterAdd(finalizableAfterAdd(finalizableAfterRemove(m.finalizableState()), k), v)
	bytes := m.mapBytes() + ValueBytes(k) + ValueBytes(v)
	if exists {
		bytes -= ValueBytes(old.key) + ValueBytes(old.val)
	}
	entry := indexedMapEntry{mapEntry: mapEntry{key: k, val: v}, seq: seq}
	return &goMap{nextSeq: nextSeq, index: mapIndexSet(m.index, hash, entry, bits, 0, true), count: count, finalizable: fin, byteSize: bytes}
}

func (m *goMap) delete(k Value) *goMap {
	if m.index == nil {
		i := m.flatFind(k)
		if i < 0 {
			return m
		}
		if m.bulk != nil {
			return m.indexed().delete(k)
		}
		var flat []flatEntry
		if len(m.flat) > 1 {
			flat = make([]flatEntry, 0, len(m.flat)-1)
			flat = append(flat, m.flat[:i]...)
			flat = append(flat, m.flat[i+1:]...)
		}
		bytes := m.mapBytes() - ValueBytes(m.flat[i].key) - ValueBytes(m.flat[i].val)
		return &goMap{flat: flat, count: len(flat), finalizable: finalizableAfterRemove(m.finalizableState()), byteSize: bytes}
	}
	hash := keyHash(k)
	bits := maphash.Comparable(mapIndexSeed, hash)
	old, exists := mapIndexGet(m.index, hash, bits)
	if !exists {
		return m
	}

	bytes := m.mapBytes() - ValueBytes(old.key) - ValueBytes(old.val)
	return &goMap{nextSeq: m.nextSeq, index: mapIndexDelete(m.index, hash, bits), count: m.count - 1, finalizable: finalizableAfterRemove(m.finalizableState()), byteSize: bytes}
}

func (m *goMap) keys() []Value {
	keys := make([]Value, 0, m.count)
	var visit func(*toastLookupNode)
	visit = func(node *toastLookupNode) {
		if node == nil {
			return
		}
		visit(node.link[0])
		keys = append(keys, node.entry.key)
		visit(node.link[1])
	}
	visit(m.toastRoot())
	return keys
}

func (m *goMap) pairsList() [][2]Value {
	pairs := make([][2]Value, 0, m.count)
	var visit func(*toastLookupNode)
	visit = func(node *toastLookupNode) {
		if node == nil {
			return
		}
		visit(node.link[0])
		pairs = append(pairs, [2]Value{node.entry.key, node.entry.val})
		visit(node.link[1])
	}
	visit(m.toastRoot())
	return pairs
}

// equal is MOO map ==. The common case can pair entries by map key without
// building either lookup tree.
func (m *goMap) equal(other *goMap) bool {
	return m.entriesEqual(other, matchEqualMapEntries, equalOrderedMapPairs)
}

func matchEqualMapEntries(key, val, otherKey, otherVal Value, found bool) (equal, ordered bool) {
	return found && key.Equal(otherKey) && val.Equal(otherVal), false
}

func equalOrderedMapPairs(left, right [][2]Value) bool {
	for i, entry := range left {
		if !entry[0].Equal(right[i][0]) || !entry[1].Equal(right[i][1]) {
			return false
		}
	}
	return true
}

// MapEntriesEqual compares two maps by pairing keys. match can request an
// ordered comparison when it recognizes another possible match. equalOrdered
// receives two equal-length pair lists in lookup-tree order. Either map can
// supply the first key and value passed to match. The comparison may reject
// unequal ordinary string-keyed integer maps without calling either function.
func MapEntriesEqual(a, b Value, match func(key, val, otherKey, otherVal Value, found bool) (equal, ordered bool), equalOrdered func(left, right [][2]Value) bool) bool {
	return a.goMap().entriesEqual(b.goMap(), match, equalOrdered)
}

func (m *goMap) entriesEqual(other *goMap, match func(key, val, otherKey, otherVal Value, found bool) (equal, ordered bool), equalOrdered func(left, right [][2]Value) bool) bool {
	if m.count != other.count {
		return false
	}
	if m.index != nil && other.index != nil {
		left, right := m.equalityProof.Load(), other.equalityProof.Load()
		if left >= firstMapFingerprint && right >= firstMapFingerprint && left != right {
			return false
		}
	}
	var ordered, stringMismatch bool
	if m.allMatched(other, func(key, val, otherKey, otherVal Value, found bool) bool {
		if mapStringKeyNeedsOrder(key) {
			ordered = true
			return false
		}
		var equal bool
		equal, ordered = match(key, val, otherKey, otherVal, found)
		stringMismatch = !equal && key.Type() == TYPE_STR
		return equal
	}) {
		return true
	}
	// A plain string key can have a Unicode or escaped counterpart, and the
	// tree may hide an ASCII key behind an earlier Unicode key that folds alike.
	if stringMismatch {
		ordered = ordered || m.stringMismatchProof() == mapOrderedKeys || other.stringMismatchProof() == mapOrderedKeys
	}
	if !ordered {
		return false
	}
	left, right := m.pairsList(), other.pairsList()
	if len(left) != len(right) {
		return false
	}
	if len(left) != m.count {
		isNaNKey := func(key Value) bool { return key.Type() == TYPE_FLOAT && key.IsNaN() }
		if m.hasKey(isNaNKey) || other.hasKey(isNaNKey) {
			return false
		}
	}
	return equalOrdered(left, right)
}

const (
	mapEqualityUnchecked uint32 = iota
	mapOrderedKeys
	mapNoFingerprint
	firstMapFingerprint
)

// stringMismatchProof checks whether the ordered key representation could
// change the answer to a string-key mismatch. While visiting indexed keys,
// also fingerprint ordinary string-to-integer maps, whose equal contents
// have the same unordered fingerprint under both equality operators.
func (m *goMap) stringMismatchProof() uint32 {
	if m.index == nil {
		if m.hasKey(mapStringKeyNeedsOrder) {
			return mapOrderedKeys
		}
		return mapNoFingerprint
	}
	if proof := m.equalityProof.Load(); proof != mapEqualityUnchecked {
		return proof
	}
	var fingerprint uint32
	fingerprintable := true
	plain := indexSelfMatched(m.index, func(key, value, _, _ Value, _ bool) bool {
		if mapStringKeyNeedsOrder(key) {
			return false
		}
		if fingerprintable {
			fingerprintable = key.Type() == TYPE_STR && value.Type() == TYPE_INT
			if fingerprintable {
				pair := [2]uint64{flatKeyHash(key), uint64(value.Int())}
				fingerprint ^= uint32(maphash.Comparable(mapIndexSeed, pair))
			}
		}
		return true
	})
	var proof uint32
	switch {
	case !plain:
		proof = mapOrderedKeys
	case !fingerprintable:
		proof = mapNoFingerprint
	default:
		proof = fingerprint
		if proof < firstMapFingerprint {
			proof += firstMapFingerprint
		}
	}
	m.equalityProof.Store(proof)
	return proof
}

// Map lookup folds only ASCII. Ordered keys can also fold Unicode, and == can
// match a binary escape to its control byte.
func mapStringKeyNeedsOrder(key Value) bool {
	if key.Type() != TYPE_STR {
		return false
	}
	s := key.Str()
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 || s[i] == '~' {
			return true
		}
	}
	return false
}

func (m *goMap) hasKey(predicate func(Value) bool) bool {
	if m.index != nil {
		return !indexSelfMatched(m.index, func(key, _, _, _ Value, _ bool) bool { return !predicate(key) })
	}
	for _, entry := range m.flat {
		if predicate(entry.key) {
			return true
		}
	}
	return false
}

func (m *goMap) allMatched(other *goMap, visit func(key, val, otherKey, otherVal Value, found bool) bool) bool {
	// Walk an indexed map when there is one: its entries carry the keyHash a
	// lookup in another indexed map needs, and a flat lookup needs only
	// flatKeyHash, which does not allocate.
	if m.index == nil && other.index != nil {
		m, other = other, m
	}
	if m.index != nil {
		if other.index != nil {
			return indexPairMatched(m.index, other.index, 0, visit)
		}
		return other.indexMatched(m.index, visit)
	}
	for i := range m.flat {
		e := &m.flat[i]
		j := i
		// Maps built from the same pairs in the same order line up.
		if j >= len(other.flat) || other.flat[j].hash != e.hash || !mapKeyMatches(other.flat[j].key, e.key) {
			j = other.flatFindHash(e.key, e.hash)
		}
		if j < 0 {
			if !visit(e.key, e.val, None, None, false) {
				return false
			}
			continue
		}
		o := &other.flat[j]
		if !visit(e.key, e.val, o.key, o.val, true) {
			return false
		}
	}
	return true
}

// indexPairMatched applies allMatched's visit to every entry under n, paired
// with its match under o, the node at the same depth and trie position in the
// other map's index. Both tries place a key by the same hash bits, so the walk
// descends them together and never hashes a key; a subtree the two maps share
// pairs each entry with itself.
func indexPairMatched(n, o *mapIndex, depth uint, visit func(key, val, otherKey, otherVal Value, found bool) bool) bool {
	switch {
	case n == nil:
		return true
	case n == o:
		return indexSelfMatched(n, visit)
	case n.entries != nil:
		for i := range n.entries {
			e := &n.entries[i]
			var match indexedMapEntry
			found := false
			switch {
			case o == nil:
			case o.entries != nil:
				match, found = mapIndexLeafGet(o, e.hash)
			default:
				match, found = mapIndexGet(o, e.hash, maphash.Comparable(mapIndexSeed, e.hash)>>(4*depth))
			}
			if !visit(e.entry.key, e.entry.val, match.key, match.val, found) {
				return false
			}
		}
		return true
	case o == nil || o.entries != nil:
		// n's keys below here would all sit in o's single leaf, if anywhere.
		for _, child := range n.children {
			if !indexPairMatched(child, o, depth+1, visit) {
				return false
			}
		}
		return true
	default:
		for i, child := range n.children {
			if !indexPairMatched(child, o.children[i], depth+1, visit) {
				return false
			}
		}
		return true
	}
}

func indexSelfMatched(n *mapIndex, visit func(key, val, otherKey, otherVal Value, found bool) bool) bool {
	if n == nil {
		return true
	}
	for i := range n.entries {
		e := &n.entries[i].entry
		if !visit(e.key, e.val, e.key, e.val, true) {
			return false
		}
	}
	if n.children != nil {
		for _, child := range n.children {
			if !indexSelfMatched(child, visit) {
				return false
			}
		}
	}
	return true
}

// indexMatched applies allMatched's visit to every entry under n, a node of
// another map's index, paired with m's entry for the same key.
func (m *goMap) indexMatched(n *mapIndex, visit func(key, val, otherKey, otherVal Value, found bool) bool) bool {
	if n == nil {
		return true
	}
	for i := range n.entries {
		e := &n.entries[i]
		var match mapEntry
		found := false
		if m.index != nil {
			var o indexedMapEntry
			o, found = mapIndexGet(m.index, e.hash, maphash.Comparable(mapIndexSeed, e.hash))
			match = o.mapEntry
		} else if j := m.flatFind(e.entry.key); j >= 0 {
			match, found = m.flat[j].mapEntry, true
		}
		if !visit(e.entry.key, e.entry.val, match.key, match.val, found) {
			return false
		}
	}
	if n.children != nil {
		for _, child := range n.children {
			if !m.indexMatched(child, visit) {
				return false
			}
		}
	}
	return true
}

// literal returns the MOO literal representation in tree-traversal order —
// Toast's unparse walks the rbtree with no separate sort.
func (m *goMap) literal() string {
	pairs := m.pairsList()
	if len(pairs) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, fmt.Sprintf("%s -> %s", p[0].String(), p[1].String()))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// mapValue boxes a goMap into a Value.
func mapValue(m *goMap) Value {
	return Value{tag: TYPE_MAP, ref: unsafe.Pointer(m)}
}

// emptyMap is the payload of every map NewEmptyMap and NewMap build with no
// pairs. A map is immutable once built; the only lazily written state is the
// lookup tree, which is resolved here so readers of the shared payload never
// write to it, and finalizableResolved, which a known finalizable never reads.
var emptyMap = func() *goMap {
	m := &goMap{finalizable: finalizableNone, byteSize: listVarOverhead}
	m.toastRoot()
	return m
}()

// newMapFusesSize reports, for each flat map size, whether NewMap stores the
// header and entries in one allocation. The allocator rounds each object up
// to a size class, and its malloc-header threshold and our struct sizes depend
// on pointer width. At the sizes marked false one fused object takes more bytes
// than a header plus a separate entry array. Loaded databases hold hundreds of
// thousands of these maps, so NewMap keeps whichever layout is smaller.
// TestNewMapLayoutIsTheSmaller measures both layouts at every size.
var newMapFusesSize = func() [mapFlatLimit + 1]bool {
	if unsafe.Sizeof(uintptr(0)) == 4 {
		return [mapFlatLimit + 1]bool{
			1: true, 3: true, 4: true, 6: true, 7: true, 8: true, 9: true,
			10: true, 11: true, 12: true, 13: true, 14: true, 15: true, 16: true,
		}
	}
	return [mapFlatLimit + 1]bool{
		1: true, 2: true, 4: true, 5: true, 6: true, 7: true, 14: true, 16: true,
	}
}()

// NewMap creates a map value from key-value pairs (later duplicates win).
func NewMap(pairs [][2]Value) Value {
	if len(pairs) == 0 {
		return mapValue(emptyMap)
	}
	if len(pairs) <= mapFlatLimit {
		// Find each pair's slot first, so the map is allocated once at its
		// exact size. A repeated key keeps its first slot and takes the later
		// pair.
		var hashes [mapFlatLimit]uint64
		var slots, firsts [mapFlatLimit]uint8
		n := 0
		for i, p := range pairs {
			hashes[i] = flatKeyHash(p[0])
			slot := n
			for s := range n {
				f := firsts[s]
				if hashes[f] == hashes[i] && mapKeyMatches(pairs[f][0], p[0]) {
					slot = s
					break
				}
			}
			if slot == n {
				firsts[n] = uint8(i)
				n++
			}
			slots[i] = uint8(slot)
		}
		var m *goMap
		if newMapFusesSize[n] {
			m = newFlatMap(n)
		} else {
			m = &goMap{flat: make([]flatEntry, n), count: n}
		}
		for i, p := range pairs {
			m.flat[slots[i]] = flatEntry{hash: hashes[i], mapEntry: mapEntry{key: p[0], val: p[1]}}
		}
		bytes := listVarOverhead
		for i := range m.flat {
			bytes += ValueBytes(m.flat[i].key) + ValueBytes(m.flat[i].val)
		}
		m.byteSize = bytes
		return mapValue(m)
	}
	// A larger map is kept flat with a sorted hash index, unless a key
	// repeats; then it is built indexed, where a later pair replaces an
	// earlier one in place.
	flat := make([]flatEntry, len(pairs))
	bytes := listVarOverhead
	for i, p := range pairs {
		flat[i] = newFlatEntry(p[0], p[1])
		bytes += ValueBytes(p[0]) + ValueBytes(p[1])
	}
	if bulk, ok := newBulkIndex(flat); ok {
		return mapValue(&goMap{flat: flat, bulk: bulk, count: len(flat), byteSize: bytes})
	}
	m := &goMap{byteSize: listVarOverhead}
	builder := mapBuilder{blockSize: min(32, len(pairs))}
	for _, p := range pairs {
		hash := keyHash(p[0])
		bits := maphash.Comparable(mapIndexSeed, hash)
		entry := indexedMapEntry{mapEntry: mapEntry{key: p[0], val: p[1]}, seq: m.nextSeq}
		if old, exists := builder.put(&m.index, hash, entry, bits); exists {
			m.byteSize -= ValueBytes(old.key) + ValueBytes(old.val)
		} else {
			m.nextSeq++
			m.count++
		}
		m.byteSize += ValueBytes(p[0]) + ValueBytes(p[1])
	}
	return mapValue(m)
}

// NewEmptyMap creates an empty map value.
func NewEmptyMap() Value {
	return mapValue(emptyMap)
}

// ---- Value-level map API (map-typed accessors are Map-prefixed to avoid
// colliding with the list Get/Set/Delete of the same Value type) ----------

// MapGet returns the value for key, or (None, false) if absent.
func (v Value) MapGet(key Value) (Value, bool) { return v.goMap().get(key) }

// MapSet returns a new map with key set to val (COW).
func (v Value) MapSet(key, val Value) Value { return mapValue(v.goMap().set(key, val)) }

// MapDelete returns a new map with key removed (COW).
func (v Value) MapDelete(key Value) Value { return mapValue(v.goMap().delete(key)) }

// Keys returns all keys in tree traversal order.
func (v Value) Keys() []Value { return v.goMap().keys() }

// Pairs returns all key-value pairs in tree traversal order.
func (v Value) Pairs() [][2]Value { return v.goMap().pairsList() }

// AppendPairs appends the same pairs as Pairs, in the same order, to dst. It
// never builds or caches the map's lookup tree, so a reader that walks a map
// once (the database writer) leaves no tree attached to a long-lived value.
func (v Value) AppendPairs(dst [][2]Value) [][2]Value {
	m := v.goMap()
	if m.count == 0 {
		return dst
	}
	start := len(dst)
	dst = m.appendStoredPairs(slices.Grow(dst, m.count))
	pairs := dst[start:]
	slices.SortFunc(pairs, func(a, b [2]Value) int { return toastMapCompare(a[0], b[0], false) })
	for i := 1; i < len(pairs); i++ {
		if toastMapCompare(pairs[i-1][0], pairs[i][0], false) >= 0 {
			// Two keys the tree order does not separate (a NaN float
			// compares equal to every float): toastLookupInsert keeps only
			// the first of them, so walk an uncached tree built the same way.
			var root *toastLookupNode
			for _, entry := range m.insertionEntries() {
				root = toastLookupInsert(root, entry)
			}
			return root.appendInOrder(dst[:start])
		}
	}
	return dst
}

func (n *toastLookupNode) appendInOrder(pairs [][2]Value) [][2]Value {
	if n == nil {
		return pairs
	}
	pairs = n.link[0].appendInOrder(pairs)
	pairs = append(pairs, [2]Value{n.entry.key, n.entry.val})
	return n.link[1].appendInOrder(pairs)
}

// appendStoredPairs appends every pair in storage order: insertion order for a
// flat map, hash-trie order for an indexed one.
func (m *goMap) appendStoredPairs(dst [][2]Value) [][2]Value {
	if m.index == nil {
		for i := range m.flat {
			dst = append(dst, [2]Value{m.flat[i].key, m.flat[i].val})
		}
		return dst
	}
	return appendMapIndexPairs(dst, m.index)
}

func appendMapIndexPairs(dst [][2]Value, n *mapIndex) [][2]Value {
	if n == nil {
		return dst
	}
	for i := range n.entries {
		dst = append(dst, [2]Value{n.entries[i].entry.key, n.entries[i].entry.val})
	}
	if n.children != nil {
		for _, child := range n.children {
			dst = appendMapIndexPairs(dst, child)
		}
	}
	return dst
}

// MapBoundaryKey returns the first or last key in tree traversal order.
func (v Value) MapBoundaryKey(last bool) (Value, bool) {
	node := v.goMap().toastRoot()
	if node == nil {
		return None, false
	}
	direction := 0
	if last {
		direction = 1
	}
	for node.link[direction] != nil {
		node = node.link[direction]
	}
	return node.entry.key, true
}

// AppendMapPairs appends an inclusive interval of 1-based tree positions.
func (v Value) AppendMapPairs(pairs [][2]Value, first, last int) [][2]Value {
	if first > last {
		return pairs
	}
	root := v.goMap().toastRoot()
	first, last = max(first, 1), min(last, root.subtreeSize())
	if first > last {
		return pairs
	}
	pairs = slices.Grow(pairs, last-first+1)
	return root.appendPairs(pairs, first, last)
}

func (n *toastLookupNode) appendPairs(pairs [][2]Value, first, last int) [][2]Value {
	if n == nil || first > last {
		return pairs
	}
	position := n.link[0].subtreeSize() + 1
	if first < position {
		pairs = n.link[0].appendPairs(pairs, first, min(last, position-1))
	}
	if first <= position && position <= last {
		pairs = append(pairs, [2]Value{n.entry.key, n.entry.val})
	}
	if last > position {
		pairs = n.link[1].appendPairs(pairs, max(first-position, 1), last-position)
	}
	return pairs
}

// MapColumns returns fresh value and key slices in the same tree
// order as Pairs. Iterators can retain these snapshots without allocating a
// pair container for every entry. The caller owns both returned slices.
func (v Value) MapColumns() (values, keys []Value) {
	m := v.goMap()
	keys = make([]Value, m.count)
	return m.valueColumn(keys), keys
}

// MapValues returns a fresh slice of values in the same tree order as Pairs.
func (v Value) MapValues() []Value {
	return v.goMap().valueColumn(nil)
}

func (m *goMap) valueColumn(keys []Value) []Value {
	values := make([]Value, m.count)
	i := 0
	var visit func(*toastLookupNode)
	visit = func(node *toastLookupNode) {
		if node == nil {
			return
		}
		visit(node.link[0])
		values[i] = node.entry.val
		if keys != nil {
			keys[i] = node.entry.key
		}
		i++
		visit(node.link[1])
	}
	visit(m.toastRoot())
	return values
}

// PairsInInsertionOrder returns all key-value pairs in raw insertion order,
// NOT tree-traversal order. Feeding these to NewMap reproduces the source
// map's insertion order exactly. Key order (Pairs, Keys) comes from the
// total order of toastMapCompare and does not depend on insertion order.
func (v Value) PairsInInsertionOrder() [][2]Value {
	m := v.goMap()
	pairs := make([][2]Value, m.count)
	if m.index == nil {
		for i, e := range m.flat {
			pairs[i] = [2]Value{e.key, e.val}
		}
	} else {
		for i, e := range m.insertionEntries() {
			pairs[i] = [2]Value{e.key, e.val}
		}
	}
	return pairs
}

// GetWithCase returns a map value using Toast's tree topology and configurable
// string-key case handling. Map builtins use this path; direct indexing uses MapGet.
func (v Value) GetWithCase(key Value, caseSensitive bool) (Value, bool) {
	if !caseSensitive && key.Type() == TYPE_STR {
		return v.goMap().get(key)
	}

	root := v.goMap().toastRoot()
	for root != nil {
		comparison := toastMapCompare(root.entry.key, key, caseSensitive)
		if comparison == 0 {
			return root.entry.val, true
		}
		if caseSensitive {
			comparison = toastMapCompare(root.entry.key, key, false)
		}
		if comparison < 0 {
			root = root.link[1]
		} else {
			root = root.link[0]
		}
	}
	return None, false
}

// CompareMapKeys orders two map keys as Toast's compare(a, b, 0) does
// (utils.cc): values of different types by type, strings ignoring case.
// A map range read uses it to decide whether from sorts after to.
func CompareMapKeys(a, b Value) int { return toastMapCompare(a, b, false) }

// KeyPosition returns the 1-based position of key, or 0 if not found.
func (v Value) KeyPosition(key Value) int64 {
	root := v.goMap().toastRoot()
	if root == nil {
		return 0
	}
	if !IsValidMapKey(key) || key.Type() == TYPE_FLOAT || key.Type() == TYPE_ERR ||
		(key.Type() == TYPE_STR && (root.nonASCIIStringKey || strings.IndexFunc(key.Str(), func(r rune) bool { return r < ' ' || r == '~' || r >= 0x80 }) >= 0)) {
		// Range endpoints match by Equal. Unicode folding and escaped control
		// characters can match a key outside the tree search path. Float
		// comparison with NaN and extreme error codes can also break search.
		return int64(root.equalPosition(key))
	}
	position := 0
	for node := root; node != nil; {
		difference := toastMapCompare(key, node.entry.key, false)
		if difference < 0 {
			node = node.link[0]
			continue
		}
		position += node.link[0].subtreeSize() + 1
		if difference == 0 {
			return int64(position)
		}
		node = node.link[1]
	}
	return 0
}

func (n *toastLookupNode) equalPosition(key Value) int {
	if n == nil {
		return 0
	}
	if position := n.link[0].equalPosition(key); position != 0 {
		return position
	}
	position := n.link[0].subtreeSize() + 1
	if n.entry.key.Equal(key) {
		return position
	}
	if right := n.link[1].equalPosition(key); right != 0 {
		return position + right
	}
	return 0
}

// IsValidMapKey reports whether a value type is valid as a map key, both in
// the VM and as the key argument to mapdelete() and maphaskey().
func IsValidMapKey(v Value) bool {
	t := v.Type()
	return t == TYPE_INT || t == TYPE_FLOAT || t == TYPE_STR || t == TYPE_OBJ || t == TYPE_ANON || t == TYPE_ERR || t == TYPE_WAIF || t == TYPE_BOOL
}
