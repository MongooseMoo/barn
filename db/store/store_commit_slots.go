package store

import (
	"cmp"
	"hash/maphash"
	"math/bits"
	"runtime"
	"slices"
	"sync/atomic"

	"github.com/MongooseMoo/barn/types"
)

// The immutable image remains the publication unit. Writers sharing an
// object must merge in sequence, even for disjoint keys. Readers of the
// same unchanged ancestor can all validate concurrently.
type slotClaim struct {
	id    types.ObjID
	slot  *objectSlot
	write bool
}

func releaseValues(claims []slotClaim) {
	for i := len(claims) - 1; i >= 0; i-- {
		c := claims[i]
		if c.write {
			c.slot.values.Unlock()
		} else {
			c.slot.values.RUnlock()
		}
	}
}

// Value commits share the structural barrier. Take object slots by ID,
// then WAIF stripes, then task rows. Each dependency is acquired once at
// its strongest mode. No timestamp is reserved until all locks are held,
// so waiting for a busy slot cannot block its owner's publication.
func (tx *StoreTxn) claimValues(claims []slotClaim) []slotClaim {
	if tx.staged != nil || len(tx.propertyWrites) == 0 && !tx.hasWaifWrites() {
		return nil
	}
	for key, pw := range tx.propertyWrites {
		if !pw.hasOrig || pw.orig.clear != pw.prop.clear || pw.orig.value.MayHoldFinalizable() || pw.prop.value.MayHoldFinalizable() {
			return nil
		}
		claims = append(claims, slotClaim{id: key.objID, write: true})
	}
	for key := range tx.propertyReads.all {
		if tx.propertyWrites[propertyWriteKey(key)] == nil {
			claims = append(claims, slotClaim{id: key.objID})
		}
	}
	for key := range tx.mapKeys {
		if tx.propertyWrites[propertyWriteKey(key)] == nil {
			claims = append(claims, slotClaim{id: key.objID})
		}
	}
	for id := range tx.propertyScans.all {
		claims = append(claims, slotClaim{id: id})
	}
	slices.SortFunc(claims, func(a, b slotClaim) int { return cmp.Compare(a.id, b.id) })
	n := 0
	for _, c := range claims {
		if n > 0 && claims[n-1].id == c.id {
			claims[n-1].write = claims[n-1].write || c.write
		} else {
			claims[n] = c
			n++
		}
	}
	claims = claims[:n]
	s := tx.store
	s.commitMu.RLock()
	for i := range claims {
		c := &claims[i]
		c.slot = s.dir.slot(c.id)
		if c.slot == nil {
			releaseValues(claims[:i])
			s.commitMu.RUnlock()
			return nil
		}
		if c.write {
			c.slot.values.Lock()
		} else {
			c.slot.values.RLock()
		}
	}
	// A concurrent replacement can introduce finalizable references that
	// neither the original nor the staged map had. Check the locked live
	// input before allowing replay outside the reference-graph barrier.
	for key, state := range tx.mapKeys {
		if len(state.written) == 0 && !state.hasDelta {
			continue
		}
		if obj := s.liveObjectLocked(key.objID); obj != nil {
			if prop, ok := obj.properties.lookup(key.name); ok && prop.value.MayHoldFinalizable() {
				releaseValues(claims)
				s.commitMu.RUnlock()
				return nil
			}
		}
	}
	return claims
}

// A WAIF can be reached through multiple object slots. Claim its identity,
// including read-only dependencies, rather than the slot carrying its value.
// An image is indivisible even when field validation permits a merge.
func (tx *StoreTxn) claimWaifs() (all, writes uint64) {
	stripes := &tx.store.waifs.values
	for identity, image := range tx.waifs {
		bit := uint64(1) << (maphash.Comparable(resolveSeed, identity) % uint64(len(stripes)))
		all |= bit
		if image.staged != nil {
			writes |= bit
		}
	}
	for mask := all; mask != 0; mask &= mask - 1 {
		i := bits.TrailingZeros64(mask)
		if writes&(1<<i) != 0 {
			stripes[i].Lock()
		} else {
			stripes[i].RLock()
		}
	}
	return all, writes
}

func (w *waifVersions) releaseValues(all, writes uint64) {
	for all != 0 {
		i := bits.Len64(all) - 1
		if writes&(1<<i) != 0 {
			w.values[i].Unlock()
		} else {
			w.values[i].RUnlock()
		}
		all &^= 1 << i
	}
}

// Coarse and structural publications may have advanced the visible clock
// since the last parallel reservation. This counter never exposes a snapshot.
func (s *Store) reservePublication(minimum uint64) uint64 {
	for {
		prev := s.reserved.Load()
		ts := max(minimum, prev+1)
		// Never overwrite a result until its visibility is established.
		// Backpressure applies only to simultaneous publishers.
		if ts > s.clock.Load()+uint64(len(s.ready)) {
			runtime.Gosched()
			continue
		}
		if s.reserved.CompareAndSwap(prev, ts) {
			if ts > prev+1 {
				// No slot leases cover the intervening structural operation.
				// Only the first parallel writer after that gap sees it.
				s.lastGap.Store(ts - 1)
			}
			return ts
		}
	}
}

func extendReadThrough(word *atomic.Uint64, ts uint64) {
	for seen := word.Load(); seen < ts; seen = word.Load() {
		if word.CompareAndSwap(seen, ts) {
			return
		}
	}
}

// Can this value-only transaction serialize at its snapshot, just before
// all intervening publishers? Their read leases must end no later than
// our snapshot on every object we write. We must also exclude a snapshot
// (even a finished one) that could observe a newer dependency alongside
// the old state of our writes. Never wait to exclude new snapshot starts.
func (tx *StoreTxn) tryEarlierCut() bool {
	// A suspension publishes continuation state. Only an unobserved
	// finish can be ordered at an earlier object snapshot.
	if tx.propertyReads.len() <= len(tx.propertyWrites) || len(tx.propertyWrites) == 0 ||
		tx.staged != nil || len(tx.mapKeys) != 0 || len(tx.waifs) != 0 ||
		((tx.taskReads.have || tx.taskWrites.have) && (!tx.ownSliceEnd() || tx.taskWrites.first.Status != TaskRowFinished)) ||
		tx.externalRead || tx.gateExempt || !tx.singleSnapshot() {
		return false
	}
	s := tx.store
	cut := tx.readTS
	if s.clock.Load() <= cut {
		return false
	}
	// An unrelated publication cannot invalidate our input. Avoid
	// scanning pins or trying the barrier in that common case.
	changed := false
	for key := range tx.propertyReads.all {
		if slot := s.dir.slot(key.objID); slot != nil && slot.readThrough.Load() > cut {
			changed = true
			break
		}
	}
	if !changed || !s.canOrderAfter(cut) {
		return false
	}
	for k, w := range tx.propertyWrites {
		slot := s.dir.slot(k.objID)
		if slot == nil || slot.readThrough.Load() > cut || !w.stagedAtSnapshot || !w.hasOrig || w.orig.clear != w.prop.clear ||
			w.orig.value.MayHoldFinalizable() || w.prop.value.MayHoldFinalizable() {
			return false
		}
	}
	if !s.mu.TryLock() {
		return false
	}
	// Recheck the evidence with publishers and reader registration excluded.
	if !s.canOrderAfter(cut) {
		s.mu.Unlock()
		return false
	}
	for k := range tx.propertyWrites {
		if s.dir.slot(k.objID).readThrough.Load() > cut {
			s.mu.Unlock()
			return false
		}
	}
	return true
}

func (s *Store) canOrderAfter(cut uint64) bool {
	if s.reserved.Load() != s.clock.Load() || s.lastGap.Load() > cut || s.directRead.Load() > cut {
		return false
	}
	for r := &s.readers; r != nil; r = r.next.Load() {
		for i := range r.pins {
			if r.pins[i].observed.Load() > cut {
				return false
			}
		}
	}
	return true
}

func (tx *StoreTxn) onlyLaterValueConflicts() bool {
	if tx.meta == nil || len(tx.meta.conflicts) == 0 {
		return false
	}
	for _, c := range tx.meta.conflicts {
		if c.Kind != ConflictProperty || c.Missing || c.Live <= tx.readTS || c.Read > tx.readTS {
			return false
		}
	}
	return true
}

// Combine adjacent completions. If a writer was descheduled, its immediate
// successor may already be ready too. Let any writer advance the whole
// contiguous prefix instead of handing off one timestamp at a time.
func (s *Store) completePublication(ts uint64) {
	if s.clock.CompareAndSwap(ts-1, ts) {
		return
	}
	const mask = uint64(len(s.ready) - 1)
	s.ready[ts&mask].Store(ts)
	for {
		before := s.clock.Load()
		if before >= ts {
			return
		}
		end := before
		for end < ts && s.ready[(end+1)&mask].Load() == end+1 {
			end++
		}
		if end == before {
			runtime.Gosched()
		} else {
			s.clock.CompareAndSwap(before, end)
		}
	}
}
