package store

import (
	"maps"

	"github.com/MongooseMoo/barn/types"
)

const readSetLinearMax = 32

// wideMapMin is the most entries a map may have held and still be reused as an
// ordinary one: walking or clearing it stays cheap.
const wideMapMin = 8 * readSetLinearMax

type readEntry[K comparable, V any] struct {
	key   K
	value V
}

// A slice owns its inline backing. A zero value (e.g. on renewal) goes
// straight to a map. A promoted set has no live entries in small.
//
// A map never shrinks, and walking or clearing one costs its capacity, not its
// length. wide is an earlier transaction's emptied map that is costly to walk.
// It stays untouched until this set outgrows small, and is then more itself.
type flatReads[K comparable, V any] struct {
	small []readEntry[K, V]
	more  map[K]V
	wide  *wideMap[K, V]
}

// room is the most entries m has held.
type wideMap[K comparable, V any] struct {
	m    map[K]V
	room int
}

// sparse reports that the wide map is far too large for the n entries it holds.
func (w *wideMap[K, V]) sparse(n int) bool { return w != nil && w.room >= 8*n }

// compact replaces a sparse wide map with one of its contents' size.
func (r *flatReads[K, V]) compact() {
	dst := make(map[K]V, len(r.more))
	maps.Copy(dst, r.more)
	r.more, r.wide = dst, nil
}

// takeStorage leaves prev without maps and keeps one, emptied, for r. A map
// that holds more than readerKeepLimit entries, or a wide one that prev barely
// used, goes to the garbage collector instead.
func (r *flatReads[K, V]) takeStorage(prev *flatReads[K, V]) {
	if prev.more != nil || prev.wide != nil {
		r.takeMap(prev)
	}
}

func (r *flatReads[K, V]) takeMap(prev *flatReads[K, V]) {
	m, w := prev.more, prev.wide
	prev.more, prev.wide = nil, nil
	r.more, r.wide = nil, nil
	n := len(m)
	switch {
	case m == nil:
		r.wide = w
	case n == 0 || n > readerKeepLimit || w.sparse(n):
	case w == nil && n <= wideMapMin:
		clear(m)
		r.more = m
	default:
		clear(m)
		if w == nil {
			w = new(wideMap[K, V])
		}
		w.m, w.room = m, max(w.room, n)
		r.wide = w
	}
}

func (r *flatReads[K, V]) len() int { return len(r.small) + len(r.more) }

func (r *flatReads[K, V]) get(k K) (V, bool) {
	for i := len(r.small) - 1; i >= 0; i-- {
		if r.small[i].key == k {
			return r.small[i].value, true
		}
	}
	v, ok := r.more[k]
	return v, ok
}

func (r *flatReads[K, V]) value(k K) V {
	v, _ := r.get(k)
	return v
}

// add is set, and reports whether k is new. It hashes k once.
func (r *flatReads[K, V]) add(k K, v V) bool {
	n := r.len()
	r.set(k, v)
	return r.len() != n
}

func (r *flatReads[K, V]) set(k K, v V) {
	if r.more != nil {
		r.more[k] = v
		return
	}
	for i := len(r.small) - 1; i >= 0; i-- {
		if r.small[i].key == k {
			r.small[i].value = v
			return
		}
	}
	if len(r.small) < cap(r.small) {
		r.small = append(r.small, readEntry[K, V]{k, v})
		return
	}
	if r.wide != nil {
		r.more = r.wide.m
	} else {
		r.more = make(map[K]V, 2*len(r.small))
	}
	for _, e := range r.small {
		r.more[e.key] = e.value
	}
	clear(r.small)
	r.small = nil
	r.more[k] = v
}

func (r *flatReads[K, V]) remove(k K) {
	if r.more != nil {
		delete(r.more, k)
		return
	}
	for i := range r.small {
		if r.small[i].key == k {
			last := len(r.small) - 1
			r.small[i] = r.small[last]
			r.small[last] = readEntry[K, V]{}
			r.small = r.small[:last]
			return
		}
	}
}

// Iterate backwards so a live rebind may remove the current mark.
func (r *flatReads[K, V]) all(yield func(K, V) bool) {
	for i := len(r.small) - 1; i >= 0; i-- {
		if !yield(r.small[i].key, r.small[i].value) {
			return
		}
	}
	if r.more != nil && r.wide.sparse(len(r.more)) {
		r.compact()
	}
	for k, v := range r.more {
		if !yield(k, v) {
			return
		}
	}
}

// carry copies dependencies into a newly opened snapshot. Never alias the
// previous view, which can be recycled once validation succeeds.
func (r *flatReads[K, V]) carry(src *flatReads[K, V]) {
	if src.len() == 0 {
		return
	}
	if r.more == nil && src.more == nil && cap(r.small) >= len(src.small) {
		r.small = append(r.small, src.small...)
		return
	}
	if r.more == nil && r.wide == nil {
		r.more = src.cloneMap()
		return
	}
	for k, v := range src.all {
		r.set(k, v)
	}
}

func (r *flatReads[K, V]) cloneMap() map[K]V {
	if len(r.small) == 0 {
		if r.more != nil && r.wide.sparse(len(r.more)) {
			r.compact()
		}
		return maps.Clone(r.more)
	}
	dst := make(map[K]V, len(r.small))
	for _, e := range r.small {
		dst[e.key] = e.value
	}
	return dst
}

// Only runtime slices own this storage. Standalone snapshots can remain
// accessible after Release (e.g. for a boundary renewal or diagnostics).
type sliceStorage struct {
	// A runtime attempt retains the first transaction for replay and row
	// bookkeeping. Renewals alternate between two other slots so the source
	// stays intact while a replacement validates and copies its reads.
	owner                                                                         *sliceStorage
	renewals                                                                      [2]*StoreTxn
	meta                                                                          txnMeta
	tx                                                                            StoreTxn
	scalar, existence, relationship, parents, children, properties, shapes, verbs [readSetLinearMax]readEntry[types.ObjID, uint64]
	location                                                                      [readSetLinearMax]readEntry[types.ObjID, locationRead]
	property                                                                      [readSetLinearMax]readEntry[propertyReadKey, uint64]
	access                                                                        [readSetLinearMax / 4]readEntry[propertyReadKey, propertyAccess]
	verb                                                                          [readSetLinearMax]readEntry[verbKey, uint64]
	objects                                                                       [readSetLinearMax]readEntry[types.ObjID, *Object]
}

func (slot *sliceStorage) bind() {
	tx := &slot.tx
	tx.scalarReads.small = slot.scalar[:0]
	tx.existenceReads.small = slot.existence[:0]
	tx.relationshipReads.small = slot.relationship[:0]
	tx.parentsReads.small = slot.parents[:0]
	tx.childrenReads.small = slot.children[:0]
	tx.locationReads.small = slot.location[:0]
	tx.propertyReads.small = slot.property[:0]
	tx.accessReads.small = slot.access[:0]
	tx.propertyScans.small = slot.properties[:0]
	tx.propertyShapeScans.small = slot.shapes[:0]
	tx.verbReads.small = slot.verb[:0]
	tx.verbScans.small = slot.verbs[:0]
	tx.objects.small = slot.objects[:0]
}

// BeginSliceSnapshot borrows a transaction until ReturnSliceSnapshot. Its
// sole owner must first detach it from VM, task and diagnostic callbacks.
// Release alone only unregisters the timestamp, as for ordinary snapshots.
func (s *Store) BeginSliceSnapshot(readOnlyHint bool) *StoreTxn {
	slot, _ := s.sliceSnapshots.Get().(*sliceStorage)
	if slot == nil {
		slot = new(sliceStorage)
	}
	slot.bind()
	slot.tx.slot = slot
	tx := s.beginSnapshot(&slot.tx, 0)
	tx.readOnlyMode = readOnlyHint && !tx.overlapsHold && !tx.sampleReadClocks &&
		tx.diag == nil && s.commitGate.ExclusiveGeneration()&1 == 0
	return tx
}

// BeginRuntimeSnapshot owns every replacement through one attempt or hook.
// Return only the original snapshot, after detaching its context.
func (s *Store) BeginRuntimeSnapshot(readOnlyHint bool) *StoreTxn {
	tx := s.BeginSliceSnapshot(readOnlyHint)
	tx.slot.owner = tx.slot
	return tx
}

// BeginSliceRenewal opens a new tracked view after a split prefix, a hot
// read or an irreversible boundary. Standalone callers own their snapshots
// individually and can still inspect them after Release.
func (tx *StoreTxn) BeginSliceRenewal() *StoreTxn {
	if tx.slot == nil || tx.slot.owner == nil {
		return tx.store.BeginSnapshot(0)
	}
	owner := tx.slot.owner
	for i, prior := range owner.renewals {
		if prior == nil || prior != tx && prior.released.Load() {
			owner.renewals[i] = nil
			prior.ReturnSliceSnapshot()
			next := tx.store.BeginSliceSnapshot(false)
			next.slot.owner = owner
			owner.renewals[i] = next
			return next
		}
	}
	panic("runtime slice has multiple active renewals")
}

// ReturnSliceSnapshot consumes the caller's last reference. It is separate
// from idempotent Release so renewal can still read the retired snapshot.
func (tx *StoreTxn) ReturnSliceSnapshot() {
	if tx == nil || tx.slot == nil {
		return
	}
	tx.Release()
	s, slot := tx.store, tx.slot
	if slot.owner == slot {
		for i, next := range slot.renewals {
			slot.renewals[i] = nil
			next.ReturnSliceSnapshot()
		}
	}
	slot.owner = nil
	slot.reset()
	s.sliceSnapshots.Put(slot)
}

// RequireReadTracking refuses a dependency or effect that cannot serialize
// at readTS alone. The engine reruns this attempt with full tracking.
func (tx *StoreTxn) RequireReadTracking() bool {
	if tx == nil || !tx.readOnlyMode {
		return false
	}
	tx.readOnlyEscalated = true
	tx.validationFail = true
	return true
}

func (tx *StoreTxn) ReadOnlyFallback() bool { return tx != nil && tx.readOnlyEscalated }

func (tx *StoreTxn) WriteFree() bool {
	return !tx.readOnlyEscalated && !tx.hasObjectWrites() && !tx.taskWrites.have &&
		!tx.externalRead && !tx.liveMutated && !tx.gateExempt
}

func (slot *sliceStorage) reset() {
	tx := &slot.tx
	// Only object images and property keys contain pointers. Promotion
	// and live view disposal clear their inline entries before dropping
	// the slice. Numeric marks are overwritten as the next view grows.
	clear(tx.objects.small)
	clear(tx.propertyReads.small)
	clear(tx.accessReads.small)
	if tx.readOnlyMode && tx.meta == nil && tx.verbResolve == nil && tx.objects.more == nil && tx.objects.wide == nil {
		*tx = StoreTxn{}
		return
	}
	var next StoreTxn
	next.takeStorage(tx)
	*tx = StoreTxn{}
	tx.objectReadSet = next.objectReadSet
	tx.objects = next.objects
	tx.verbResolve = next.verbResolve
}
