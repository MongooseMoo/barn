package store

import (
	"cmp"
	"runtime"
	"slices"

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

// Only existing property values can change under a shared barrier. This
// keeps the shape, scalar, relationship, verb and player dependencies stable.
// All other publications, including WAIF and reference-graph updates, need
// the exclusive barrier. A busy slot drops the entire attempt immediately
// and falls back to that barrier, preserving the VM's staged work.
func (tx *StoreTxn) claimValues(claims []slotClaim) []slotClaim {
	if tx.staged != nil || len(tx.waifs) != 0 || len(tx.propertyWrites) == 0 {
		return nil
	}
	for key, pw := range tx.propertyWrites {
		if !pw.hasOrig || pw.orig.clear != pw.prop.clear || pw.orig.value.MayHoldFinalizable() || pw.prop.value.MayHoldFinalizable() {
			return nil
		}
		claims = append(claims, slotClaim{id: key.objID, write: true})
	}
	for key := range tx.propertyReads {
		if tx.propertyWrites[propertyWriteKey(key)] == nil {
			claims = append(claims, slotClaim{id: key.objID})
		}
	}
	for key, state := range tx.mapKeys {
		// A rebase may introduce finalizable references from a newer map.
		// Route that merge through the reference-graph publication barrier.
		if len(state.written) != 0 {
			return nil
		}
		claims = append(claims, slotClaim{id: key.objID})
	}
	for id := range tx.propertyScans {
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
		if c.slot == nil || (c.write && !c.slot.values.TryLock()) || (!c.write && !c.slot.values.TryRLock()) {
			releaseValues(claims[:i])
			s.commitMu.RUnlock()
			return nil
		}
	}
	return claims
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
			return ts
		}
	}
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
