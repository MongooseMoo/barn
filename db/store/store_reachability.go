package store

import (
	"cmp"
	"github.com/MongooseMoo/barn/types"
	"maps"
	"slices"
	"sort"
	"sync"
)

// lookupAnonymousLocked returns the live anonymous object with the given
// identity id, regardless of which backing map holds it. Runtime-created and
// database-loaded anonymous objects live in s.anonObjects; some test fixtures
// (and any object added via Add with the anonymous flag) live in the numbered
// directory.
// Anon scanning subsystems must consider both so the planner, GC candidate scan,
// and serializer all operate over one consistent set of anonymous objects.
// Caller holds s.mu.
func (s *Store) lookupAnonymousLocked(id types.ObjID) *Object {
	if obj := s.anonObjects.load(id); validLiveObject(obj) && obj.anonymous {
		return obj
	}
	if obj := s.load(id); validLiveObject(obj) && obj.anonymous {
		return obj
	}
	return nil
}

// rangeAnonymousLocked invokes fn for every live anonymous object across both
// backing maps. Caller holds s.mu.
func (s *Store) rangeAnonymousLocked(fn func(*Object)) {
	for slot := range s.anonObjects.all {
		obj := slot.ptr.Load()
		if validLiveObject(obj) && obj.anonymous {
			fn(obj)
		}
	}
	if s.dirAnonymous.Load() == 0 {
		return
	}
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if validLiveObject(obj) && obj.anonymous {
			fn(obj)
		}
		return true
	})
}

func (s *Store) PersistentAnonymousReachability() map[types.ObjID]struct{} {
	return s.persistentAnonymousReachability(true)
}

// CommittedAnonymousReachability is the graph serialized by a checkpoint.
// Unlike semantic GC reachability, it excludes historical WAIF edges.
func (s *Store) CommittedAnonymousReachability() map[types.ObjID]struct{} {
	return s.persistentAnonymousReachability(false)
}

func (s *Store) persistentAnonymousReachability(retained bool) map[types.ObjID]struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()

	reachable := make(map[types.ObjID]struct{})
	seeds := make(map[types.ObjID]struct{})
	for _, holder := range s.directRefs.snapshot() {
		if holder.anonymous {
			continue
		}
		for _, ref := range holder.refs {
			types.CollectAnonymousRefs(ref, seeds, retained)
		}
		for _, ref := range holder.lastMoveRefs {
			types.CollectAnonymousRefs(ref, seeds, retained)
		}
	}
	queue := make([]types.ObjID, 0, len(seeds))
	for id := range seeds {
		queue = append(queue, id)
	}

	s.expandAnonymousReachabilityLocked(reachable, queue, retained)
	return reachable
}

// directRefIndex holds, for each live directory object whose property values
// or last_move reference an anonymous object or a WAIF, those references
// (VisitDirectFinalizationRefs, deduplicated), so the persistent reachability
// walks seed from the holders instead of scanning every property of every
// object. mu is its own: a shared-lock commit refreshes entries under
// store.mu.RLock.
type directRefIndex struct {
	mu      sync.Mutex
	entries map[types.ObjID]directRefHolder
}

type directRefHolder struct {
	id        types.ObjID
	anonymous bool // seeds the WAIF top, never anonymous reachability
	refs      []types.Value
	// lastMoveRefs are last_move's direct references. A checkpoint writes
	// last_move with the object, so they seed anonymous reachability; they are
	// not part of the WAIF top.
	lastMoveRefs []types.Value
	// change is how refs differs from an earlier entry, when that is known.
	// It is set only between preparing a holder and publishing it.
	change *holderChange
}

// holderChange lists the references a holder gained and lost since the entry
// whose refs were prev. A reference that moved may be in both lists.
type holderChange struct{ prev, gained, lost []types.Value }

// maxHolderChange bounds the references out of place that refDiff looks up by
// scanning. Past it, a full rebuild, which makes one set, is cheaper.
const maxHolderChange = 8

// refDiff rebuilds a holder's references by walking them beside the previous
// entry's. Most commits to an object with thousands of WAIFs add or drop a few,
// and matching the rest by position needs no set of them all.
type refDiff struct {
	holderChange
	refs   []types.Value
	next   int // prev[:next] are matched or lost
	scans  int
	giveUp bool
}

func sameRef(a, b types.Value) bool {
	if a.IsAnonymous() || b.IsAnonymous() {
		return a.IsAnonymous() && b.IsAnonymous() && a.ID() == b.ID()
	}
	return a.WaifIdentity() == b.WaifIdentity()
}

func containsRef(refs []types.Value, ref types.Value) bool {
	return slices.ContainsFunc(refs, func(v types.Value) bool { return sameRef(v, ref) })
}

func (d *refDiff) add(ref types.Value) {
	if d.giveUp {
		return
	}
	ahead := d.prev[d.next:]
	k := 0
	if len(ahead) == 0 || !sameRef(ahead[0], ref) {
		// Entries before it were dropped, or it is new, moved, or a repeat.
		if d.scans++; d.scans > maxHolderChange {
			d.giveUp = true
			return
		}
		k = slices.IndexFunc(ahead, func(v types.Value) bool { return sameRef(v, ref) })
	}
	if k >= 0 {
		d.lost = append(d.lost, ahead[:k]...)
		d.next += k + 1
		if containsRef(d.gained, ref) {
			d.lost = append(d.lost, ref) // It moved forward, and is in refs.
			return
		}
		d.refs = append(d.refs, ref)
		return
	}
	if containsRef(d.refs, ref) {
		return
	}
	d.gained = append(d.gained, ref)
	d.refs = append(d.refs, ref)
}

// diffDirectRefs prepares the holder for obj from its current entry prev, or
// reports false when newDirectRefHolder must build it.
func diffDirectRefs(prev directRefHolder, id types.ObjID, obj *Object) (directRefHolder, bool) {
	// A reference can be in both refs and lastMoveRefs, so gains and losses are
	// told apart only over the two together.
	if len(prev.refs) <= maxHolderChange || len(prev.lastMoveRefs) != 0 || !validLiveObject(obj) ||
		obj.lastMove.MayHoldFinalizable() {
		return directRefHolder{}, false
	}
	d := refDiff{holderChange: holderChange{prev: prev.refs}, refs: make([]types.Value, 0, len(prev.refs)+maxHolderChange)}
	for _, prop := range obj.properties.all() {
		prop.value.VisitDirectFinalizationRefs(d.add)
		if d.giveUp {
			return directRefHolder{}, false
		}
	}
	d.lost = append(d.lost, d.prev[d.next:]...)
	return directRefHolder{id: id, anonymous: obj.anonymous, refs: d.refs, change: &d.holderChange}, true
}

// appendDirectRefs appends value's direct anonymous and WAIF references to refs,
// skipping any already in anons or waifs.
func appendDirectRefs(refs []types.Value, value types.Value, anons map[types.ObjID]struct{}, waifs *types.WaifSet) []types.Value {
	if !value.MayHoldFinalizable() {
		return refs
	}
	value.VisitDirectFinalizationRefs(func(ref types.Value) {
		if ref.IsAnonymous() {
			if _, seen := anons[ref.ID()]; seen {
				return
			}
			anons[ref.ID()] = struct{}{}
		} else if !waifs.Add(ref) {
			return
		}
		refs = append(refs, ref)
	})
	return refs
}

// collectObjectAnonymousRefs adds the anonymous ids obj's checkpointed values
// (its last_move and its property values) reference to out.
func collectObjectAnonymousRefs(obj *Object, out map[types.ObjID]struct{}, retained bool) {
	types.CollectAnonymousRefs(obj.lastMove, out, retained)
	for _, prop := range obj.properties.all() {
		types.CollectAnonymousRefs(prop.value, out, retained)
	}
}

// snapshot returns every holder in id order, the order the directory walks.
func (x *directRefIndex) snapshot() []directRefHolder {
	x.mu.Lock()
	holders := slices.Collect(maps.Values(x.entries))
	x.mu.Unlock()
	slices.SortFunc(holders, func(a, b directRefHolder) int { return cmp.Compare(a.id, b.id) })
	return holders
}

// refreshDirectRefs recomputes id's entry from its published directory image.
// Every noteWaifRootsChanged site calls it, after the change and before the
// epoch moves, for each object whose property values, last_move or existence
// it changed.
func (s *Store) refreshDirectRefs(id types.ObjID) {
	s.publishDirectRefs([]directRefHolder{s.directRefHolder(id)}, 0)
}

// directRefHolder prepares a holder from the published directory image
// without holding the index mutex. The caller holds the publication locks.
func (s *Store) directRefHolder(id types.ObjID) directRefHolder {
	obj := s.load(id)
	s.directRefs.mu.Lock()
	prev := s.directRefs.entries[id]
	s.directRefs.mu.Unlock()
	if holder, ok := diffDirectRefs(prev, id, obj); ok {
		return holder
	}
	return newDirectRefHolder(id, obj)
}

// newDirectRefHolder prepares the holder for the image obj of object id.
func newDirectRefHolder(id types.ObjID, obj *Object) directRefHolder {
	var refs, lastMoveRefs []types.Value
	if validLiveObject(obj) {
		// The dedup sets are made only for a value that may hold a reference,
		// which nearly every object's values do not.
		var waifs *types.WaifSet
		var anons map[types.ObjID]struct{}
		for _, prop := range obj.properties.all() {
			if !prop.value.MayHoldFinalizable() {
				continue
			}
			if waifs == nil {
				waifs = types.NewWaifSet(nil)
				anons = make(map[types.ObjID]struct{})
			}
			refs = appendDirectRefs(refs, prop.value, anons, waifs)
		}
		if obj.lastMove.MayHoldFinalizable() {
			lastMoveRefs = appendDirectRefs(nil, obj.lastMove, make(map[types.ObjID]struct{}), types.NewWaifSet(nil))
		}
	}
	return directRefHolder{id: id, anonymous: validLiveObject(obj) && obj.anonymous, refs: refs, lastMoveRefs: lastMoveRefs}
}

// publishDirectRefs installs a publication's prepared holders together so
// a reader snapshots the index before or after the whole publication.
func (s *Store) publishDirectRefs(holders []directRefHolder, grantSeq uint64) {
	s.directRefs.mu.Lock()
	defer s.directRefs.mu.Unlock()
	for _, holder := range holders {
		prev := s.directRefs.entries[holder.id]
		if c := holder.change; c != nil && len(c.prev) == len(prev.refs) && len(prev.lastMoveRefs) == 0 && &c.prev[0] == &prev.refs[0] {
			prev.refs = c.lost
			s.noteHolderChangeLocked(prev, c.gained, nil, holder.anonymous, grantSeq)
		} else {
			s.noteHolderChangeLocked(prev, holder.refs, holder.lastMoveRefs, holder.anonymous, grantSeq)
		}
		holder.change = nil
		if len(holder.refs) == 0 && len(holder.lastMoveRefs) == 0 {
			delete(s.directRefs.entries, holder.id)
		} else {
			lazySet(&s.directRefs.entries, holder.id, holder)
		}
	}
}

// indexedWaifTop returns the WAIFs live directory objects hold directly, in
// first-seen order over holders by id.
func (s *Store) indexedWaifTop() []types.Value {
	top, _ := s.indexedWaifRoots()
	return top
}

// indexedWaifRoots returns indexedWaifTop and, from the same index snapshot,
// the anonymous seeds of persistentAnonymousReachability: numbered holders'
// direct anonymous references and their last_move references (which may reach
// an anonymous object through a WAIF).
func (s *Store) indexedWaifRoots() (top, anonSeeds []types.Value) {
	set := types.NewWaifSet(nil)
	for _, holder := range s.directRefs.snapshot() {
		for _, ref := range holder.refs {
			if ref.IsAnonymous() {
				if !holder.anonymous {
					anonSeeds = append(anonSeeds, ref)
				}
				continue
			}
			set.Add(ref)
		}
		if !holder.anonymous {
			anonSeeds = append(anonSeeds, holder.lastMoveRefs...)
		}
	}
	return set.Values, anonSeeds
}

// ExpandCommittedAnonymousReachability expands only edges a checkpoint writes.
func (s *Store) ExpandCommittedAnonymousReachability(reachable map[types.ObjID]struct{}, refs map[types.ObjID]struct{}) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	queue := make([]types.ObjID, 0, len(refs))
	for id := range refs {
		queue = append(queue, id)
	}
	s.expandAnonymousReachabilityLocked(reachable, queue, false)
}

// HasAnonymousAtOrAbove reports whether any live anonymous object has an
// identity id >= minID. Orphan-anonymous collection restricts its recycle
// candidates to ids >= minID, so when this returns false the full
// persistent-reachability sweep is a guaranteed no-op and can be skipped —
// on large databases that sweep is far too expensive to pay after every task.
func (s *Store) HasAnonymousAtOrAbove(minID types.ObjID) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	// Every s.anonObjects identity is at most anonHighWater, so a floor above it
	// (a task that created no anonymous object) skips the map.
	if int64(minID) <= s.ids.anonHighWater.Load() {
		for slot := range s.anonObjects.all {
			obj := slot.ptr.Load()
			if obj.id >= minID && validLiveObject(obj) && obj.anonymous {
				return true
			}
		}
	}
	if s.dirAnonymous.Load() == 0 {
		return false
	}
	found := false
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		found = validLiveObject(obj) && obj.anonymous && obj.id >= minID
		return !found
	})
	return found
}

// ExpandAnonymousReachability expands anonymous roots through this transaction's
// object view, including property values staged by the current task. A live-store
// walk cannot see those values until commit and may otherwise collect an object
// that is reachable through the task's in-flight anonymous graph.
func (tx *StoreTxn) ExpandAnonymousReachability(reachable map[types.ObjID]struct{}, refs map[types.ObjID]struct{}) {
	if tx == nil || len(refs) == 0 {
		return
	}

	queue := make([]types.ObjID, 0, len(refs))
	for id := range refs {
		queue = append(queue, id)
	}
	visited := make(map[types.ObjID]struct{}, len(refs))
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if _, seen := visited[id]; seen {
			continue
		}
		visited[id] = struct{}{}

		obj := tx.object(id)
		if !validLiveObject(obj) || !obj.anonymous {
			continue
		}
		reachable[id] = struct{}{}
		nested := make(map[types.ObjID]struct{})
		collectObjectAnonymousRefs(obj, nested, true)
		for nestedID := range nested {
			queue = append(queue, nestedID)
		}
	}
}

func (s *Store) expandAnonymousReachabilityLocked(reachable map[types.ObjID]struct{}, queue []types.ObjID, retained bool) {
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]

		if _, seen := reachable[id]; seen {
			continue
		}

		obj := s.lookupAnonymousLocked(id)
		if obj == nil {
			continue
		}

		reachable[id] = struct{}{}
		nested := make(map[types.ObjID]struct{})
		collectObjectAnonymousRefs(obj, nested, retained)
		for nestedID := range nested {
			queue = append(queue, nestedID)
		}
	}
}

func (s *Store) UnreachableAnonymousValues(reachable map[types.ObjID]struct{}, refs map[types.ObjID]struct{}) []types.Value {
	if len(refs) == 0 {
		return nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	ids := make([]types.ObjID, 0, len(refs))
	for id := range refs {
		if s.lookupAnonymousLocked(id) == nil {
			continue
		}
		if _, keep := reachable[id]; keep {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}

	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	values := make([]types.Value, 0, len(ids))
	for _, id := range ids {
		values = append(values, types.NewAnon(id))
	}
	return values
}

func (s *Store) AnonymousRecycleCandidates(reachable map[types.ObjID]struct{}, minID types.ObjID) []types.ObjID {
	s.mu.RLock()
	defer s.mu.RUnlock()

	candidates := make([]types.ObjID, 0)
	s.rangeAnonymousLocked(func(obj *Object) {
		if obj.id < minID {
			return
		}
		if obj.flags.Has(FlagUser) {
			return
		}
		if _, keep := reachable[obj.id]; keep {
			return
		}
		candidates = append(candidates, obj.id)
	})
	sort.Slice(candidates, func(i, j int) bool { return candidates[i] < candidates[j] })
	return candidates
}

// persistentWaifRootsEntry memoizes the top-level scan for one waifRoots.epoch
// and, for one (waifRoots.epoch, types.WaifGraphEpoch) pair, the expanded
// closure as an immutable set shared by every caller.
type persistentWaifRootsEntry struct {
	epoch      uint64
	top        []types.Value // waifs held directly in property values (through lists/maps), no closure expansion
	anonSeeds  []types.Value // numbered holders' direct anonymous and last_move references
	graphEpoch uint64
	closure    *types.WaifSet // top and anonSeeds expanded through waif and anonymous-object values; read-only once published
}

// PersistentWaifRoots returns every waif reachable from a live object's
// property values, deduplicated by identity. The slice is shared and must be
// treated as read-only; PersistentWaifRootSet is the O(1)-membership form.
func (s *Store) PersistentWaifRoots() []types.Value {
	set := s.PersistentWaifRootSet()
	if set.Values == nil {
		return []types.Value{}
	}
	return set.Values
}

// PersistentWaifRootSet returns the identity set of every waif reachable from
// a live object's property values, through WAIFs and through the anonymous
// objects persistent state reaches. The set is immutable and shared: layer
// additions on it with types.NewWaifSetOver.
//
// Two memos, because the two inputs change at different rates. The top-level
// roots, read from the direct-reference index (the finalizer asks after every
// task that let a WAIF leave scope), are memoized per waifRoots.epoch, which
// every store write that can add or remove a waif from a property value bumps
// (noteWaifRootsChanged). The expansion of
// those roots through current and retained WAIF images is memoized per
// (waifRoots.epoch, types.WaifGraphEpoch), including history retirement.
func (s *Store) PersistentWaifRootSet() *types.WaifSet {
	return s.persistentWaifRootSet(true)
}

// CommittedWaifRootSet excludes history when deciding serialized ownership.
func (s *Store) CommittedWaifRootSet() *types.WaifSet {
	return s.persistentWaifRootSet(false)
}

func (s *Store) persistentWaifRootSet(retained bool) *types.WaifSet {
	s.mu.RLock()
	epoch := s.waifRoots.epoch.Load()
	graphEpoch := types.WaifGraphEpoch()
	entry := s.waifRoots.cache.Load()
	if retained && entry != nil && entry.epoch == epoch && entry.graphEpoch == graphEpoch {
		s.mu.RUnlock()
		return entry.closure
	}
	var top, anonSeeds []types.Value
	if entry != nil && entry.epoch == epoch {
		top, anonSeeds = entry.top, entry.anonSeeds
	} else {
		top, anonSeeds = s.indexedWaifRoots()
	}
	s.mu.RUnlock()

	// Expand outside the store lock over immutable WAIF images. A concurrent
	// reference publication or history retirement moves the graph epoch, so
	// the entry stored below is already stale and the next call recomputes.
	closure := types.NewWaifSet(nil)
	walk := waifAnonymousWalk{set: closure, retained: retained}
	for _, waif := range top {
		walk.add(waif)
	}
	if len(anonSeeds) > 0 {
		seeds := make(map[types.ObjID]struct{})
		for _, ref := range anonSeeds {
			types.CollectAnonymousRefs(ref, seeds, retained)
		}
		for id := range seeds {
			walk.reach(id)
		}
	}
	walk.drain(s)
	if retained {
		s.waifRoots.cache.Store(&persistentWaifRootsEntry{epoch: epoch, top: top, anonSeeds: anonSeeds, graphEpoch: graphEpoch, closure: closure})
	}
	return closure
}

// waifAnonymousWalk adds to set every WAIF reachable from the values and
// anonymous objects given to it, following WAIF properties and the values of
// live anonymous objects: a live anonymous object's values keep their WAIFs
// alive, as Toast's reference counts do.
type waifAnonymousWalk struct {
	set      *types.WaifSet
	retained bool
	seen     map[types.ObjID]struct{} // made on the first anonymous reference
	queue    []types.ObjID
}

func (w *waifAnonymousWalk) reach(id types.ObjID) {
	if w.seen == nil {
		w.seen = make(map[types.ObjID]struct{})
	}
	if _, seen := w.seen[id]; !seen {
		w.seen[id] = struct{}{}
		w.queue = append(w.queue, id)
	}
}

func (w *waifAnonymousWalk) add(value types.Value) {
	w.set.AddReachableReportingAnonymous(value, w.retained, w.reach)
}

// drain follows every anonymous object reached so far. Anonymous images are
// read under the store lock, taken only when there is one to read.
func (w *waifAnonymousWalk) drain(s *Store) {
	if len(w.queue) == 0 {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for len(w.queue) > 0 {
		id := w.queue[0]
		w.queue = w.queue[1:]
		obj := s.lookupAnonymousLocked(id)
		if obj == nil {
			continue
		}
		w.add(obj.lastMove)
		for _, prop := range obj.properties.all() {
			w.add(prop.value)
		}
	}
}

// AddReachableWaifs adds to set every WAIF reachable from values and from the
// live anonymous objects anons names, through WAIF properties and anonymous
// objects' values, over retained WAIF images. Members of set (and its base)
// are not expanded again.
func (s *Store) AddReachableWaifs(set *types.WaifSet, values []types.Value, anons map[types.ObjID]struct{}) {
	walk := waifAnonymousWalk{set: set, retained: true}
	for _, value := range values {
		walk.add(value)
	}
	for id := range anons {
		walk.reach(id)
	}
	walk.drain(s)
}

// finalizerKey is the identity of a WAIF or anonymous object.
type finalizerKey struct {
	waif bool
	anon types.ObjID
	id   types.WaifIdentity
}

func finalizerKeyOf(ref types.Value) finalizerKey {
	if ref.Type() == types.TYPE_WAIF {
		return finalizerKey{waif: true, id: ref.WaifIdentity()}
	}
	return finalizerKey{anon: ref.ID()}
}

// noteHolderChangeLocked reports to the finalizer tags of task-created values
// every reference id's index entry gains or loses: a gained one is a
// publication, which escapes the value, or leaves it tentative under an
// exclusive grant when the holder is numbered. Values no task created carry
// no tag and cost one load each. Caller holds directRefs.mu.
func (s *Store) noteHolderChangeLocked(prev directRefHolder, refs, lastMoveRefs []types.Value, anonymousHolder bool, grantSeq uint64) {
	var gained, lost map[finalizerKey]*types.FinalizerTag
	collect := func(into *map[finalizerKey]*types.FinalizerTag, values ...[]types.Value) {
		for _, list := range values {
			for _, ref := range list {
				tag := s.FinalizerTag(ref)
				if tag.Creator() == 0 {
					continue
				}
				if *into == nil {
					*into = make(map[finalizerKey]*types.FinalizerTag)
				}
				(*into)[finalizerKeyOf(ref)] = tag
			}
		}
	}
	collect(&gained, refs, lastMoveRefs)
	collect(&lost, prev.refs, prev.lastMoveRefs)
	if len(gained) == 0 && len(lost) == 0 {
		return
	}
	// An anonymous holder (a directory-resident fixture) is never a tentative
	// publication; its holder count would be meaningless.
	if anonymousHolder || prev.anonymous {
		grantSeq = 0
	}
	for key, tag := range gained {
		if _, kept := lost[key]; kept {
			continue
		}
		tag.NotePublished(grantSeq)
	}
	for key, tag := range lost {
		if _, kept := gained[key]; kept {
			continue
		}
		tag.NoteUnpublished()
	}
}

// FinalizerTag returns the finalizer tag of a WAIF or of a task-created
// anonymous object, or nil.
func (s *Store) FinalizerTag(ref types.Value) *types.FinalizerTag {
	switch {
	case ref.Type() == types.TYPE_WAIF:
		return ref.WaifFinalizerTag()
	case ref.IsAnonymous():
		if tag, ok := s.anonTags.Load(ref.ID()); ok {
			return tag.(*types.FinalizerTag)
		}
	}
	return nil
}

// StampFinalizerCreator records taskID as the creator of a new WAIF or
// anonymous object, before anything else can hold it.
func (s *Store) StampFinalizerCreator(value types.Value, taskID int64) {
	if s == nil || taskID <= 0 {
		return
	}
	switch {
	case value.Type() == types.TYPE_WAIF:
		value.WaifFinalizerTag().Stamp(taskID)
	case value.IsAnonymous():
		tag := new(types.FinalizerTag)
		tag.Stamp(taskID)
		s.anonTags.Store(value.ID(), tag)
	}
}

// MarkFinalizersEscaped records that every WAIF and anonymous object value
// holds directly (through lists and maps) may now be held outside the task
// that created it. A value inside a WAIF's or an anonymous object's property
// was marked when it was written there, so the walk stops at them.
func (s *Store) MarkFinalizersEscaped(value types.Value) {
	if s == nil || !value.MayHoldFinalizable() {
		return
	}
	value.VisitDirectFinalizationRefs(func(ref types.Value) {
		s.FinalizerTag(ref).MarkEscaped()
	})
}

// forgetFinalizerTag drops the tag of an anonymous object that was recycled.
func (s *Store) forgetFinalizerTag(id types.ObjID) {
	s.anonTags.Delete(id)
}

// ReferencedAnonymousIDs returns every anonymous id that seeds or a live
// numbered object's properties reference, followed through the properties of
// the live anonymous objects among them. Unlike the reachability walks it
// keeps ids of objects that are no longer live, so a check can ask whether a
// recycled object is still referenced (the finalization oracle).
func (s *Store) ReferencedAnonymousIDs(seeds map[types.ObjID]struct{}) map[types.ObjID]struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	start := make(map[types.ObjID]struct{}, len(seeds))
	for id := range seeds {
		start[id] = struct{}{}
	}
	for _, holder := range s.directRefs.snapshot() {
		if holder.anonymous {
			continue
		}
		for _, ref := range holder.refs {
			types.CollectAnonymousRefs(ref, start, true)
		}
		for _, ref := range holder.lastMoveRefs {
			types.CollectAnonymousRefs(ref, start, true)
		}
	}
	referenced := make(map[types.ObjID]struct{}, len(start))
	queue := make([]types.ObjID, 0, len(start))
	for id := range start {
		queue = append(queue, id)
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if _, seen := referenced[id]; seen {
			continue
		}
		referenced[id] = struct{}{}
		if obj := s.lookupAnonymousLocked(id); obj != nil {
			nested := make(map[types.ObjID]struct{})
			collectObjectAnonymousRefs(obj, nested, true)
			for nestedID := range nested {
				queue = append(queue, nestedID)
			}
		}
	}
	return referenced
}
