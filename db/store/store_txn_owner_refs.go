package store

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/MongooseMoo/barn/types"
)

// ownerIDs is the set of ids ever assigned as an owner: by a load, or by a
// transaction when it stages or publishes the write. An id outside it owns
// nothing in any view, so recycling it needs no search. Ids are never removed:
// an aborted write or a changed owner leaves one that costs a search and finds
// nothing, and no commit, snapshot or retry has to keep the set exact.
// Every path that gives something an owner must call note first; copying a
// slot, verb or object that already has one need not.
type ownerIDs struct {
	ids sync.Map // types.ObjID -> struct{}
	// searches counts the full searches OwnerReferences made.
	searches atomic.Uint64
}

func (o *ownerIDs) has(id types.ObjID) bool {
	_, ok := o.ids.Load(id)
	return ok
}

func (o *ownerIDs) note(id types.ObjID) {
	if !o.has(id) {
		o.ids.Store(id, struct{}{})
	}
}

// noteImportedObject records owners and checks slot provenance in the same
// pass. A positional layout names inherited slots from ancestor definitions.
// Arbitrary named images (including partial replays) have no such guarantee.
func (s *Store) noteImportedObject(obj *Object) {
	o := &s.owners
	last := obj.owner
	o.note(last)
	for _, verb := range obj.verbList {
		if verb.owner != last {
			last = verb.owner
			o.note(last)
		}
	}
	for _, prop := range obj.properties.all() {
		if !obj.anonymous && (prop.defined && prop.clear || !prop.defined && obj.properties.s.base == nil) {
			s.verifyInheritedSlots.Store(true)
		}
		if prop.owner != last {
			last = prop.owner
			o.note(last)
		}
	}
}

// VerbOwnerRef names a verb by its object and 0-based index in that object's
// own verb list.
type VerbOwnerRef struct {
	Object types.ObjID
	Index  int
}

// PropertyOwnerRef names a property slot by its object and slot name.
type PropertyOwnerRef struct {
	Object types.ObjID
	Name   string
}

// OwnerReferences lists what owner owns in this transaction's view: objects,
// verbs and property slots, on numbered and anonymous objects other than
// owner itself. It is the set Toast's db_fixup_owners (db_objects.cc) resets
// to #-1 when recycle destroys owner (bf_recycle, objects.cc, under
// SAFE_RECYCLE). An id that was never an owner returns at once; most recycled
// objects, anonymous ones above all, are such. Candidates are the live objects
// that hold a reference and the objects this transaction has written; each is
// then read through the transaction's view. It records no reads: the caller's
// writes through the ordinary setters record them for the references it
// changes.
func (tx *StoreTxn) OwnerReferences(owner types.ObjID) (objects []types.ObjID, verbs []VerbOwnerRef, props []PropertyOwnerRef) {
	s := tx.store
	if s == nil {
		return nil, nil, nil
	}
	if !s.owners.has(owner) {
		return nil, nil, nil
	}
	s.owners.searches.Add(1)
	var candidates []types.ObjID
	bases := make(map[*propBase]bool)
	s.mu.RLock()
	s.dir.forEachLiveObject(func(obj *Object) {
		if mayHoldOwner(obj, owner, bases) {
			candidates = append(candidates, obj.id)
		}
	})
	s.anonObjects.all(func(slot *objectSlot) bool {
		if obj := slot.ptr.Load(); validLiveObject(obj) && mayHoldOwner(obj, owner, bases) {
			candidates = append(candidates, obj.id)
		}
		return true
	})
	s.mu.RUnlock()
	for id := range tx.owned {
		candidates = append(candidates, id)
	}
	slices.Sort(candidates)
	candidates = slices.Compact(candidates)

	for _, id := range candidates {
		if id == owner {
			continue
		}
		obj := tx.object(id)
		if !validLiveObject(obj) {
			continue
		}
		if obj.owner == owner {
			objects = append(objects, id)
		}
		for i, verb := range obj.verbList {
			if verb.owner == owner {
				verbs = append(verbs, VerbOwnerRef{Object: id, Index: i})
			}
		}
		var names []string
		for name, prop := range obj.properties.all() {
			if prop.owner == owner {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		for _, name := range names {
			props = append(props, PropertyOwnerRef{Object: id, Name: name})
		}
	}
	return objects, verbs, props
}

// mayHoldOwner reports whether obj, a verb or a property slot of it can have
// this owner. It is always true when one does. bases remembers the answer for
// each shared base during one search: far more objects than bases exist, and
// almost all their slots are in the base.
func mayHoldOwner(obj *Object, owner types.ObjID, bases map[*propBase]bool) bool {
	if obj.owner == owner {
		return true
	}
	for _, verb := range obj.verbList {
		if verb.owner == owner {
			return true
		}
	}
	s := obj.properties.s
	if s == nil {
		return false
	}
	if s.base != nil {
		holds, known := bases[s.base]
		if !known {
			holds = slices.Contains(s.base.owners, owner)
			bases[s.base] = holds
		}
		if holds {
			return true
		}
	}
	return s.set.hasOwner(owner) || s.over.hasOwner(owner)
}
