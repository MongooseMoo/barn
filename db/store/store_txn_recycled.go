package store

import (
	"math/bits"
	"slices"

	"github.com/MongooseMoo/barn/types"
)

// A lookup observes a prefix of the numbered directory, not the contents
// or properties of the objects in it. Keep the transaction's own occupancy
// changes as of this call: a later recreate must not hide the hole we saw.
type recycledRead struct {
	start, found   types.ObjID
	ownMax         types.ObjID
	own            map[types.ObjID]bool // true when staged as free
	outOfRange     bool
	protect, exact bool
	// listed is a read of every free number, kept in list, instead of the
	// first one. It counts an object marked invalid, as valid() does.
	listed bool
	list   []types.ObjID
}

// sameLookup reports whether validating r checks exactly what validating
// other does. Staged occupancy is compared only when neither has any.
func (r *recycledRead) sameLookup(other *recycledRead) bool {
	return r.own == nil && other.own == nil &&
		r.start == other.start && r.found == other.found && r.ownMax == other.ownMax &&
		r.outOfRange == other.outOfRange && r.protect == other.protect && r.exact == other.exact &&
		r.listed == other.listed && slices.Equal(r.list, other.list)
}

func (tx *StoreTxn) hasRecycledReads() bool {
	return tx.meta != nil && len(tx.meta.recycledReads) != 0
}

func (tx *StoreTxn) recycledView(start types.ObjID, protect bool) recycledRead {
	r := recycledRead{start: start, ownMax: types.ObjNothing, protect: protect}
	if st := tx.staged; st != nil {
		for id := range st.createdObjects {
			r.ownMax = max(r.ownMax, id)
			lazySet(&r.own, id, false)
		}
		for id := range st.recycleWrites {
			lazySet(&r.own, id, true)
		}
		if protect {
			tx.visitCreatedWaifs(func(w types.Value) {
				lazySet(&r.own, w.Class(), false)
				lazySet(&r.own, w.Owner(), false)
			})
		}
	}
	return r
}

// NextRecycledID searches the snapshot including earlier creates and
// recycles. Weak WAIF reservations are checked again at validation.
func (tx *StoreTxn) NextRecycledID(start types.ObjID, protect bool) (types.ObjID, types.ErrorCode) {
	s := tx.store
	if !tx.locked {
		defer s.mu.lockReader().RUnlock()
	}
	r := tx.recycledView(start, protect)
	tx.readRecycled(func(upper types.ObjID, history *StoreTxn) []types.ObjID {
		r.outOfRange = start >= 0 && start > upper
		r.found = r.firstLocked(s, upper, history)
		return nil
	})
	if !tx.seesLiveStore() && !tx.readOnlyMode {
		tx.recordRecycledRead(r)
	}
	if r.outOfRange {
		return types.ObjNothing, types.E_INVARG
	}
	return r.found, types.E_NONE
}

// readRecycled calls read with the highest number in range and the view to
// resolve each number in, nil for the published store. The caller holds the
// store lock.
func (tx *StoreTxn) readRecycled(read func(upper types.ObjID, history *StoreTxn) []types.ObjID) []types.ObjID {
	s := tx.store
	if !tx.seesLiveStore() && s.props.shapeChangeTS.Load() > tx.readTS {
		// A creation can hide an earlier hole from the live bitmap. Once
		// topology has advanced, resolve against historical images instead;
		// no publication changes those.
		return read(tx.MaxObject(), tx)
	}
	if !tx.locked {
		s.commitMu.Lock()
		defer s.commitMu.Unlock()
	}
	if tx.seesLiveStore() {
		upper := s.maxObjectID()
		if tx.staged != nil {
			for id := range tx.staged.createdObjects {
				upper = max(upper, id)
			}
		}
		return read(upper, nil)
	}
	// A publication may have come in before the lock.
	if s.props.shapeChangeTS.Load() > tx.readTS {
		return read(tx.MaxObject(), tx)
	}
	return read(tx.MaxObject(), nil)
}

// recordRecycledRead adds r to what the commit checks. Validation re-runs each
// lookup against the store alone, so one equal to the last recorded adds
// nothing.
func (tx *StoreTxn) recordRecycledRead(r recycledRead) {
	m := tx.ensureMeta()
	if n := len(m.recycledReads); n == 0 || !m.recycledReads[n-1].sameLookup(&r) {
		r.list = slices.Clone(r.list) // the caller's buffer
		m.recycledReads = append(m.recycledReads, r)
	}
}

// firstLocked runs under the publication locks. A staged recycle is a
// candidate even when the directory still contains a live image there.
func (r *recycledRead) firstLocked(s *Store, upper types.ObjID, history *StoreTxn) types.ObjID {
	start := max(0, r.start)
	if r.exact {
		upper = min(upper, start)
	}
	result := types.ObjID(types.ObjNothing)
	for id, free := range r.own {
		if free && id >= start && id <= upper && (!r.protect || !s.WaifSlotReserved(id)) {
			result, upper = id, id-1
		}
	}
	if id := r.nextFree(s, start, upper, history); id != types.ObjNothing {
		return id
	}
	return result
}

// nextFree is the first free number from start through upper, other than the
// transaction's own, or ObjNothing.
func (r *recycledRead) nextFree(s *Store, start, upper types.ObjID, history *StoreTxn) types.ObjID {
	segs := s.dir.segs()
	for id := start; id <= upper; id++ {
		if history == nil && int(id>>dirSegShift) < len(segs) {
			if seg := segs[id>>dirSegShift]; seg != nil {
				word := seg.liveMask[(id&dirSegMask)/64].Load()
				free := ^word & (^uint64(0) << (id & 63))
				if free == 0 {
					id |= 63
					continue
				}
				id = id&^63 + types.ObjID(bits.TrailingZeros64(free))
				if id > upper {
					break
				}
			}
		}
		if _, own := r.own[id]; own || s.ids.anonymousIssued(id) {
			continue
		}
		obj := s.load(id)
		if history != nil && (obj == nil || objectVersion(obj) > history.readTS) {
			obj = history.objectLocked(id)
		}
		if r.listed {
			if !validLiveObject(obj) {
				return id
			}
			continue
		}
		// FlagInvalid by itself does not make a slot reusable.
		if (obj == nil || obj.recycled) && (!r.protect || !s.WaifSlotReserved(id)) {
			return id
		}
	}
	return types.ObjNothing
}

func (tx *StoreTxn) validateRecycledReadsLocked(first *types.ErrorCode) {
	s := tx.store
	for i := range tx.meta.recycledReads {
		r := &tx.meta.recycledReads[i]
		upper := max(s.maxObjectID(), r.ownMax)
		if r.listed {
			if now := r.appendFree(s, upper, nil, nil); !slices.Equal(now, r.list) {
				tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: ConflictObjectID, ObjID: firstDifference(now, r.list)})
				return
			}
			continue
		}
		if r.outOfRange != (r.start >= 0 && r.start > upper) || r.firstLocked(s, upper, nil) != r.found {
			tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: ConflictObjectID, ObjID: r.found})
			return
		}
	}
}

// firstDifference is the lowest id in only one of two different ascending lists.
func firstDifference(a, b []types.ObjID) types.ObjID {
	for len(a) != 0 && len(b) != 0 {
		if a[0] != b[0] {
			return min(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return append(a, b...)[0]
}

// RecreateNumberedObject stages an exact slot, without reserving a new
// high-water ID. A prior recycle of this same slot needs a publication
// boundary first: its old image and writes belong to the previous lifetime.
func (tx *StoreTxn) RecreateNumberedObject(id, parent, owner types.ObjID, protect bool) (handled bool, ec types.ErrorCode) {
	if tx.live() || tx.liveMutated || tx.isRecycledStaged(id) {
		return false, types.E_NONE
	}
	if id <= 0 || id > tx.MaxObject() || tx.store.ids.anonymousIssued(id) {
		return true, types.E_INVARG
	}
	if obj := tx.object(id); obj != nil && !obj.recycled {
		return true, types.E_INVARG
	}
	var parents []types.ObjID
	if parent != types.ObjNothing {
		if obj := tx.object(parent); !validLiveObject(obj) || obj.anonymous {
			return true, types.E_INVARG
		}
		parents = []types.ObjID{parent}
	}
	// The creation preflight compares the exact previous tombstone.
	// Also reject a concurrent reset that removed this ID from range.
	r := tx.recycledView(id, protect)
	r.exact = true
	r.found = id
	if _, occupied := r.own[id]; occupied || protect && tx.store.WaifSlotReserved(id) {
		r.found = types.ObjNothing
	}
	m := tx.ensureMeta()
	m.recycledReads = append(m.recycledReads, r)
	if r.found == types.ObjNothing {
		return true, types.E_INVARG
	}
	tx.invalidateResolveCaches()
	_, ec = tx.stageNumberedObject(id, parents, owner)
	return true, ec
}
