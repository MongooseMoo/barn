package store

import (
	"maps"

	"github.com/MongooseMoo/barn/types"
)

const readSetLinearMax = 32

type readEntry[K comparable, V any] struct {
	key   K
	value V
}

// A slice owns its inline backing. A zero value (e.g. on renewal) goes
// straight to a map. A promoted set has no live entries in small.
type flatReads[K comparable, V any] struct {
	small []readEntry[K, V]
	more  map[K]V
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
	r.more = make(map[K]V, 2*len(r.small))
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
	if r.more == nil {
		r.more = src.cloneMap()
		return
	}
	for k, v := range src.all {
		r.more[k] = v
	}
}

func (r *flatReads[K, V]) cloneMap() map[K]V {
	if len(r.small) == 0 {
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
	owner                                                              *sliceStorage
	renewals                                                           [2]*StoreTxn
	meta                                                               txnMeta
	tx                                                                 StoreTxn
	scalar, relationship, parents, children, properties, shapes, verbs [readSetLinearMax]readEntry[types.ObjID, uint64]
	location                                                           [readSetLinearMax]readEntry[types.ObjID, locationRead]
	property                                                           [readSetLinearMax]readEntry[propertyReadKey, uint64]
	verb                                                               [readSetLinearMax]readEntry[verbKey, uint64]
	objects                                                            [readSetLinearMax]readEntry[types.ObjID, *Object]
}

func (slot *sliceStorage) bind() {
	tx := &slot.tx
	tx.scalarReads.small = slot.scalar[:0]
	tx.relationshipReads.small = slot.relationship[:0]
	tx.parentsReads.small = slot.parents[:0]
	tx.childrenReads.small = slot.children[:0]
	tx.locationReads.small = slot.location[:0]
	tx.propertyReads.small = slot.property[:0]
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
	if tx.readOnlyMode && tx.meta == nil && tx.verbResolve == nil && tx.objects.more == nil {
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
