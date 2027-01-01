package store

import (
	"sync"

	"github.com/MongooseMoo/barn/types"
)

const (
	waifRegistryShardCount = 16
	minWaifRegistrySweep   = 256
)

type waifRegistryShard struct {
	mu      sync.RWMutex
	classes map[types.ObjID]map[types.WaifIdentity]types.WeakWaif
	// owners holds one WAIF of each owner, which answers for its number
	// without walking every weak pointer. Once that WAIF is gone, a walk
	// finds the owner another or forgets the owner.
	owners map[types.ObjID]types.WeakWaif
	// layouts holds each class's last resolved layout, so that its WAIFs
	// share one.
	layouts map[types.ObjID]*types.WaifLayout
	entries int
	sweepAt int
}

func (s *Store) waifRegistryFor(class types.ObjID) *waifRegistryShard {
	return &s.waifRegistry[uint64(class)&(waifRegistryShardCount-1)]
}

// An initializer can make a WAIF of the number just recreated. Publishing
// its registration before the object would reserve the very slot being
// validated, even on the next retry of an abandoned attempt.
func (tx *StoreTxn) RegisterWaif(w types.Value) {
	if tx.hasRecycledReads() && (tx.createdObject(w.Class()) != nil || tx.createdObject(w.Owner()) != nil) {
		tx.staged.createdWaifs = append(tx.staged.createdWaifs, w.WeakWaif())
		return
	}
	tx.store.RegisterWaif(w.Class(), w)
}

func (tx *StoreTxn) visitCreatedWaifs(visit func(types.Value)) {
	if tx.staged != nil {
		for _, weak := range tx.staged.createdWaifs {
			if w, alive := weak.Value(); alive {
				visit(w)
			}
		}
	}
}

// VisitWaifCountsByClass calls visit once for each class with live waifs,
// with that class's live count, including waifs this transaction staged. A
// waif counts under #-1 once an access has found its class gone, as Toast's
// invalidate_waif counts it.
func (tx *StoreTxn) VisitWaifCountsByClass(visit func(types.ObjID, int)) {
	ts := tx.readTS
	if tx.direct {
		ts = tx.store.readTimestamp()
	}
	classGone := func(w types.Value) bool {
		if image := tx.cachedWaifImage(w); image != nil {
			return image.class() == types.ObjNothing
		}
		image, ok := w.WaifImageAt(tx.store.waifs.domain, ts)
		return ok && image.InvalidClass()
	}
	if tx.staged == nil || len(tx.staged.createdWaifs) == 0 {
		tx.store.visitWaifCountsByClass(classGone, visit)
		return
	}
	count := make(map[types.ObjID]int)
	tx.store.visitWaifCountsByClass(classGone, func(class types.ObjID, n int) { count[class] = n })
	tx.visitCreatedWaifs(func(w types.Value) {
		if classGone(w) {
			count[types.ObjNothing]++
		} else {
			count[w.Class()]++
		}
	})
	for class, n := range count {
		visit(class, n)
	}
}

func (tx *StoreTxn) WaifCountByOwner(owner types.ObjID) int {
	count := tx.store.WaifCountByOwner(owner)
	tx.visitCreatedWaifs(func(w types.Value) {
		if w.Owner() == owner {
			count++
		}
	})
	return count
}

// RegisterWaif indexes the value by class for class-property renames and
// statistics. The registry never owns the WAIF's lifetime.
func (s *Store) RegisterWaif(class types.ObjID, waif types.Value) {
	casMaxID(&s.waifSlotMax, max(class, waif.Owner()))
	identity, weak := waif.WaifIdentity(), waif.WeakWaif()
	shard := s.waifRegistryFor(class)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if shard.entries >= max(minWaifRegistrySweep, shard.sweepAt) {
		shard.sweepLocked(nil)
	}
	// Keep the WAIF already remembered: the newest are the likeliest to be
	// temporary.
	if _, known := shard.owners[waif.Owner()]; !known {
		lazySet(&shard.owners, waif.Owner(), weak)
	}
	values := shard.classes[class]
	if existing, ok := values[identity]; ok {
		if existing == weak {
			return
		}
		if _, live := existing.Value(); live {
			return
		}
		// A restored value can reuse the identity of a reclaimed value
		// before the shard has swept its old weak pointer.
		values[identity] = weak
		return
	}
	if values == nil {
		values = make(map[types.WaifIdentity]types.WeakWaif)
		lazySet(&shard.classes, class, values)
	}
	values[identity] = weak
	shard.entries++
}

// sharedWaifLayout returns the layout listing names for class, the same one as
// last time while the list is unchanged. It does not keep names.
func (s *Store) sharedWaifLayout(class types.ObjID, names []string) *types.WaifLayout {
	shard := s.waifRegistryFor(class)
	shard.mu.RLock()
	layout := shard.layouts[class]
	shard.mu.RUnlock()
	if layout != nil && layout.Matches(names) {
		return layout
	}
	layout = types.NewWaifLayout(append([]string(nil), names...))
	shard.mu.Lock()
	defer shard.mu.Unlock()
	lazySet(&shard.layouts, class, layout)
	return layout
}

// sweepLocked removes dead weak pointers and optionally visits the live
// values. The next insertion-driven pass takes at least one full batch or
// the current live count of new entries, amortizing scans of retained WAIFs.
func (shard *waifRegistryShard) sweepLocked(visit func(types.ObjID, types.Value)) {
	live := 0
	clear(shard.owners)
	for class, values := range shard.classes {
		before := len(values)
		for identity, weak := range values {
			value, alive := weak.Value()
			if !alive {
				delete(values, identity)
			} else {
				lazySet(&shard.owners, value.Owner(), weak)
				if visit != nil {
					visit(class, value)
				}
			}
		}
		remaining := len(values)
		live += remaining
		if remaining == 0 {
			delete(shard.classes, class)
		} else if before >= minWaifRegistrySweep && remaining <= before/4 {
			// Deleting map entries does not give back the oversized table.
			compact := make(map[types.WaifIdentity]types.WeakWaif, remaining)
			for id, weak := range values {
				compact[id] = weak
			}
			shard.classes[class] = compact
		}
	}
	for class := range shard.layouts {
		if shard.classes[class] == nil {
			delete(shard.layouts, class)
		}
	}
	if live == 0 {
		shard.classes = nil
		shard.owners = nil
	}
	shard.entries = live
	shard.sweepAt = max(minWaifRegistrySweep, 2*live)
}

// WaifSlotReserved reports whether a live WAIF has id as its class or owner.
func (s *Store) WaifSlotReserved(id types.ObjID) bool {
	if id > types.ObjID(s.waifSlotMax.Load()) {
		return false
	}
	for i := range s.waifRegistry {
		shard := &s.waifRegistry[i]
		shard.mu.RLock()
		found, stale := shard.reservedLocked(id)
		shard.mu.RUnlock()
		if stale {
			shard.mu.Lock()
			found = shard.renewOwnerLocked(id)
			shard.mu.Unlock()
		}
		if found {
			return true
		}
	}
	return false
}

// reservedLocked reports whether a live WAIF has class or owner id. It is
// stale when id's remembered WAIF is gone and renewOwnerLocked must decide.
func (shard *waifRegistryShard) reservedLocked(id types.ObjID) (found, stale bool) {
	for _, weak := range shard.classes[id] {
		if _, alive := weak.Value(); alive {
			return true, false
		}
	}
	weak, known := shard.owners[id]
	if !known {
		return false, false
	}
	_, alive := weak.Value()
	return alive, !alive
}

// renewOwnerLocked remembers a live WAIF of owner, or forgets an owner that
// has none, and reports which. It needs the write lock.
func (shard *waifRegistryShard) renewOwnerLocked(owner types.ObjID) bool {
	for _, values := range shard.classes {
		for _, weak := range values {
			if w, alive := weak.Value(); alive && w.Owner() == owner {
				lazySet(&shard.owners, owner, weak)
				return true
			}
		}
	}
	delete(shard.owners, owner)
	return false
}

func (s *Store) visitLiveWaifs(visit func(types.ObjID, types.Value)) int {
	count := 0
	for i := range s.waifRegistry {
		shard := &s.waifRegistry[i]
		shard.mu.Lock()
		shard.sweepLocked(visit)
		count += shard.entries
		shard.mu.Unlock()
	}
	return count
}

// visitClassWaifs holds the registry read lock until the class walk completes.
func (s *Store) visitClassWaifs(class types.ObjID, visit func(types.WaifIdentity, types.Value)) {
	shard := s.waifRegistryFor(class)
	shard.mu.RLock()
	defer shard.mu.RUnlock()
	for id, weak := range shard.classes[class] {
		if value, alive := weak.Value(); alive {
			visit(id, value)
		}
	}
}

// WaifSlots returns the reserved numbers in a single registry walk, even
// when a scan will skip many consecutive invalid owners or classes.
func (s *Store) WaifSlots() map[types.ObjID]bool {
	slots := make(map[types.ObjID]bool)
	s.visitLiveWaifs(func(class types.ObjID, value types.Value) {
		slots[class] = true
		slots[value.Owner()] = true
	})
	return slots
}

// WaifCount returns the total number of live waifs across all classes.
func (s *Store) WaifCount() int {
	return s.visitLiveWaifs(nil)
}

// visitWaifCountsByClass calls visit with each class's live waif count,
// counting under #-1 the waifs classGone reports. A class's waifs all live in
// one shard, so each class is visited once, and a shard with no entries holds
// none to sweep.
func (s *Store) visitWaifCountsByClass(classGone func(types.Value) bool, visit func(types.ObjID, int)) {
	invalid := 0
	var gone map[types.ObjID]int
	for i := range s.waifRegistry {
		shard := &s.waifRegistry[i]
		shard.mu.Lock()
		if shard.entries > 0 {
			shard.sweepLocked(func(class types.ObjID, w types.Value) {
				if class == types.ObjNothing || classGone(w) {
					lazySet(&gone, class, gone[class]+1)
					invalid++
				}
			})
			for class, values := range shard.classes {
				if n := len(values) - gone[class]; n > 0 {
					visit(class, n)
				}
			}
		}
		shard.mu.Unlock()
	}
	if invalid > 0 {
		visit(types.ObjNothing, invalid)
	}
}

// WaifCountByClass returns a map of class ID to live waif count.
func (s *Store) WaifCountByClass() map[types.ObjID]int {
	result := make(map[types.ObjID]int)
	s.visitLiveWaifs(func(class types.ObjID, _ types.Value) {
		result[class]++
	})
	return result
}

// WaifCountByOwner returns how many registered live waifs have the given owner.
func (s *Store) WaifCountByOwner(owner types.ObjID) int {
	count := 0
	s.visitLiveWaifs(func(_ types.ObjID, value types.Value) {
		if value.Owner() == owner {
			count++
		}
	})
	return count
}
