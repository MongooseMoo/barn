package store

import (
	"log/slog"

	"github.com/MongooseMoo/barn/types"
)

// PropertySlotCensus counts the property slots held by live objects: how many
// objects, how many slots in all, how many of those slots are clear
// (inheriting their value), and how many slots objects store privately
// instead of reading them from a shared base.
func (s *Store) PropertySlotCensus() (objects, slots, clearSlots, privateSlots int) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if obj == nil || obj.recycled {
			return true
		}
		objects++
		slots += obj.properties.count()
		privateSlots += obj.properties.privateCount()
		for _, prop := range obj.properties.all() {
			if prop.clear {
				clearSlots++
			}
		}
		return true
	})
	return objects, slots, clearSlots, privateSlots
}

// ShareLoadedPropertySlots moves every numbered object's property slots onto
// shared bases: objects with the same slot names and the same owner and perms
// on each slot point at one base and keep privately only the slots they set.
// What any object's properties read as does not change.
//
// The store keeps pool, the one the loader built shared tables through, or
// its own when pool is nil, so objects created afterwards find the same bases.
//
// Call it once, after the last loaded object is added and before the store is
// served.
func (s *Store) ShareLoadedPropertySlots(pool *PropSharePool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.propPool.mu.Lock()
	defer s.propPool.mu.Unlock()

	if pool != nil {
		s.propPool.pool = pool
	}
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if obj != nil && !obj.recycled {
			obj.properties.share(s.propPool.pool)
		}
		return true
	})
}

// shareCreatedProperties moves a new object's table onto a shared base. The
// table must not yet be visible to any other goroutine.
func (s *Store) shareCreatedProperties(props propTable) {
	if !props.needsSharing() {
		return
	}
	s.propPool.mu.Lock()
	defer s.propPool.mu.Unlock()
	props.share(s.propPool.pool)
}

type objectByteEstimate struct {
	object *Object
	id     types.ObjID
	bytes  int
}

func (tx *StoreTxn) invalidateObjectByteEstimate() {
	if tx.meta != nil {
		tx.meta.objectEstimate = objectByteEstimate{}
	}
}

func (tx *StoreTxn) ObjectByteEstimate(objID types.ObjID) (int, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return 0, types.E_INVIND
	}
	cacheable := !tx.live() && tx.diag == nil && !tx.trackNewReads
	if cacheable && tx.meta != nil {
		if previous := tx.meta.objectEstimate; previous.object == obj && previous.id == objID {
			// The first estimate installed every read dependency. A change
			// to the object view or its read set invalidates this entry.
			return previous.bytes, types.E_NONE
		}
	}
	tx.markObjectScalarRead(objID, obj)
	tx.markPropertyScan(objID, obj)
	tx.markVerbScan(objID, obj)

	count := 64 + 8 + len(obj.name) + 1
	for _, verb := range obj.verbList {
		// Compiled programs are cached outside the verb (package bytecode), so
		// the estimate leaves them out.
		count += 32 + len(verb.NamesString()) + 1
	}

	trackProperties := !tx.live()
	for name, prop := range obj.properties.all() {
		if trackProperties {
			tx.markPropertyRead(objID, name, prop)
		}
		if prop.defined {
			count += 32 + len(name) + 1
		}
		count += 24 + estimateObjectValueBytes(prop.value)
	}
	if cacheable {
		tx.ensureMeta().objectEstimate = objectByteEstimate{object: obj, id: objID, bytes: count}
	}
	return count, types.E_NONE
}

// estimateObjectValueBytes preserves object_bytes overhead for collections
// and WAIFs. Scalar sizes are shared with value_bytes.
func estimateObjectValueBytes(v types.Value) int {
	switch v.Type() {
	case types.TYPE_LIST:
		elements := v.Elements()
		size := 16 + len(elements)*16
		for _, elem := range elements {
			size += estimateObjectValueBytes(elem)
		}
		return size
	case types.TYPE_MAP:
		return estimateObjectMapBytes(v)
	case types.TYPE_WAIF:
		return 80
	default:
		return types.ValueBytes(v)
	}
}

func estimateObjectMapBytes(v types.Value) int {
	size := 16
	v.VisitMapPairs(func(key, value types.Value) bool {
		size += 32 + estimateObjectValueBytes(key) + estimateObjectValueBytes(value)
		return true
	})
	return size
}

// verbCacheCleared is the bit of Store.verbCacheStats that records a cache
// clear in the current interval; the bits below it count misses.
const verbCacheCleared = uint64(1) << 63

// NoteVerbCacheClear records a verb cache clear for verb_cache_stats(). A clear
// starts a fresh interval for miss accounting.
func (s *Store) NoteVerbCacheClear() {
	s.verbCacheStats.Store(verbCacheCleared)
}

// NoteVerbCacheMiss counts a verb cache miss for verb_cache_stats().
func (s *Store) NoteVerbCacheMiss() {
	s.verbCacheStats.Add(1)
}

// ConsumeVerbCacheStats returns a 17-element stats vector and starts a new
// interval. Slot [0] is 1 if the cache was cleared in the interval, slot [1]
// counts misses since the last clear; the remaining slots are always 0.
func (s *Store) ConsumeVerbCacheStats() []int64 {
	return verbCacheStatsVector(s.verbCacheStats.Swap(0))
}

// VerbCacheStatsSnapshot reads the current interval without resetting it. The
// returned vector is owned by the caller.
func (s *Store) VerbCacheStatsSnapshot() []int64 {
	return verbCacheStatsVector(s.verbCacheStats.Load())
}

// LogVerbCacheStats emits real counters using the caller's task-scoped logger.
// Snapshotting finishes before invoking external logging handlers.
func (s *Store) LogVerbCacheStats(logger *slog.Logger) {
	stats := s.VerbCacheStatsSnapshot()
	logger.Info("Verb cache stat summary",
		slog.Int64("clear", stats[0]), slog.Int64("misses", stats[1]), slog.Any("stats", stats))
}

func verbCacheStatsVector(word uint64) []int64 {
	stats := make([]int64, 17)
	// Compatibility behavior: expose clear activity as a 0/1 interval flag.
	// This avoids cross-test accumulation noise and matches conformance expectations.
	if word&verbCacheCleared != 0 {
		stats[0] = 1
	}
	stats[1] = int64(word &^ verbCacheCleared)
	return stats
}

// ResetMaxObject recomputes max_object() and allocation high-water marks from live objects.
func (s *Store) ResetMaxObject() {
	s.resetMaxObject()
}

// ResetMaxObject refreshes the calling task's allocator bounds after the reset.
func (tx *StoreTxn) ResetMaxObject() {
	max, highWater := tx.store.resetMaxObject()
	if !tx.direct {
		tx.maxObjID, tx.highWaterID = max, highWater
	}
}

// DropEmptyTopSlot lowers max_object() and the next create() by one when the
// highest numbered slot holds no live object, as Toast does after an
// anonymous create() and after a create() whose parent change fails:
// db_set_last_used_objid(last) stops at num_objects == last (db_objects.cc
// db_set_last_used_objid, db_make_anonymous; objects.cc bf_create), so it
// never lowers by more than one slot. It reports whether it lowered.
func (tx *StoreTxn) DropEmptyTopSlot() bool {
	max, highWater, dropped := tx.store.dropEmptyTopSlot()
	if dropped && !tx.direct {
		tx.maxObjID, tx.highWaterID = max, highWater
	}
	return dropped
}

func (s *Store) dropEmptyTopSlot() (max, highWater types.ObjID, dropped bool) {
	// The write lock keeps commits out, so no create can publish the top
	// number between the check and the store of ids.max.
	s.mu.Lock()
	defer s.mu.Unlock()

	top := s.maxObjectID()
	if top < 0 {
		return top, s.highWater(), false
	}
	if obj := s.load(top); obj != nil && !obj.recycled {
		return top, s.highWater(), false
	}
	// A high-water mark above top belongs to a create not yet committed;
	// handing its number out again would duplicate it, so leave both marks.
	// A create allocating after this CAS takes top and raises ids.max again
	// when it commits, which waits for this lock.
	if !s.ids.highWater.CompareAndSwap(int64(top), int64(top-1)) {
		return top, s.highWater(), false
	}
	s.ids.max.Store(int64(top - 1))
	s.noteMaxObjectChanged()
	return top - 1, top - 1, true
}

// ReturnCreatedIDs gives back the numbers of the objects this transaction
// created and did not publish, so the next create() is max_object() + 1 again,
// as if the abandoned attempt had not run (Toast db_objects.cc
// db_create_object). A number another transaction published, or staged after a
// reset_max_object(), is its own. One below a number still allocated is kept
// until that one is returned too; it is a gap if that one is published.
func (tx *StoreTxn) ReturnCreatedIDs() {
	if tx == nil || tx.direct || tx.staged == nil || len(tx.staged.createdObjects) == 0 {
		return
	}
	s := tx.store
	// The write lock keeps commits out, as in dropEmptyTopSlot.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids.returned == nil {
		s.ids.returned = make(map[types.ObjID]struct{})
	}
	for id := range tx.staged.createdObjects {
		if s.load(id) == tx.staged.createdOver[id] {
			s.ids.returned[id] = struct{}{}
		}
	}
	for {
		top := s.highWater()
		if _, ok := s.ids.returned[top]; !ok {
			break
		}
		// A failed swap means a create allocated past top meanwhile.
		if s.ids.highWater.CompareAndSwap(int64(top), int64(top-1)) {
			delete(s.ids.returned, top)
		}
	}
	published := s.maxObjectID()
	for id := range s.ids.returned {
		if id < published {
			delete(s.ids.returned, id)
		}
	}
}

func (s *Store) resetMaxObject() (max, highWater types.ObjID) {
	s.mu.Lock()
	defer s.mu.Unlock()

	maxAny := types.ObjID(-1)
	maxNonAnon := types.ObjID(-1)

	s.dir.forEach(func(id types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if obj == nil || obj.recycled {
			return true
		}
		if id > maxAny {
			maxAny = id
		}
		if !obj.anonymous && id > maxNonAnon {
			maxNonAnon = id
		}
		return true
	})

	clear(s.ids.returned)
	s.ids.highWater.Store(int64(maxAny))
	s.ids.max.Store(int64(maxNonAnon))
	s.noteMaxObjectChanged()
	return maxNonAnon, maxAny
}
