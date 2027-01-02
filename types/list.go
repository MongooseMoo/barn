package types

import (
	"sync/atomic"
	"unsafe"
)

// sliceList is the heap payload behind a TYPE_LIST Value.
//
// byteSize atomically caches cachedValueBytes(list); zero means "not yet computed".
// Normal list sizes are positive. An overflowed zero size is safe to recompute.
//
// watermark enables amortized-O(1) append without copying, safely under value
// sharing (MOO lists are immutable values, but several sliceList headers can
// share one backing array). It points to the exclusive append frontier in the
// backing array, shared by every header viewing that array. A header may append
// in place only when its own length equals the frontier (i.e. nobody has
// appended past it), the backing has spare capacity, and it atomically claims
// the next slot. It then writes the previously-uncommitted slot and returns a
// NEW header — never mutating its own (possibly aliased) header. A nil watermark
// always copies. Append and Concat may give their result an append frontier.
type sliceList struct {
	elements  []Value
	byteSize  atomic.Int64
	watermark *atomic.Int64
	// finalizableInitial is a constructor-supplied proof, immutable after
	// publication. Unknown proofs are resolved through the atomic cache.
	finalizableInitial int8
	finalizable        atomic.Int32
}

// Tri-state cache for "may this container hold a finalizable value".
const (
	finalizableUnknown int8 = iota // not yet computed
	finalizableNone                // proven free of anon/WAIF references
	finalizableMaybe               // holds (or may hold) an anon/WAIF reference
)

// The inline encoding leaves the zero value available for ordinary scalars.
const valueContainsFinalizers = uint8(finalizableMaybe ^ finalizableNone)

// finalizableAfterAdd combines a container's cached state with a value being
// added to it. Adding can never remove a taint, so a tainted container stays
// tainted and any finalizable value taints the result; a clean container
// stays clean when the value is clean; otherwise the answer is unknown.
// Callers pass a resolved state (finalizableState), never the raw field.
func finalizableAfterAdd(container int8, v Value) int8 {
	if container == finalizableMaybe || v.MayHoldFinalizable() {
		return finalizableMaybe
	}
	if container == finalizableNone {
		return finalizableNone
	}
	return finalizableUnknown
}

// finalizableAfterRemove is the state after elements were removed: a clean
// container stays clean; anything else must be recomputed.
func finalizableAfterRemove(container int8) int8 {
	if container == finalizableNone {
		return finalizableNone
	}
	return finalizableUnknown
}

// MayHoldFinalizable reports whether v is, or transitively contains, an
// anonymous object or WAIF reference. Scalars answer in O(1); lists and maps
// cache the answer per header and propagate it through append/set/concat so
// hot paths that overwrite plain data never rescan it.
func (v Value) MayHoldFinalizable() bool {
	return v.finalization == valueContainsFinalizers ||
		v.finalization != 0 && v.containerMayHoldFinalizable()
}

// CouldHoldFinalizable reads the proof supplied at construction. Cold
// collections are candidates until MayHoldFinalizable inspects their contents.
func (v Value) CouldHoldFinalizable() bool { return v.finalization != 0 }

// Keep container cache resolution out of the scalar path so callers scanning
// plain frame locals can inline the tag check.
func (v Value) containerMayHoldFinalizable() bool {
	switch TypeCode(v.tag) {
	case TYPE_LIST:
		return v.sliceList().mayHoldFinalizable()
	case TYPE_MAP:
		return v.mapMayHoldFinalizable()
	}
	return false
}

// cachedFinalizableState reads the immutable initial proof or its atomic cache
// without triggering a scan. It also exposes the unknown state to tests.
func (s *sliceList) cachedFinalizableState() int8 {
	if s.finalizableInitial != finalizableUnknown {
		return s.finalizableInitial
	}
	return int8(s.finalizable.Load() & listFinalizableMask)
}

// The finalizable word keeps the cached finalizable state in its low byte and
// separate self-equality proofs above it.
const (
	listFinalizableMask int32 = 0xff
	listStrictSelfEqual int32 = 1 << 8
	listSelfEqual       int32 = 1 << 9
)

// StrictSelfEqualProven reports whether this list has already compared equal
// to itself under strict (equal()) equality. Equality is not inferred from
// identity alone, since an element can be NaN.
func (v Value) StrictSelfEqualProven() bool {
	return v.sliceList().finalizable.Load()&listStrictSelfEqual != 0
}

// ProveStrictSelfEqual records a successful strict self-comparison. Lists are
// immutable, so the proof stays valid.
func (v Value) ProveStrictSelfEqual() {
	v.sliceList().finalizable.Or(listStrictSelfEqual)
}

// finalizableState resolves unknown metadata with an immutable scan. Derived
// headers must start from this resolved state: propagating only the initial
// unknown proof can make repeated append-and-assignment chains scan O(n^2).
func (s *sliceList) finalizableState() int8 {
	if state := s.cachedFinalizableState(); state != finalizableUnknown {
		return state
	}
	state := finalizableNone
	if listElementsMayHoldFinalizable(s.elements) {
		state = finalizableMaybe
	}
	// Concurrent cold readers may duplicate this immutable scan. They publish
	// the same result without making unrelated lists wait for one another.
	s.finalizable.Or(int32(state))
	return state
}

func listElementsMayHoldFinalizable(elements []Value) bool {
	for _, element := range elements {
		if element.MayHoldFinalizable() {
			return true
		}
	}
	return false
}

func (s *sliceList) mayHoldFinalizable() bool {
	return s.finalizableState() == finalizableMaybe
}

// newSliceList wraps elements with an uncomputed size cache (filled lazily).
func newSliceList(elements []Value) *sliceList {
	return &sliceList{elements: elements}
}

// newSliceListSized wraps elements with a known, pre-computed size cache. Used
// on the append/concat hot path so size accounting stays O(1) per operation.
func newSliceListSized(elements []Value, byteSize int) *sliceList {
	s := &sliceList{elements: elements}
	s.byteSize.Store(int64(byteSize))
	return s
}

// listValue boxes a sliceList into a Value.
func listValue(sl *sliceList) Value {
	return Value{tag: int32(TYPE_LIST), ref: unsafe.Pointer(sl), finalization: uint8(sl.finalizableInitial ^ finalizableNone)}
}

func (s *sliceList) Len() int {
	return len(s.elements)
}

// byteSizeOf resolves the cached ValueBytes of the immutable list. Concurrent
// cold readers may duplicate the scan and atomically publish the same result.
func (s *sliceList) byteSizeOf() int {
	if size := s.byteSize.Load(); size != 0 {
		return int(size)
	}
	size := listVarOverhead
	for _, e := range s.elements {
		size += cachedValueBytes(e)
	}
	s.byteSize.Store(int64(size))
	return size
}

// get returns the 1-based element, or None when out of bounds (the old
// representation returned a nil Value here).
func (s *sliceList) get(i int) Value {
	if i < 1 || i > len(s.elements) {
		return None
	}
	return s.elements[i-1]
}

func (s *sliceList) set(i int, v Value) *sliceList {
	if i < 1 || i > len(s.elements) {
		return s // Out of bounds - return unchanged
	}
	var out *sliceList
	if len(s.elements) == 2 {
		out = newSliceList2(s.elements[0], s.elements[1])
	} else {
		newElems := make([]Value, len(s.elements))
		copy(newElems, s.elements)
		out = newSliceList(newElems)
	}
	out.elements[i-1] = v
	if size := s.byteSize.Load(); size > 0 {
		out.byteSize.Store(size - int64(cachedValueBytes(s.elements[i-1])) + int64(cachedValueBytes(v)))
	}
	fin := s.finalizableState()
	if fin == finalizableMaybe && s.elements[i-1].MayHoldFinalizable() {
		fin = finalizableUnknown
	}
	out.finalizableInitial = finalizableAfterAdd(fin, v)
	return out
}

func (s *sliceList) append(v Value) *sliceList {
	n := len(s.elements)
	bs := s.byteSizeOf() + cachedValueBytes(v)
	fin := s.finalizableState()
	tailFinalizable := v.MayHoldFinalizable()
	if tailFinalizable {
		fin = finalizableMaybe
	}

	// In-place fast path: this header owns the frontier of the backing array
	// (its length equals the frontier) and there is spare capacity.
	// A retained prefix must not keep a finalizable suffix alive.
	if !tailFinalizable && s.watermark != nil && cap(s.elements) > n &&
		s.watermark.CompareAndSwap(int64(n), int64(n+1)) {
		extended := s.elements[:n+1]
		extended[n] = v
		out := newSliceListSized(extended, bs)
		out.watermark = s.watermark
		out.finalizableInitial = fin
		return out
	}

	// Store the common two-element literal in one allocation.
	if n == 1 {
		out := newSliceList2(s.elements[0], v)
		out.byteSize.Store(int64(bs))
		out.finalizableInitial = fin
		return out
	}
	// Copy path. Another header already appended past this one, so this list
	// is a shared prefix that a caller is branching from (x = listappend(l, v)
	// with l kept): copy at the exact size, as Toast's doinsert does for a
	// shared list. The fresh watermark makes the copy own its frontier, so a
	// further append from it takes the growth path below and stays amortized.
	// Otherwise reallocate with amortized growth (the [:n:n] cap forces a copy
	// rather than touching s's backing).
	var newElems []Value
	if s.watermark != nil && s.watermark.Load() != int64(n) {
		newElems = make([]Value, n+1)
		copy(newElems, s.elements)
		newElems[n] = v
	} else {
		newElems = append(s.elements[:n:n], v)
	}
	wm := new(atomic.Int64)
	wm.Store(int64(n + 1))
	out := newSliceListSized(newElems, bs)
	out.watermark = wm
	out.finalizableInitial = fin
	return out
}

func (s *sliceList) slice(start, end int) *sliceList {
	if start < 1 {
		start = 1
	}
	if end > len(s.elements) {
		end = len(s.elements)
	}
	if start > end {
		return emptyList
	}
	n := end - start + 1
	capacity := n
	// Dropping the front is the first half of {@l[2..$], x}. Let the
	// first append claim one spare slot under the usual alias rules.
	if start == 2 && end == len(s.elements) {
		capacity++
	}
	newElems := make([]Value, n, capacity)
	copy(newElems, s.elements[start-1:end])
	out := newSliceList(newElems)
	if capacity > n {
		out.watermark = new(atomic.Int64)
		out.watermark.Store(int64(n))
		if size := s.byteSize.Load(); size > 0 {
			out.byteSize.Store(size - int64(cachedValueBytes(s.elements[0])))
		}
	}
	// A derived slice from a cold list needs a resolved proof. Scan only
	// the selected elements, since the source can be much larger.
	state := s.cachedFinalizableState()
	out.finalizableInitial = finalizableAfterRemove(state)
	if state == finalizableUnknown {
		out.finalizableInitial = out.finalizableState()
	}
	return out
}

func (s *sliceList) equal(other *sliceList) bool {
	if s == other && s.finalizable.Load()&listSelfEqual != 0 {
		return true
	}
	if len(s.elements) != len(other.elements) {
		return false
	}
	for i := range s.elements {
		a, b := s.elements[i], other.elements[i]
		if TypeCode(a.tag) == TYPE_INT && TypeCode(b.tag) == TYPE_INT && a.n == b.n {
			continue
		}
		// A shared string header or the same inline byte window proves
		// equality. Keep the normal folded comparison for distinct strings.
		if TypeCode(a.tag) == TYPE_STR && b.tag == a.tag && a.ref == b.ref && a.n == b.n {
			continue
		}
		if !a.Equal(b) {
			return false
		}
	}
	if s == other {
		s.finalizable.Or(listSelfEqual)
	}
	return true
}

// ---- constructors ------------------------------------------------------

// WithPermutedElements takes ownership of elements, an exact permutation of v's
// list elements. Reordering preserves the byte size and finalization metadata.
func (v Value) WithPermutedElements(elements []Value) Value {
	source := v.sliceList()
	result := newSliceListSized(elements, int(source.byteSize.Load()))
	result.finalizableInitial = source.cachedFinalizableState()
	return listValue(result)
}

// NewList creates a list value.
func NewList(elements []Value) Value {
	if len(elements) == 0 {
		return NewEmptyList()
	}
	list := newSliceList(elements)
	list.proveShortFinalizable()
	return listValue(list)
}

// proveShortFinalizable records, for a list of at most two elements, whether
// any element could hold a finalizable value; longer lists resolve it lazily.
func (s *sliceList) proveShortFinalizable() {
	if len(s.elements) > 2 {
		return
	}
	state := finalizableNone
	for _, value := range s.elements {
		if value.CouldHoldFinalizable() {
			state = finalizableUnknown
			break
		}
	}
	s.finalizableInitial = state
}

// AppendListRows appends to dst one list for each consecutive run of width
// values, as NewList would build it from that run. The lists take ownership of
// values as their shared backing array, each limited to its own run so an
// append copies, and their headers are allocated in one block.
func AppendListRows(dst, values []Value, width int) []Value {
	if width <= 0 || len(values) < width {
		return dst
	}
	return appendRows(dst, make([]sliceList, len(values)/width), values, width)
}

// appendRows fills one header per row from consecutive runs of width values.
func appendRows(dst []Value, headers []sliceList, values []Value, width int) []Value {
	for i := range headers {
		low, high := i*width, (i+1)*width
		headers[i].elements = values[low:high:high]
		headers[i].proveShortFinalizable()
		dst = append(dst, listValue(&headers[i]))
	}
	return dst
}

// NewListOfRows returns a list holding one list per consecutive run of width
// values (as AppendListRows builds them) followed by tail. It takes ownership
// of values; when the spare capacity of values can hold the outer list's
// elements they are stored there, so a caller that reserves it allocates the
// values once. Every list header is allocated in one block.
func NewListOfRows(values []Value, width int, tail ...Value) Value {
	rows := 0
	if width > 0 {
		rows = len(values) / width
	}
	n := rows + len(tail)
	if n == 0 {
		return NewEmptyList()
	}
	elements := values[len(values):cap(values)]
	if len(elements) >= n {
		elements = elements[:0:n]
	} else {
		elements = make([]Value, 0, n)
	}
	headers := make([]sliceList, rows+1)
	elements = appendRows(elements, headers[:rows], values, width)
	outer := &headers[rows]
	outer.elements = append(elements, tail...)
	outer.proveShortFinalizable()
	return listValue(outer)
}

// NewByteList expands raw bytes into MOO integers. Each element has
// a fixed size and cannot hold a finalizable reference.
func NewByteList[S ~string | ~[]byte](data S) Value {
	if len(data) == 0 {
		return NewEmptyList()
	}
	elements := make([]Value, len(data))
	for i := 0; i < len(data); i++ {
		elements[i] = NewInt(int64(data[i]))
	}
	list := newSliceListSized(elements, listVarOverhead+len(data)*valueVarSize)
	list.finalizableInitial = finalizableNone
	return listValue(list)
}

// NewObjectList creates a list of numbered object values.
func NewObjectList(ids []ObjID) Value {
	switch len(ids) {
	case 0:
		return NewEmptyList()
	case 1:
		list := NewSingletonList(NewObj(ids[0]))
		list.sliceList().byteSize.Store(listVarOverhead + valueVarSize)
		return list
	case 2:
		list := newSliceList2(NewObj(ids[0]), NewObj(ids[1]))
		list.byteSize.Store(listVarOverhead + 2*valueVarSize)
		return listValue(list)
	}
	elements := make([]Value, len(ids))
	for i, id := range ids {
		elements[i] = NewObj(id)
	}
	list := newSliceListSized(elements, listVarOverhead+len(ids)*valueVarSize)
	list.finalizableInitial = finalizableNone
	return listValue(list)
}

// NewSingletonList stores the header and its one immutable element together.
func NewSingletonList(element Value) Value {
	holder := struct {
		list    sliceList
		element [1]Value
	}{element: [1]Value{element}}
	holder.list.elements = holder.element[:]
	if !element.CouldHoldFinalizable() {
		holder.list.finalizableInitial = finalizableNone
	}
	return listValue(&holder.list)
}

// NewList2 stores the header and its two immutable elements together.
func NewList2(first, second Value) Value {
	return listValue(newSliceList2(first, second))
}

// NewSmallList copies up to six literal elements into the list allocation.
func NewSmallList(values []Value) Value {
	holder := new(struct {
		list     sliceList
		elements [6]Value
	})
	holder.list.elements = holder.elements[:len(values):len(values)]
	copy(holder.list.elements, values)
	holder.list.finalizableInitial = finalizableNone
	for _, value := range values {
		if value.CouldHoldFinalizable() {
			holder.list.finalizableInitial = finalizableUnknown
			break
		}
	}
	return listValue(&holder.list)
}

func newSliceList2(first, second Value) *sliceList {
	holder := struct {
		list     sliceList
		elements [2]Value
	}{elements: [2]Value{first, second}}
	holder.list.elements = holder.elements[:]
	if !first.CouldHoldFinalizable() && !second.CouldHoldFinalizable() {
		holder.list.finalizableInitial = finalizableNone
	}
	return &holder.list
}

// NewList3 stores the header and its three immutable elements together.
func NewList3(first, second, third Value) Value {
	holder := struct {
		list     sliceList
		elements [3]Value
	}{elements: [3]Value{first, second, third}}
	return inlineListValue(&holder.list, holder.elements[:])
}

// NewList4 stores the header and its four immutable elements together.
func NewList4(first, second, third, fourth Value) Value {
	holder := struct {
		list     sliceList
		elements [4]Value
	}{elements: [4]Value{first, second, third, fourth}}
	return inlineListValue(&holder.list, holder.elements[:])
}

// NewList9 stores the header and its nine immutable elements together.
func NewList9(elements [9]Value) Value {
	holder := struct {
		list     sliceList
		elements [9]Value
	}{elements: elements}
	return inlineListValue(&holder.list, holder.elements[:])
}

func inlineListValue(list *sliceList, elements []Value) Value {
	list.elements = elements
	for _, item := range elements {
		if item.CouldHoldFinalizable() {
			return listValue(list)
		}
	}
	list.finalizableInitial = finalizableNone
	return listValue(list)
}

// emptyList is the one empty list header every empty list value shares. Its
// size and finalizable state are set here and never change, and appending to
// it copies (it has no watermark), so sharing it is indistinguishable from
// allocating a fresh one.
var emptyList = func() *sliceList {
	sl := newSliceListSized([]Value{}, listVarOverhead)
	sl.finalizableInitial = finalizableNone
	return sl
}()

// NewEmptyList returns an empty list value.
func NewEmptyList() Value {
	return listValue(emptyList)
}

// ---- Value-level list API (list-typed methods keep their natural names) --

// SetIndex uses Value.Equal semantics, including case folding and no
// int/float promotion, independently of is_member's runtime option.
func (list Value) SetIndex(value Value) int {
	if value.Type() == TYPE_STR {
		return list.ListIndexOfString(value.Str(), false)
	}
	if i, ok := list.ListIndexOfScalar(value, false); ok {
		return i
	}
	for i, item := range list.Elements() {
		if item.Equal(value) {
			return i + 1
		}
	}
	return 0
}

// ListIndexOfScalar finds the first equal scalar in a list. The second result
// reports whether the needle was handled. Numeric promotion and mixed
// Boolean/integer equality stay with the caller for needles they can affect.
func (v Value) ListIndexOfScalar(needle Value, promote bool) (int, bool) {
	switch TypeCode(needle.tag) {
	case TYPE_INT:
		if promote || needle.n <= 1 {
			return 0, false
		}
	case TYPE_FLOAT:
		if promote {
			return 0, false
		}
		f := needle.Float()
		for i, item := range v.Elements() {
			if TypeCode(item.tag) == TYPE_FLOAT && item.Float() == f {
				return i + 1, true
			}
		}
		return 0, true
	case TYPE_OBJ, TYPE_ERR, TYPE_ANON:
	default:
		return 0, false
	}
	for i, item := range v.Elements() {
		if item.tag == needle.tag && item.n == needle.n {
			return i + 1, true
		}
	}
	return 0, true
}

// Get returns the 1-based list element, or None if out of bounds.
func (v Value) Get(index int) Value {
	if v.n != 0 {
		return v.indexedList().get(index)
	}
	return v.denseList().get(index)
}

// Set returns a new list with the 1-based element set (COW).
func (v Value) Set(index int, value Value) Value {
	length := v.listLength()
	if index < 1 || index > length {
		return v
	}
	if v.n != 0 {
		return v.setIndexedList(index, value)
	}
	base := v.denseList()
	if length < 8 || value.MayHoldFinalizable() || v.MayHoldFinalizable() {
		return listValue(base.set(index, value))
	}
	previous := base.get(index)
	if previous == value {
		return v
	}
	if !previous.IsInt() {
		// Do not keep a displaced reference alive under the replacement.
		base = base.set(index, NewInt(0))
	}
	return base.setListSlot(index, value)
}

// ListEdits allocates short, immutable list versions together. Every Set
// takes fresh slots. Retaining one result can keep its page alive, so never
// put references to other pages (or arbitrary heap values) on the page.
// A writer belongs to one interpreter. Results may be shared freely.
type ListEdits struct{ page *listEditPage }

type listEditPage struct {
	headers    [20]sliceList
	values     [40]Value
	next, used int
	size       int
}

// Set performs one 1-based list edit. As with Value.Set the input stays
// intact. Invalid indexes, quota failures and values needing the task's
// finalizer-aware size check decline the instruction.
func (e *ListEdits) Set(base Value, index int, value Value, limit int) (Value, bool) {
	if index < 1 || base.MayHoldFinalizable() || value.MayHoldFinalizable() {
		return None, false
	}
	if base.n == 0 {
		items := base.denseList().elements
		if index > len(items) {
			return None, false
		}
		if len(items) < 8 {
			p := e.page
			if p == nil || p.next == len(p.headers) || p.used+len(items) > len(p.values) {
				p = new(listEditPage)
				e.page = p
			}
			// A child just built in this page may be stored in its parent.
			size := listVarOverhead
			if value.ref != nil {
				if value.Type() != TYPE_LIST || p.next == 0 || value.ref != unsafe.Pointer(&p.headers[p.next-1]) {
					goto ordinary
				}
				size += p.size
			} else if value.IsInt() {
				size += valueVarSize
			} else {
				size += cachedValueBytes(value)
			}
			end := p.used + len(items)
			dst := p.values[p.used:end:end]
			for i, v := range items {
				if i == index-1 {
					continue
				}
				if v.ref != nil {
					goto ordinary
				}
				if v.IsInt() {
					size += valueVarSize
				} else {
					size += cachedValueBytes(v)
				}
				dst[i] = v
			}
			if limit > 0 && size > limit {
				return None, false
			}
			dst[index-1] = value
			s := &p.headers[p.next]
			p.next++
			p.used, p.size = end, size
			s.elements = dst
			s.finalizableInitial = finalizableNone
			return listValue(s), true
		}
	} else if index > base.listLength() {
		return None, false
	}
ordinary:
	v := base.Set(index, value)
	return v, limit <= 0 || ValueBytes(v) <= limit
}

// Append returns a new list with value appended (COW).
func (v Value) Append(value Value) Value {
	return listValue(v.sliceList().append(value))
}

// ListBatch reserves a suffix once per batch. No published prefix can
// access the suffix, and the batch cannot edit a published element. Copies
// share the reservation and are all invalidated by Freeze.
type ListBatch struct{ state *listBatchState }

type listBatchState struct {
	elements    []Value
	watermark   *atomic.Int64
	size, limit int
}

// BeginListBatch accepts only lists whose quota needs no mutable WAIF state.
func (v Value) BeginListBatch(count int) (ListBatch, bool) {
	if v.Type() != TYPE_LIST || v.MayHoldFinalizable() || count <= 0 {
		return ListBatch{}, false
	}
	left := v.sliceList()
	n := len(left.elements)
	needed := n + count
	if needed < n {
		return ListBatch{}, false
	}
	b := &listBatchState{elements: left.elements, watermark: left.watermark, size: left.byteSizeOf(), limit: needed}
	if b.watermark == nil || cap(b.elements) < needed || !b.watermark.CompareAndSwap(int64(n), int64(needed)) {
		// Leave room for future batches, without allocating for the loop's
		// full (possibly unbounded) trip count.
		b.elements = make([]Value, n, max(needed, n*2))
		copy(b.elements, left.elements)
		b.watermark = new(atomic.Int64)
	}
	return ListBatch{b}, true
}

// Append checks the exact quota before consuming a reserved slot. Only
// nonfinalizable values may share a backing array with an older prefix.
func (b ListBatch) Append(v Value, limit int) bool {
	s := b.state
	if s == nil || len(s.elements) >= s.limit || v.MayHoldFinalizable() {
		return false
	}
	size := s.size + cachedValueBytes(v)
	if limit > 0 && size > limit {
		return false
	}
	s.elements = append(s.elements, v)
	s.size = size
	return true
}

// Freeze publishes the completed suffix, giving back unused capacity if a
// guard interrupted the batch.
func (b ListBatch) Freeze() Value {
	s := b.state
	if s == nil || s.watermark == nil {
		return None
	}
	out := newSliceListSized(s.elements, s.size)
	out.finalizableInitial = finalizableNone
	out.watermark = s.watermark
	out.watermark.Store(int64(len(s.elements)))
	*s = listBatchState{}
	return listValue(out)
}

// Elements returns the backing element slice (for iteration; do not mutate).
func (v Value) Elements() []Value { return v.sliceList().elements }

// Reverse returns the list in reverse order without modifying the source.
func (v Value) Reverse() Value {
	source := v.sliceList()
	n := len(source.elements)
	if n <= 1 {
		return v
	}
	elements := make([]Value, n)
	for i, element := range source.elements {
		elements[n-1-i] = element
	}
	// Reordering keeps both cached properties valid, including a cold cache.
	result := newSliceListSized(elements, int(source.byteSize.Load()))
	result.finalizableInitial = source.cachedFinalizableState()
	return listValue(result)
}

// ByteSize returns the cached structural size of the list, excluding mutable
// WAIF slot values. Use ValueBytes or a ValueSizer to include those values.
func (v Value) ByteSize() int {
	if v.n != 0 {
		return v.indexedList().byteSizeOf()
	}
	return v.denseList().byteSizeOf()
}

// Concat returns a new list with all elements of other appended (COW). When
// either side is empty the result equals the other side, and lists are
// immutable, so that side is returned as is.
func (v Value) Concat(other Value) Value {
	left, right := v.sliceList(), other.sliceList()
	if len(left.elements) == 0 {
		return other
	}
	if len(right.elements) == 0 {
		return v
	}
	return left.concat(right.elements, right.byteSizeOf()-listVarOverhead, right.finalizableState())
}

func (left *sliceList) concat(tail []Value, tailBytes int, tailFinalizable int8) Value {
	a := left.elements
	n := len(a)
	needed := n + len(tail)
	watermark := left.watermark
	fa := left.finalizableState()
	var elements []Value
	// A retained prefix would keep references in its backing array alive even
	// beyond its own length. Give a finalizable suffix independent storage.
	if tailFinalizable == finalizableNone && watermark != nil && cap(a) >= needed &&
		watermark.CompareAndSwap(int64(n), int64(needed)) {
		elements = a[:needed]
		copy(elements[n:], tail)
	} else {
		// Force append to copy the prefix into a backing array with growth room.
		elements = append(a[:n:n], tail...)
		watermark = new(atomic.Int64)
		watermark.Store(int64(needed))
	}
	out := newSliceListSized(elements, left.byteSizeOf()+tailBytes)
	out.watermark = watermark
	switch {
	case fa == finalizableMaybe || tailFinalizable == finalizableMaybe:
		out.finalizableInitial = finalizableMaybe
	case fa == finalizableNone && tailFinalizable == finalizableNone:
		out.finalizableInitial = finalizableNone
	}
	return listValue(out)
}

// InsertAt returns a new list with value inserted at the 1-based index (COW).
func (v Value) InsertAt(index int, value Value) Value {
	source := v.sliceList()
	elements := source.elements
	if index < 1 {
		index = 1
	}
	if index > len(elements) {
		return v.Append(value)
	}
	newElems := make([]Value, len(elements)+1)
	idx0 := index - 1
	copy(newElems[:idx0], elements[:idx0])
	newElems[idx0] = value
	copy(newElems[idx0+1:], elements[idx0:])
	out := newSliceList(newElems)
	if size := int(source.byteSize.Load()); size > 0 {
		out.byteSize.Store(int64(size + cachedValueBytes(value)))
	}
	out.finalizableInitial = finalizableAfterAdd(source.finalizableState(), value)
	return listValue(out)
}

// DeleteAt returns a new list with the 1-based element removed (COW).
func (v Value) DeleteAt(index int) Value {
	source := v.sliceList()
	elements := source.elements
	if index < 1 || index > len(elements) {
		return v // Out of bounds - unchanged
	}
	if len(elements) == 1 {
		return NewEmptyList()
	}
	newElems := make([]Value, len(elements)-1)
	idx0 := index - 1
	copy(newElems[:idx0], elements[:idx0])
	copy(newElems[idx0:], elements[idx0+1:])
	out := newSliceList(newElems)
	if size := int(source.byteSize.Load()); size > 0 {
		out.byteSize.Store(int64(size - cachedValueBytes(elements[idx0])))
	}
	out.finalizableInitial = finalizableAfterRemove(source.finalizableState())
	return listValue(out)
}

// Slice returns a new list of elements from start to end (1-based, inclusive).
func (v Value) Slice(start, end int) Value {
	return listValue(v.sliceList().slice(start, end))
}

// ReplaceListRange keeps the first prefixLen elements and those starting at
// suffixStart (a zero-based offset), with replacement between them. The
// caller supplies valid offsets. The kept regions can overlap.
func (v Value) ReplaceListRange(prefixLen, suffixStart int, replacement Value) Value {
	base := v.sliceList()
	if prefixLen == 0 && suffixStart == len(base.elements) {
		return replacement
	}
	if prefixLen == len(base.elements) && suffixStart == prefixLen &&
		(replacement.Len() == 0 || prefixLen+replacement.Len() > 3) {
		return v.Concat(replacement)
	}
	insert := replacement.sliceList()
	return base.replaceRange(prefixLen, suffixStart, insert.elements, insert)
}

// ReplaceListRangeWithIntPair replaces part of a list without allocating the
// temporary list for the two integer replacements. The caller retains at least
// one element of the base list and has already checked the pair's quota.
func (v Value) ReplaceListRangeWithIntPair(prefixLen, suffixStart int, first, second int64) Value {
	base := v.sliceList()
	elements := []Value{NewInt(first), NewInt(second)}
	if prefixLen > 1 && prefixLen == len(base.elements) && suffixStart == prefixLen {
		return base.concat(elements, 2*valueVarSize, finalizableNone)
	}
	return base.replaceRange(prefixLen, suffixStart, elements, nil)
}

// A nil insert means elements contains two integers without a list header.
func (base *sliceList) replaceRange(prefixLen, suffixStart int, elements []Value, insert *sliceList) Value {
	prefix, suffix := base.elements[:prefixLen], base.elements[suffixStart:]
	kept := len(prefix) + len(suffix)
	length := kept + len(elements)
	if length == 2 {
		var values [2]Value
		n := copy(values[:], prefix)
		n += copy(values[n:], elements)
		copy(values[n:], suffix)
		// Resolve only the retained values, without scanning a cold source.
		out := newSliceList2(values[0], values[1])
		out.byteSizeOf()
		out.finalizableState()
		return listValue(out)
	}
	var out *sliceList
	if length == 3 {
		holder := new(struct {
			list     sliceList
			elements [3]Value
		})
		holder.list.elements = holder.elements[:]
		out = &holder.list
	} else {
		out = newSliceList(make([]Value, length))
	}
	n := copy(out.elements, prefix)
	n += copy(out.elements[n:], elements)
	copy(out.elements[n:], suffix)

	size := listVarOverhead + 2*valueVarSize
	if insert != nil {
		size = insert.byteSizeOf()
	}
	cachedBaseSize := int(base.byteSize.Load())
	if removed := suffixStart - prefixLen; removed >= 0 && removed <= kept && cachedBaseSize != 0 {
		size += cachedBaseSize - listVarOverhead
		for _, element := range base.elements[prefixLen:suffixStart] {
			size -= cachedValueBytes(element)
		}
	} else {
		for _, element := range prefix {
			size += cachedValueBytes(element)
		}
		for _, element := range suffix {
			size += cachedValueBytes(element)
		}
	}
	out.byteSize.Store(int64(size))
	if insert != nil && insert.mayHoldFinalizable() {
		out.finalizableInitial = finalizableMaybe
	} else if base.cachedFinalizableState() == finalizableNone {
		out.finalizableInitial = finalizableNone
	} else if suffixStart-prefixLen > kept {
		// Removing most of the base leaves fewer values to inspect than
		// resolving its metadata. References in the discarded range do not
		// contribute to the result's finalization proof.
		out.finalizableInitial = finalizableNone
		if listElementsMayHoldFinalizable(prefix) || listElementsMayHoldFinalizable(suffix) {
			out.finalizableInitial = finalizableMaybe
		}
	} else if !base.mayHoldFinalizable() {
		out.finalizableInitial = finalizableNone
	}
	return listValue(out)
}
