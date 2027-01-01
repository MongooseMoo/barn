package types

import (
	"bytes"
	"cmp"
	"hash/maphash"
	"math"
	"math/bits"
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
	// equalityProof caches facts about immutable contents. Its low bits
	// hold the mismatch fingerprint; the high bits hold independent proofs.
	equalityProof atomic.Uint32
	root          *toastLookupNode
	// finalizable caches whether any key or value (transitively) is an
	// anonymous object or WAIF; see finalizableUnknown/None/Maybe.
	finalizable         int8 // immutable constructor-supplied proof
	lookupHazards       mapLookupHazard
	finalizableResolved atomic.Int32
	// byteSize caches the map header and key/value sizes, excluding the node
	// overhead for this map's own entries. Zero means not computed.
	// set/delete derive the new map's size from the old one, so
	// the per-write quota check is O(1) instead of a walk of every pair —
	// and never through the ordered lookup tree, which a size sum does not
	// need. Never written after the map is shared.
	byteSize int
}

// mapBytes returns the map header and key/value sizes, from the cache
// when set/delete/NewMap computed it, else by summing the pairs in hash order.
func (m *goMap) mapBytes() int {
	if m.byteSize > 0 {
		return m.byteSize
	}
	size := listVarOverhead + mapIndexBytes(m.index)
	for _, e := range m.flat {
		size += cachedValueBytes(e.key) + cachedValueBytes(e.val)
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
		return EqualFoldASCII(a.Str(), b.Str())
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

// flatMapHeader is the compact heap payload for TYPE_MAP Values with 1..16
// entries (distinguished by Value.n == count > 0). Each allocation fuses this
// 24-byte header with its exact-sized [N]flatEntry array into a single heap
// object, avoiding the 96-byte goMap header and 24-byte slice header.
type flatMapHeader struct {
	root     atomic.Pointer[toastLookupNode]
	byteSize int
	// metadata holds the resolved finalization state in the low bits and
	// successful self-comparison proofs in the high bits.
	metadata    atomic.Uint32
	count       uint8
	finalizable int8
}

// flatMapStorage fuses flatMapHeader with its inline entry array so every
// small map (1..mapFlatLimit entries) is a single typed heap allocation whose
// entries sit at flatMapEntriesOffset bytes past the header.
type flatMapStorage[E flatMapEntries] struct {
	header  flatMapHeader
	entries E
}

var flatMapEntriesOffset = unsafe.Offsetof(flatMapStorage[[1]flatEntry]{}.entries)

func (h *flatMapHeader) entries() []flatEntry {
	return unsafe.Slice((*flatEntry)(unsafe.Add(unsafe.Pointer(h), flatMapEntriesOffset)), int(h.count))
}

func flatMapValue(h *flatMapHeader) Value {
	return Value{tag: int32(TYPE_MAP), n: uint64(h.count), ref: unsafe.Pointer(h), finalization: uint8(h.finalizable ^ finalizableNone)}
}

func (h *flatMapHeader) mapBytes() int {
	if h.byteSize > 0 {
		return h.byteSize
	}
	size := listVarOverhead
	for _, e := range h.entries() {
		size += cachedValueBytes(e.key) + cachedValueBytes(e.val)
	}
	return size
}

func (h *flatMapHeader) finalizableState() int8 {
	const finalizableMask = 0b11
	if h.finalizable != finalizableUnknown {
		return h.finalizable
	}
	if state := int8(h.metadata.Load() & finalizableMask); state != finalizableUnknown {
		return state
	}
	state := finalizableNone
	for _, e := range h.entries() {
		if e.key.MayHoldFinalizable() || e.val.MayHoldFinalizable() {
			state = finalizableMaybe
			break
		}
	}
	// Concurrent resolutions compute the same result from immutable entries.
	h.metadata.Or(uint32(state))
	return state
}

func (h *flatMapHeader) mayHoldFinalizable() bool {
	return h.finalizableState() == finalizableMaybe
}

func (h *flatMapHeader) toastRoot() *toastLookupNode {
	if root := h.root.Load(); root != nil {
		return root
	}
	var built *toastLookupNode
	for _, e := range h.entries() {
		built = toastLookupInsert(built, e.mapEntry)
	}
	built.countSubtree()
	if h.root.CompareAndSwap(nil, built) {
		return built
	}
	return h.root.Load()
}

// Each small map owns a fused header and exact-sized entry array in one typed
// allocation, avoiding both extra heap objects and retained unused slots.
type flatMapEntries interface {
	[1]flatEntry | [2]flatEntry | [3]flatEntry | [4]flatEntry |
		[5]flatEntry | [6]flatEntry | [7]flatEntry | [8]flatEntry |
		[9]flatEntry | [10]flatEntry | [11]flatEntry | [12]flatEntry |
		[13]flatEntry | [14]flatEntry | [15]flatEntry | [16]flatEntry
}

func allocateFlatMap[E flatMapEntries]() *flatMapHeader {
	storage := new(flatMapStorage[E])
	storage.header.count = uint8(len(storage.entries))
	return &storage.header
}

func newFlatMap(size int) *flatMapHeader {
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

func flatSliceFind(flat []flatEntry, k Value) int {
	if len(flat) == 0 {
		return -1
	}
	return flatSliceFindHash(flat, k, flatKeyHash(k))
}

func flatSliceFindHash(flat []flatEntry, k Value, hash uint64) int {
	for i := range flat {
		if flat[i].hash == hash && mapKeyMatches(flat[i].key, k) {
			return i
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
	return flatSliceFindHash(m.flat, k, hash)
}

// indexed returns the indexed form of a flat map, caching it for bulk updates.
func (m *goMap) indexed() *goMap {
	if m.bulk != nil {
		if p := m.bulk.indexed.Load(); p != nil {
			return p
		}
	}
	p := buildIndexedFromFlat(m.flat, m.finalizableState(), m.mapBytes(), nil)
	if m.bulk != nil {
		// Racing writers may each build it; the forms are equal and either
		// may be kept.
		m.bulk.indexed.Store(p)
	}
	return p
}

// added, when non-nil, is a missing key that triggers promotion. Build its
// final map privately instead of immediately path-copying the new trie.
func buildIndexedFromFlat(flat []flatEntry, fin int8, byteSize int, added *mapEntry) *goMap {
	p := &goMap{count: len(flat), finalizable: fin, byteSize: byteSize}
	if added != nil {
		p.count++
		p.byteSize += cachedValueBytes(added.key) + cachedValueBytes(added.val)
		p.finalizable = finalizableAfterAdd(finalizableAfterAdd(p.finalizable, added.key), added.val)
	}
	builder := mapBuilder{blockSize: min(32, p.count)}
	for i := 0; i < p.count; i++ {
		var entry mapEntry
		if i < len(flat) {
			entry = flat[i].mapEntry
		} else {
			entry = *added
		}
		hash := keyHash(entry.key)
		p.lookupHazards |= mapKeyLookupHazard(entry.key)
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
		af, bf := a.Float(), b.Float()
		if af < bf {
			return -1
		} else if af > bf {
			return 1
		}
		// Toast's tree finds every other float on the low side of a NaN key.
		// NaNs of different bits are separate entries, so they need an order.
		if an, bn := a.IsNaN(), b.IsNaN(); an || bn {
			if an != bn {
				return boolOrdinal(an) - boolOrdinal(bn)
			}
			return cmp.Compare(a.n, b.n)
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
	return insertMapLookupEntry(root, entry, CompareMapKeys)
}

func insertMapLookupEntry(root *toastLookupNode, entry mapEntry, compare func(Value, Value) int) *toastLookupNode {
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

		comparison := compare(current.entry.key, entry.key)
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
		return mapHash{typeCode: v.Type(), text: FoldASCII(v.Str())}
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

func (m *goMap) getEntry(k Value) (mapEntry, bool) {
	if m.index == nil {
		if i := m.flatFind(k); i >= 0 {
			return m.flat[i].mapEntry, true
		}
		return mapEntry{}, false
	}
	hash := keyHash(k)
	entry, ok := mapIndexGet(m.index, hash, maphash.Comparable(mapIndexSeed, hash))
	return entry.mapEntry, ok
}

// Only removing a possible reference can invalidate a positive proof.
func (old *mapEntry) finalizableAfterRemoval(fin int8) int8 {
	if fin == finalizableMaybe && (old.key.MayHoldFinalizable() || old.val.MayHoldFinalizable()) {
		return finalizableUnknown
	}
	return fin
}

func setFlatMap(entries []flatEntry, fin int8, bytes int, k, v Value) Value {
	i := flatSliceFind(entries, k)
	if i < 0 && len(entries) >= mapFlatLimit {
		return mapValue(buildIndexedFromFlat(entries, fin, bytes, &mapEntry{key: k, val: v}))
	}
	bytes += cachedValueBytes(k) + cachedValueBytes(v)
	size := len(entries)
	var hash uint64
	if i >= 0 {
		fin = entries[i].finalizableAfterRemoval(fin)
		bytes -= cachedValueBytes(entries[i].key) + cachedValueBytes(entries[i].val)
		hash = entries[i].hash
	} else {
		size++
		i = len(entries)
		hash = flatKeyHash(k)
	}
	result := newFlatMap(size)
	dst := result.entries()
	copy(dst, entries)
	dst[i] = flatEntry{hash: hash, mapEntry: mapEntry{key: k, val: v}}
	result.finalizable = finalizableAfterAdd(finalizableAfterAdd(fin, k), v)
	result.byteSize = bytes
	return flatMapValue(result)
}

func (m *goMap) set(k, v Value) Value {
	if m.index == nil {
		if m.bulk != nil {
			return m.indexed().set(k, v)
		}
		return setFlatMap(m.flat, m.finalizableState(), m.mapBytes(), k, v)
	}
	out := m.editable()
	out.putIndexed(m.index, k, v, 0)
	return mapValue(out)
}

func (m *goMap) editable() *goMap {
	return &goMap{nextSeq: m.nextSeq, index: m.index, count: m.count,
		finalizable: m.finalizableState(), lookupHazards: m.lookupHazards, byteSize: m.mapBytes()}
}

// putIndexed edits an unpublished header, checking the quota before changing
// any nodes. A positive limit is only used for values free of WAIFs.
func (m *goMap) putIndexed(original *mapIndex, k, v Value, limit int) bool {
	hash := keyHash(k)
	bits := maphash.Comparable(mapIndexSeed, hash)
	old, exists := mapIndexGet(m.index, hash, bits)
	seq, nextSeq, count := old.seq, m.nextSeq, m.count
	if !exists {
		seq = nextSeq
		nextSeq++
		count++
	}

	fin := m.finalizable
	bytes := m.byteSize + cachedValueBytes(k) + cachedValueBytes(v)
	if exists {
		fin = old.finalizableAfterRemoval(fin)
		bytes -= cachedValueBytes(old.key) + cachedValueBytes(old.val)
	}
	if limit > 0 && bytes+count*MapEntryOverhead > limit {
		return false
	}
	m.finalizable = finalizableAfterAdd(finalizableAfterAdd(fin, k), v)
	entry := indexedMapEntry{mapEntry: mapEntry{key: k, val: v}, seq: seq}
	m.index = mapIndexSet(m.index, hash, entry, bits, 0, original)
	m.count, m.nextSeq, m.byteSize = count, nextSeq, bytes
	m.lookupHazards |= mapKeyLookupHazard(k)
	return true
}

// MapBatch keeps a private trie until Freeze. Copies share the same lifetime.
type MapBatch struct{ state *mapBatchState }

type mapBatchState struct {
	original *mapIndex
	work     *goMap
}

// BeginMapBatch declines maps whose quotas require transaction-local sizing.
func (v Value) BeginMapBatch() (MapBatch, bool) {
	if v.Type() != TYPE_MAP || v.MayHoldFinalizable() {
		return MapBatch{}, false
	}
	var state mapBatchState
	if v.n != 0 {
		h := v.flatMap()
		state.work = buildIndexedFromFlat(h.entries(), finalizableNone, h.mapBytes(), nil)
	} else {
		m := v.goMap()
		if m.bulk != nil {
			m = m.indexed()
		}
		state.original = m.index
		state.work = m.editable()
	}
	return MapBatch{&state}, true
}

// Put returns false without changing the batch on a quota or type guard.
func (b MapBatch) Put(k, v Value, limit int) bool {
	return b.state != nil && b.state.work != nil && IsValidMapKey(k) &&
		!k.CouldHoldFinalizable() && !v.CouldHoldFinalizable() &&
		b.state.work.putIndexed(b.state.original, k, v, limit)
}

// Freeze publishes the value and invalidates every copy of the handle.
// A zero or consumed batch has no value.
func (b MapBatch) Freeze() Value {
	if b.state == nil || b.state.work == nil {
		return None
	}
	m := b.state.work
	*b.state = mapBatchState{}
	return mapValue(m)
}

func (v Value) mapBytes() int {
	if v.n != 0 {
		return v.flatMap().mapBytes() + v.Len()*MapEntryOverhead
	}
	m := v.goMap()
	return m.mapBytes() + m.Len()*MapEntryOverhead
}

func (v Value) mapMayHoldFinalizable() bool {
	if v.n != 0 {
		return v.flatMap().mayHoldFinalizable()
	}
	return v.goMap().mayHoldFinalizable()
}

func (v Value) mapToastRoot() *toastLookupNode {
	if v.n != 0 {
		return v.flatMap().toastRoot()
	}
	return v.goMap().toastRoot()
}

func (v Value) mapHasToastRoot() bool {
	if v.n != 0 {
		return v.flatMap().root.Load() != nil
	}
	return v.goMap().root != nil
}

func (v Value) mapFinalizableProof() int8 {
	if v.n != 0 {
		return v.flatMap().finalizable
	}
	return v.goMap().finalizable
}

func (v Value) flatEntries() []flatEntry {
	if v.n != 0 {
		return v.flatMap().entries()
	}
	return v.goMap().flat
}

func (v Value) mapInsertionEntries() []mapEntry {
	if v.n != 0 {
		src := v.flatMap().entries()
		entries := make([]mapEntry, len(src))
		for i := range src {
			entries[i] = src[i].mapEntry
		}
		return entries
	}
	return v.goMap().insertionEntries()
}

func mapIdentical(a, b Value) bool {
	if a.ref == b.ref {
		return true
	}
	if a.Len() != b.Len() {
		return false
	}
	aIndexed := a.n == 0 && a.goMap().index != nil
	bIndexed := b.n == 0 && b.goMap().index != nil
	if !aIndexed && !bIndexed {
		af, bf := a.flatEntries(), b.flatEntries()
		for i := range af {
			if !af[i].key.Identical(bf[i].key) || !af[i].val.Identical(bf[i].val) {
				return false
			}
		}
		return true
	}
	if aIndexed && bIndexed {
		if same, decided := identicalIndex(a.goMap().index, b.goMap().index); decided {
			return same
		}
	}
	ae, be := a.mapInsertionEntries(), b.mapInsertionEntries()
	for i := range ae {
		if !ae[i].key.Identical(be[i].key) || !ae[i].val.Identical(be[i].val) {
			return false
		}
	}
	return true
}

// identicalIndex skips immutable shared branches. Matching sequence numbers
// prove matching insertion order. Different numbering (e.g. after a deletion)
// or different trie layouts require the ordered comparison instead.
func identicalIndex(a, b *mapIndex) (same, decided bool) {
	if a == b {
		return true, true
	}
	if a == nil || b == nil || len(a.entries) != len(b.entries) {
		return false, false
	}
	if a.entries != nil {
		for i, left := range a.entries {
			right := b.entries[i]
			if left.hash != right.hash || left.entry.seq != right.entry.seq {
				return false, false
			}
			if !left.entry.key.Identical(right.entry.key) || !left.entry.val.Identical(right.entry.val) {
				return false, true
			}
		}
		return true, true
	}
	for i, child := range a.children {
		if child != b.children[i] {
			if same, decided := identicalIndex(child, b.children[i]); !same {
				return false, decided
			}
		}
	}
	return true, true
}

func (v Value) mapKeys() []Value {
	keys := make([]Value, 0, v.Len())
	var visit func(*toastLookupNode)
	visit = func(node *toastLookupNode) {
		if node == nil {
			return
		}
		visit(node.link[0])
		keys = append(keys, node.entry.key)
		visit(node.link[1])
	}
	visit(v.mapToastRoot())
	return keys
}

func (v Value) mapPairsList() [][2]Value {
	pairs := make([][2]Value, 0, v.Len())
	v.VisitMapPairs(func(key, value Value) bool {
		pairs = append(pairs, [2]Value{key, value})
		return true
	})
	return pairs
}

// mapEqual is MOO map ==. The common case can pair entries by map key without
// building either lookup tree.
func mapEqual(a, b Value) bool {
	if a.ref == b.ref {
		proofs := a.mapEqualityProofs()
		return proofs.Load()&mapEqualitySelf != 0 || mapSelfEqual(a, proofs, mapEqualitySelf, matchEqualMapEntries, equalOrderedMapPairs)
	}
	return compareMapEntries(a, b, mapEqualitySelf, matchEqualMapEntries, equalOrderedMapPairs)
}

func (v Value) mapEqualityProofs() *atomic.Uint32 {
	if v.n != 0 {
		return &v.flatMap().metadata
	}
	return &v.goMap().equalityProof
}

func mapSelfEqual(a Value, proofs *atomic.Uint32, selfProof uint32, match func(key, val, otherKey, otherVal Value, found bool) (equal, ordered bool), equalOrdered func(left, right [][2]Value) bool) bool {
	equal := compareMapEntries(a, a, selfProof, match, equalOrdered)
	if equal {
		// Do not infer reflexivity from identity: keys or nested values
		// can contain NaN. Cache success for this equality mode only.
		proofs.Or(selfProof)
	}
	return equal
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

// MapEntriesEqual compares maps for strict MOO equality by pairing keys.
// match rejects missing pairs but can request an ordered comparison when it
// recognizes another possible match. equalOrdered
// receives two equal-length pair lists in the historical equality order. Both
// callbacks must implement MOO strict equality, since a successful strict
// self-comparison is cached. Either map can supply the first key and value
// passed to match. Both MOO equality modes
// agree on identical ordinary keys and integer values, so the comparison can
// resolve those pairs without calling match.
func MapEntriesEqual(a, b Value, match func(key, val, otherKey, otherVal Value, found bool) (equal, ordered bool), equalOrdered func(left, right [][2]Value) bool) bool {
	if a.ref == b.ref {
		proofs := a.mapEqualityProofs()
		return proofs.Load()&mapStrictEqualitySelf != 0 || mapSelfEqual(a, proofs, mapStrictEqualitySelf, match, equalOrdered)
	}
	return compareMapEntries(a, b, mapStrictEqualitySelf, match, equalOrdered)
}

func compareMapEntries(a, b Value, selfProof uint32, match func(key, val, otherKey, otherVal Value, found bool) (equal, ordered bool), equalOrdered func(left, right [][2]Value) bool) bool {
	count := a.Len()
	if count != b.Len() {
		return false
	}
	if count == 0 {
		return true
	}
	var am, bm *goMap
	var leftProof, rightProof uint32
	if a.n == 0 && b.n == 0 {
		am, bm = a.goMap(), b.goMap()
		leftProof, rightProof = am.equalityProof.Load(), bm.equalityProof.Load()
		if am.index != nil && bm.index != nil {
			left, right := leftProof&^mapEqualityFlags, rightProof&^mapEqualityFlags
			if left >= firstMapFingerprint && right >= firstMapFingerprint && left != right {
				return false
			}
		}
	}
	plain := leftProof&rightProof&mapEqualityPlain != 0
	if plain && am.index == nil && bm.index == nil && alignedIntEntriesEqual(am.flat, bm.flat) {
		return true
	}
	var ordered, stringMismatch bool
	if allMatched(a, b, plain, selfProof, func(key, val, otherKey, otherVal Value, found bool) bool {
		if !plain && mapStringKeyNeedsOrder(key) {
			ordered = true
			return false
		}
		if found && val.Type() == TYPE_INT && otherVal.Type() == TYPE_INT && val.n == otherVal.n {
			// Lookup already paired the integer key, or paired ASCII string
			// keys case-insensitively. Only identical spelling is accepted by
			// both comparators.
			switch key.Type() {
			case TYPE_INT:
				return true
			case TYPE_STR:
				if key.Str() == otherKey.Str() {
					return true
				}
			}
		}
		var equal bool
		equal, ordered = match(key, val, otherKey, otherVal, found)
		if !equal && (key.Type() == TYPE_BOOL || key.Type() == TYPE_INT && (key.Int() == 0 || key.Int() == 1) &&
			(a.hasMapLookupHazard(mapBoolKey) || b.hasMapLookupHazard(mapBoolKey))) {
			// Lookup distinguishes key types. Ordered equality can pair a
			// boolean with its integer equivalent in the other map.
			ordered = true
		}
		stringMismatch = !equal && key.Type() == TYPE_STR
		return equal
	}) {
		// The unordered walk paired every key by lookup and saw no
		// special string key. Lookup cannot pair a special key with an
		// ordinary one, and the maps have equal lengths.
		if am != nil && !plain {
			am.equalityProof.Or(mapEqualityPlain)
			if am != bm {
				bm.equalityProof.Or(mapEqualityPlain)
			}
		}
		return true
	}
	// A plain string key can have a Unicode or escaped counterpart, and the
	// tree may hide an ASCII key behind an earlier Unicode key that folds alike.
	if stringMismatch {
		ordered = ordered || mapStringMismatchProof(a) == mapOrderedKeys || mapStringMismatchProof(b) == mapOrderedKeys
	}
	if !ordered {
		return false
	}
	left, right := a.mapEqualityPairs(), b.mapEqualityPairs()
	if len(left) != len(right) {
		return false
	}
	if len(left) != count {
		isNaNKey := func(key Value) bool { return key.Type() == TYPE_FLOAT && key.IsNaN() }
		if mapHasKey(a, isNaNKey) || mapHasKey(b, isNaNKey) {
			return false
		}
	}
	return equalOrdered(left, right)
}

// mapEqualityPairs preserves the historical Unicode-folded representatives
// used by map equality. Only equality walks this temporary tree. Lookup,
// iteration, and serialization use the ASCII-folded order of stored keys.
func (v Value) mapEqualityPairs() [][2]Value {
	if mapStringMismatchProof(v) != mapOrderedKeys {
		return v.mapPairsList()
	}
	var root *toastLookupNode
	if v.n != 0 {
		for _, entry := range v.flatMap().entries() {
			root = insertMapLookupEntry(root, entry.mapEntry, compareMapEqualityKeys)
		}
	} else {
		for _, entry := range v.goMap().insertionEntries() {
			root = insertMapLookupEntry(root, entry, compareMapEqualityKeys)
		}
	}
	return root.appendInOrder(make([][2]Value, 0, v.Len()))
}

func compareMapEqualityKeys(a, b Value) int {
	if a.Type() == TYPE_STR && b.Type() == TYPE_STR && equalFoldedUTF8(a.Str(), b.Str()) {
		return 0
	}
	return CompareMapKeys(a, b)
}

const (
	mapEqualityUnchecked uint32 = iota
	mapOrderedKeys
	mapNoFingerprint
	firstMapFingerprint
)

const (
	mapEqualitySelf       uint32 = 1 << 31
	mapEqualityPlain      uint32 = 1 << 30
	mapStrictEqualitySelf uint32 = 1 << 29
	mapEqualityFlags             = mapEqualitySelf | mapEqualityPlain | mapStrictEqualitySelf
)

func mapStringMismatchProof(v Value) uint32 {
	if v.n != 0 {
		for _, entry := range v.flatMap().entries() {
			if mapStringKeyNeedsOrder(entry.key) {
				return mapOrderedKeys
			}
		}
		return mapNoFingerprint
	}
	return v.goMap().stringMismatchProof()
}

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
	if proof := m.equalityProof.Load() &^ mapEqualityFlags; proof != mapEqualityUnchecked {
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
		proof = fingerprint &^ mapEqualityFlags
		if proof < firstMapFingerprint {
			proof += firstMapFingerprint
		}
	}
	// Concurrent scans derive the same fingerprint. Preserve other proofs
	// that a successful comparison may have published in the meantime.
	m.equalityProof.Or(proof)
	return proof
}

// Map lookup and order fold only ASCII. String equality also folds Unicode
// and can match a binary escape to its control byte.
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

func mapHasKey(v Value, predicate func(Value) bool) bool {
	if v.n != 0 {
		for _, entry := range v.flatMap().entries() {
			if predicate(entry.key) {
				return true
			}
		}
		return false
	}
	return v.goMap().hasKey(predicate)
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

// alignedIntEntryEqual handles entries whose exact keys and integer values
// agree under both equality modes. The caller must rule out ordered string
// keys because a different stored key can supply their visible value.
func alignedIntEntryEqual(a, b *mapEntry) bool {
	if a.val.tag != int32(TYPE_INT) || b.val.tag != int32(TYPE_INT) || a.val.n != b.val.n {
		return false
	}
	switch a.key.Type() {
	case TYPE_INT:
		return b.key.Type() == TYPE_INT && a.key.n == b.key.n
	case TYPE_STR:
		return b.key.Type() == TYPE_STR && a.key.Str() == b.key.Str()
	}
	return false
}

func alignedIntEntriesEqual(a, b []flatEntry) bool {
	for i := range a {
		if !alignedIntEntryEqual(&a[i].mapEntry, &b[i].mapEntry) {
			return false
		}
	}
	return true
}

func allMatched(a, b Value, plain bool, selfProof uint32, visit func(key, val, otherKey, otherVal Value, found bool) bool) bool {
	var aIdx, bIdx *mapIndex
	if a.n == 0 {
		aIdx = a.goMap().index
	}
	if b.n == 0 {
		bIdx = b.goMap().index
	}
	// Walk an indexed map when there is one: its entries carry the keyHash a
	// lookup in another indexed map needs, and a flat lookup needs only
	// flatKeyHash, which does not allocate.
	if aIdx == nil && bIdx != nil {
		a, b = b, a
		aIdx, bIdx = bIdx, aIdx
	}
	if aIdx != nil {
		if bIdx != nil {
			return indexPairMatched(aIdx, bIdx, 0, plain, selfProof, visit)
		}
		return flatIndexMatched(b, aIdx, visit)
	}
	aFlat, bFlat := a.flatEntries(), b.flatEntries()
	var bBulk *bulkIndex
	if b.n == 0 {
		bBulk = b.goMap().bulk
	}
	for i := range aFlat {
		e := &aFlat[i]
		j := i
		// Maps built from the same pairs in the same order line up.
		if j >= len(bFlat) || bFlat[j].hash != e.hash || !mapKeyMatches(bFlat[j].key, e.key) {
			if bBulk != nil {
				j = bBulk.find(bFlat, e.key, e.hash)
			} else {
				j = flatSliceFindHash(bFlat, e.key, e.hash)
			}
		}
		if j < 0 {
			if !visit(e.key, e.val, None, None, false) {
				return false
			}
			continue
		}
		o := &bFlat[j]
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
func indexPairMatched(n, o *mapIndex, depth uint, plain bool, selfProof uint32, visit func(key, val, otherKey, otherVal Value, found bool) bool) bool {
	switch {
	case n == nil:
		return true
	case n == o:
		// The first pass still checks for nested NaNs and keys requiring
		// ordered comparison. Only a successful unordered walk can be reused.
		if n.selfEqual.Load()&selfProof != 0 {
			return true
		}
		if !indexSelfMatched(n, visit) {
			return false
		}
		n.selfEqual.Or(selfProof)
		return true
	case n.entries != nil:
		for i := range n.entries {
			e := &n.entries[i]
			var match indexedMapEntry
			found := false
			switch {
			case o == nil:
			case i < len(o.entries) && o.entries[i].hash == e.hash:
				if plain && alignedIntEntryEqual(&e.entry.mapEntry, &o.entries[i].entry.mapEntry) {
					continue
				}
				match, found = o.entries[i].entry, true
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
			if child != nil && !indexPairMatched(child, o, depth+1, plain, selfProof, visit) {
				return false
			}
		}
		return true
	default:
		for i, child := range n.children {
			if child != nil && !indexPairMatched(child, o.children[i], depth+1, plain, selfProof, visit) {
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

// flatIndexMatched applies allMatched's visit to every entry under n, a node
// of an indexed map, paired with flat map v's entry for the same key.
func flatIndexMatched(v Value, n *mapIndex, visit func(key, val, otherKey, otherVal Value, found bool) bool) bool {
	if n == nil {
		return true
	}
	flat := v.flatEntries()
	var bulk *bulkIndex
	if v.n == 0 {
		bulk = v.goMap().bulk
	}
	for i := range n.entries {
		e := &n.entries[i]
		var match mapEntry
		found := false
		var j int
		if bulk != nil {
			j = bulk.find(flat, e.entry.key, flatKeyHash(e.entry.key))
		} else {
			j = flatSliceFind(flat, e.entry.key)
		}
		if j >= 0 {
			match, found = flat[j].mapEntry, true
		}
		if !visit(e.entry.key, e.entry.val, match.key, match.val, found) {
			return false
		}
	}
	if n.children != nil {
		for _, child := range n.children {
			if !flatIndexMatched(v, child, visit) {
				return false
			}
		}
	}
	return true
}

// mapValue boxes a goMap into a Value.
func mapValue(m *goMap) Value {
	return Value{tag: int32(TYPE_MAP), ref: unsafe.Pointer(m), finalization: uint8(m.finalizable ^ finalizableNone)}
}

// emptyMap is the shared payload for empty maps. Resolve the lookup tree
// here and start with a known finalizable state.
var emptyMap = func() *goMap {
	m := &goMap{finalizable: finalizableNone, byteSize: listVarOverhead}
	m.toastRoot()
	return m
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
		h := newFlatMap(n)
		entries := h.entries()
		for i, p := range pairs {
			entries[slots[i]] = flatEntry{hash: hashes[i], mapEntry: mapEntry{key: p[0], val: p[1]}}
		}
		bytes := listVarOverhead
		for i := range entries {
			bytes += cachedValueBytes(entries[i].key) + cachedValueBytes(entries[i].val)
		}
		h.byteSize = bytes
		return flatMapValue(h)
	}
	// A larger map is kept flat with a sorted hash index, unless a key
	// repeats; then it is built indexed, where a later pair replaces an
	// earlier one in place.
	flat := make([]flatEntry, len(pairs))
	bytes := listVarOverhead
	var lookupHazards mapLookupHazard
	for i, p := range pairs {
		flat[i] = newFlatEntry(p[0], p[1])
		bytes += cachedValueBytes(p[0]) + cachedValueBytes(p[1])
		lookupHazards |= mapKeyLookupHazard(p[0])
	}
	if bulk, ok := newBulkIndex(flat); ok {
		return mapValue(&goMap{flat: flat, bulk: bulk, count: len(flat), lookupHazards: lookupHazards, byteSize: bytes})
	}
	m := &goMap{lookupHazards: lookupHazards, byteSize: listVarOverhead}
	builder := mapBuilder{blockSize: min(32, len(pairs))}
	for _, p := range pairs {
		hash := keyHash(p[0])
		bits := maphash.Comparable(mapIndexSeed, hash)
		entry := indexedMapEntry{mapEntry: mapEntry{key: p[0], val: p[1]}, seq: m.nextSeq}
		if old, exists := builder.put(&m.index, hash, entry, bits); exists {
			m.byteSize -= cachedValueBytes(old.key) + cachedValueBytes(old.val)
		} else {
			m.nextSeq++
			m.count++
		}
		m.byteSize += cachedValueBytes(p[0]) + cachedValueBytes(p[1])
	}
	return mapValue(m)
}

// captureMapStorage fuses a 2-entry flatMap with its 2-integer position list
// into a single heap allocation.
type captureMapStorage struct {
	header   flatMapHeader
	entries  [2]flatEntry
	posList  sliceList
	posElems [2]Value
}

// NewCaptureMap creates the 2-entry map [matchKey -> match, posKey -> {start, end}]
// (or [matchKey -> "", posKey -> {}] when matched is false) in one allocation.
// matchKey and posKey must be distinct map keys.
func NewCaptureMap(matchKey Value, match string, posKey Value, start, end int64, matched bool) Value {
	h1, h2 := flatKeyHash(matchKey), flatKeyHash(posKey)
	if h1 == h2 && mapKeyMatches(matchKey, posKey) {
		var mv, pv Value
		if matched {
			mv = NewStr(match)
			pv = NewList2(NewInt(start), NewInt(end))
		} else {
			mv = NewStr("")
			pv = NewEmptyList()
		}
		return NewMap([][2]Value{{matchKey, mv}, {posKey, pv}})
	}
	cleanKeys := !matchKey.MayHoldFinalizable() && !posKey.MayHoldFinalizable()
	if !matched {
		h := newFlatMap(2)
		entries := h.entries()
		entries[0] = flatEntry{hash: h1, mapEntry: mapEntry{key: matchKey, val: NewStr("")}}
		entries[1] = flatEntry{hash: h2, mapEntry: mapEntry{key: posKey, val: NewEmptyList()}}
		h.byteSize = listVarOverhead + cachedValueBytes(matchKey) + (valueVarSize + 1) + cachedValueBytes(posKey) + listVarOverhead
		if cleanKeys {
			h.finalizable = finalizableNone
		}
		return flatMapValue(h)
	}
	s := new(captureMapStorage)
	s.header.count = 2
	s.posElems = [2]Value{NewInt(start), NewInt(end)}
	s.posList.elements = s.posElems[:]
	posBytes := listVarOverhead + 2*valueVarSize
	s.posList.byteSize.Store(int64(posBytes))
	s.posList.finalizableInitial = finalizableNone
	pv := listValue(&s.posList)
	s.entries[0] = flatEntry{hash: h1, mapEntry: mapEntry{key: matchKey, val: NewStr(match)}}
	s.entries[1] = flatEntry{hash: h2, mapEntry: mapEntry{key: posKey, val: pv}}
	s.header.byteSize = listVarOverhead + cachedValueBytes(matchKey) + (valueVarSize + len(match) + 1) + cachedValueBytes(posKey) + posBytes
	if cleanKeys {
		s.header.finalizable = finalizableNone
	}
	return flatMapValue(&s.header)
}

// NewEmptyMap creates an empty map value.
func NewEmptyMap() Value {
	return mapValue(emptyMap)
}

// ---- Value-level map API (map-typed accessors are Map-prefixed to avoid
// colliding with the list Get/Set/Delete of the same Value type) ----------

// MapGet returns the value for key, or (None, false) if absent.
func (v Value) MapGet(key Value) (Value, bool) {
	if v.n != 0 {
		entries := v.flatMap().entries()
		if i := flatSliceFind(entries, key); i >= 0 {
			return entries[i].val, true
		}
		return None, false
	}
	return v.goMap().get(key)
}

func (v Value) mapGetEntry(key Value) (mapEntry, bool) {
	if v.n != 0 {
		entries := v.flatMap().entries()
		if i := flatSliceFind(entries, key); i >= 0 {
			return entries[i].mapEntry, true
		}
		return mapEntry{}, false
	}
	return v.goMap().getEntry(key)
}

// MapSet returns a new map with key set to val (COW).
func (v Value) MapSet(key, val Value) Value {
	if v.n != 0 {
		h := v.flatMap()
		return setFlatMap(h.entries(), h.finalizableState(), h.mapBytes(), key, val)
	}
	return v.goMap().set(key, val)
}

// MapDelete returns a new map with key removed (COW).
func (v Value) MapDelete(key Value) Value {
	result, _ := v.mapDeleteStored(key)
	return result
}

// MapDeleteIfPresent returns the updated map and whether key was present, as
// mapdelete() looks it up: NaN is no map's key.
func (v Value) MapDeleteIfPresent(key Value) (Value, bool) {
	if key.IsNaNFloat() {
		return v, false
	}
	return v.mapDeleteStored(key)
}

func (v Value) mapDeleteStored(key Value) (Value, bool) {
	if v.n != 0 {
		entries := v.flatMap().entries()
		at := flatSliceFind(entries, key)
		if at < 0 {
			return v, false
		}
		return v.withoutFlatMapSlots(entries, 1<<at, 1), true
	}
	result, _, code := v.deleteMapKeys([]Value{key}, false)
	return result, code == E_NONE
}

// MapDeleteKeys removes the keys in order. On an invalid or missing key it
// returns the original map, the failing key's zero-based position and its error.
func (v Value) MapDeleteKeys(keys []Value) (Value, int, ErrorCode) {
	return v.deleteMapKeys(keys, true)
}

func (v Value) deleteMapKeys(keys []Value, validate bool) (Value, int, ErrorCode) {
	if len(keys) == 0 {
		return v, -1, E_NONE
	}
	if v.n != 0 {
		return v.deleteFlatMapKeys(v.flatMap().entries(), keys, validate)
	}
	m := v.goMap()
	if m.index == nil {
		if m.bulk == nil {
			return v.deleteFlatMapKeys(m.flat, keys, validate)
		}
		if indexed := m.bulk.indexed.Load(); indexed != nil {
			m = indexed
		} else {
			if code := deleteKeyCheck(keys[0], validate); code != E_NONE {
				return v, 0, code
			}
			// A failed lookup must not build the replacement index.
			if m.flatFind(keys[0]) < 0 {
				return v, 0, E_RANGE
			}
			m = m.indexed()
		}
	}
	var owned map[*mapIndex]struct{}
	if len(keys) > 1 {
		owned = make(map[*mapIndex]struct{})
	}
	root := m.index
	removedBytes := 0
	for i, key := range keys {
		if code := deleteKeyCheck(key, validate); code != E_NONE {
			return v, i, code
		}
		hash := keyHash(key)
		var pair mapEntry
		next, found := mapIndexDelete(root, hash, maphash.Comparable(mapIndexSeed, hash), &pair, owned)
		if !found {
			return v, i, E_RANGE
		}
		root = next
		removedBytes += cachedValueBytes(pair.key) + cachedValueBytes(pair.val)
	}
	if root == nil {
		return mapValue(emptyMap), -1, E_NONE
	}
	result := &goMap{
		nextSeq: m.nextSeq, index: root, count: m.count - len(keys),
		finalizable: finalizableAfterRemove(m.finalizableState()), lookupHazards: m.lookupHazards,
		byteSize: m.mapBytes() - removedBytes,
	}
	return mapValue(result), -1, E_NONE
}

func (v Value) deleteFlatMapKeys(entries []flatEntry, keys []Value, validate bool) (Value, int, ErrorCode) {
	// A small flat map has at most mapFlatLimit (16) slots. Validate in
	// argument order and use the mask to recognize repeated keys.
	var removed uint16
	for i, key := range keys {
		if code := deleteKeyCheck(key, validate); code != E_NONE {
			return v, i, code
		}
		at := flatSliceFind(entries, key)
		if at < 0 || removed&(1<<at) != 0 {
			return v, i, E_RANGE
		}
		removed |= 1 << at
	}
	return v.withoutFlatMapSlots(entries, removed, len(keys)), -1, E_NONE
}

func (v Value) withoutFlatMapSlots(entries []flatEntry, removed uint16, count int) Value {
	if count == len(entries) {
		return mapValue(emptyMap)
	}
	result := newFlatMap(len(entries) - count)
	if v.n != 0 {
		h := v.flatMap()
		result.byteSize = h.mapBytes()
		result.finalizable = finalizableAfterRemove(h.finalizableState())
	} else {
		m := v.goMap()
		result.byteSize = m.mapBytes()
		result.finalizable = finalizableAfterRemove(m.finalizableState())
	}
	dst := result.entries()
	start := 0
	for removed != 0 {
		at := bits.TrailingZeros16(removed)
		dst = dst[copy(dst, entries[start:at]):]
		start = at + 1
		result.byteSize -= cachedValueBytes(entries[at].key) + cachedValueBytes(entries[at].val)
		removed &^= 1 << at
	}
	copy(dst, entries[start:])
	return flatMapValue(result)
}

// Keys returns all keys in tree traversal order.
func (v Value) Keys() []Value { return v.mapKeys() }

// MapMerge applies right in tree order. Replacements take the new key's
// spelling but retain their position in the left map's insertion order.
func (v Value) MapMerge(right Value) Value {
	if right.Len() == 0 {
		return v
	}
	var small [mapFlatLimit][2]Value
	// For a small patch to a much larger map, keep the untouched trie
	// branches shared rather than rebuilding the entire left side.
	if right.Len() == 1 || v.Len()/mapFlatLimit > right.Len() {
		for _, pair := range right.AppendPairs(small[:0]) {
			v = v.MapSet(pair[0], pair[1])
		}
		return v
	}
	pairs := small[:0]
	if n := v.Len() + right.Len(); n > len(small) {
		pairs = make([][2]Value, 0, n)
	}
	v.visitMapEntriesInInsertionOrder(func(entry mapEntry) {
		pairs = append(pairs, [2]Value{entry.key, entry.val})
	})
	return NewMap(right.AppendPairs(pairs))
}

// VisitMapKeysInInsertionOrder walks a map's keys in the order they were added.
func (v Value) VisitMapKeysInInsertionOrder(visit func(Value)) {
	v.visitMapEntriesInInsertionOrder(func(entry mapEntry) { visit(entry.key) })
}

func (v Value) visitMapEntriesInInsertionOrder(visit func(mapEntry)) {
	if v.n != 0 || v.goMap().index == nil {
		for _, entry := range v.flatEntries() {
			visit(entry.mapEntry)
		}
		return
	}
	m := v.goMap()
	for _, entry := range m.insertionIndexEntries() {
		visit(entry.mapEntry)
	}
}

// Pairs returns all key-value pairs in tree traversal order.
func (v Value) Pairs() [][2]Value { return v.mapPairsList() }

// VisitMapPairs walks key-value pairs in the same tree order as Pairs.
// Returning false from visit ends the walk.
func (v Value) VisitMapPairs(visit func(key, value Value) bool) {
	v.mapToastRoot().visitPairs(visit)
}

func (n *toastLookupNode) visitPairs(visit func(key, value Value) bool) bool {
	if n == nil {
		return true
	}
	return n.link[0].visitPairs(visit) && visit(n.entry.key, n.entry.val) && n.link[1].visitPairs(visit)
}

// AppendPairs appends the same pairs as Pairs, in the same order, to dst. It
// never builds or caches the map's lookup tree, so a reader that walks a map
// once (the database writer) leaves no tree attached to a long-lived value.
func (v Value) AppendPairs(dst [][2]Value) [][2]Value {
	count := v.Len()
	if count == 0 {
		return dst
	}
	start := len(dst)
	dst = slices.Grow(dst, count)
	if v.n != 0 {
		entries := v.flatMap().entries()
		for i := range entries {
			dst = append(dst, [2]Value{entries[i].key, entries[i].val})
		}
	} else {
		dst = v.goMap().appendStoredPairs(dst)
	}
	pairs := dst[start:]
	slices.SortFunc(pairs, func(a, b [2]Value) int { return toastMapCompare(a[0], b[0], false) })
	for i := 1; i < len(pairs); i++ {
		if toastMapCompare(pairs[i-1][0], pairs[i][0], false) >= 0 {
			// Two keys the tree order does not separate (two lists, which
			// MOO code cannot use as keys): toastLookupInsert keeps only the
			// first of them, so walk an uncached tree built the same way.
			var root *toastLookupNode
			if v.n != 0 {
				for _, entry := range v.flatMap().entries() {
					root = toastLookupInsert(root, entry.mapEntry)
				}
			} else {
				for _, entry := range v.goMap().insertionEntries() {
					root = toastLookupInsert(root, entry)
				}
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
	node := v.mapToastRoot()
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
	root := v.mapToastRoot()
	first, last = max(first, 1), min(last, root.subtreeSize())
	if first > last {
		return pairs
	}
	pairs = slices.Grow(pairs, last-first+1)
	return root.appendPairs(pairs, first, last)
}

// MapRangeByPosition copies an inclusive interval of tree positions into a
// new map. NewMap owns its entries, so short intervals can collect the pairs
// in stack storage before construction.
func (v Value) MapRangeByPosition(first, last int) Value {
	const stackPairs = 64
	if last-first >= stackPairs {
		return NewMap(v.AppendMapPairs(nil, first, last))
	}
	var pairs [stackPairs][2]Value
	return NewMap(v.AppendMapPairs(pairs[:0], first, last))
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
	root := v.mapToastRoot()
	keys = make([]Value, root.subtreeSize())
	return root.valueColumn(keys), keys
}

// MapValues returns a fresh slice of values in the same tree order as Pairs.
func (v Value) MapValues() []Value {
	return v.mapToastRoot().valueColumn(nil)
}

func (root *toastLookupNode) valueColumn(keys []Value) []Value {
	values := make([]Value, root.subtreeSize())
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
	visit(root)
	return values
}

// PairsInInsertionOrder returns all key-value pairs in raw insertion order,
// NOT tree-traversal order. Feeding these to NewMap reproduces the source
// map's insertion order exactly. Key order (Pairs, Keys) comes from the
// total order of toastMapCompare and does not depend on insertion order.
func (v Value) PairsInInsertionOrder() [][2]Value {
	if v.n != 0 {
		entries := v.flatMap().entries()
		pairs := make([][2]Value, len(entries))
		for i, e := range entries {
			pairs[i] = [2]Value{e.key, e.val}
		}
		return pairs
	}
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

// GetWithCase returns a map value with configurable string-key case handling.
// Use the canonical index when its result agrees with the ordered lookup.
func (v Value) GetWithCase(key Value, caseSensitive bool) (Value, bool) {
	if !caseSensitive && key.tag == int32(TYPE_STR) {
		return v.MapGet(key)
	}
	switch TypeCode(key.tag) {
	case TYPE_STR:
		if entry, ok := v.mapGetEntry(key); ok && entry.key.Str() == key.Str() {
			return entry.val, true
		}
		return None, false
	case TYPE_INT, TYPE_OBJ, TYPE_BOOL, TYPE_ANON, TYPE_WAIF:
		return v.MapGet(key)
	case TYPE_FLOAT:
		if key.IsNaN() {
			return None, false
		}
		return v.MapGet(key)
	case TYPE_ERR:
		if key.n <= uint64(E_INTRPT) && !v.hasMapLookupHazard(mapUnknownErrorKey) {
			return v.MapGet(key)
		}
	}
	return v.getWithCaseFromTree(key, caseSensitive)
}

// Exceptional entries can affect the tree search even for an ordinary query of
// that type. Keep that behavior. Large maps carry a conservative proof across
// updates; inline maps can check the same condition with a bounded scan.
type mapLookupHazard uint8

const (
	mapUnknownErrorKey mapLookupHazard = 1 << iota
	mapInvalidKey
	mapBoolKey
)

func mapKeyLookupHazard(key Value) mapLookupHazard {
	if key.tag < 0 || !IsValidMapKey(key) {
		return mapInvalidKey
	}
	switch key.Type() {
	case TYPE_BOOL:
		return mapBoolKey
	case TYPE_ERR:
		if key.n > uint64(E_INTRPT) {
			return mapUnknownErrorKey
		}
	}
	return 0
}

// MapStorageMatchesTree reports whether every stored pair can be counted
// independently. Exceptional keys can displace other entries in the tree.
func (v Value) MapStorageMatchesTree() bool {
	return !v.hasMapLookupHazard(mapUnknownErrorKey | mapInvalidKey)
}

func (v Value) hasMapLookupHazard(hazard mapLookupHazard) bool {
	if v.n == 0 {
		return v.goMap().lookupHazards&hazard != 0
	}
	for _, entry := range v.flatMap().entries() {
		if mapKeyLookupHazard(entry.key)&hazard != 0 {
			return true
		}
	}
	return false
}

func (v Value) getWithCaseFromTree(key Value, caseSensitive bool) (Value, bool) {
	root := v.mapToastRoot()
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
	root := v.mapToastRoot()
	if root == nil {
		return 0
	}
	if !IsValidMapKey(key) || key.Type() == TYPE_FLOAT || key.Type() == TYPE_ERR ||
		(key.Type() == TYPE_STR && (root.nonASCIIStringKey || strings.IndexFunc(key.Str(), func(r rune) bool { return r < ' ' || r == '~' || r >= 0x80 }) >= 0)) {
		// Range endpoints match by Equal. Unicode folding and escaped control
		// characters can match a key outside the tree search path. Extreme
		// error codes can also break search, and NaN equals no key.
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

// deleteKeyCheck is mapdelete()'s check of a key before the lookup. Toast
// raises E_TYPE only for a list or map key; its TYPE_NONE (Barn's Unbound,
// which ^ and $ push for an empty map) is no map's key, so it is not found,
// and neither is NaN, which Toast's compare() (utils.cc) never finds equal.
func deleteKeyCheck(key Value, validate bool) ErrorCode {
	if key.IsUnbound() || validate && key.IsNaNFloat() {
		return E_RANGE
	}
	if validate && !IsValidMapKey(key) {
		return E_TYPE
	}
	return E_NONE
}

// IsValidMapKey reports whether a value type is valid as a map key, both in
// the VM and as the key argument to mapdelete() and maphaskey().
func IsValidMapKey(v Value) bool {
	t := v.Type()
	return t == TYPE_INT || t == TYPE_FLOAT || t == TYPE_STR || t == TYPE_OBJ || t == TYPE_ANON || t == TYPE_ERR || t == TYPE_WAIF || t == TYPE_BOOL
}
