package store

import (
	"hash/maphash"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// store_resolve_cache.go — allocation-free ancestry walks (Part A), a
// per-transaction memo of verb/property resolution (Part B), and store-level
// memos of both (Part C).
//
// PART A — reusable walk scratch.
//
// findVerb and findProperty re-walked the ancestry chain from scratch on every
// verb call and every property access, each walk allocating a fresh
// pending-object slice and `visited` map. On the 16-player mongoose profile that was
// 11.5M queue allocations and 5.1M visited-map allocations (findProperty alone,
// 6.3% of alloc_objects) plus findVerb at 4.4%. The walk state is now reusable
// scratch hanging off the StoreTxn, so a steady-state walk allocates nothing.
//
// PART B — per-transaction resolution memo.
//
// The memo is keyed by (start object, QUERIED name) and stores the resolution
// result plus the exact list of objects the walk visited. It is deliberately
// PER-TRANSACTION rather than store-global, stamped by the txn's own snapshot:
//
//   - A StoreTxn is a fixed MVCC snapshot (readTS, store_txn.go BeginSnapshot)
//     and lives for a whole task slice (engine/task_runtime.go begins one
//     per attempt and only replaces it after a commit), which on the mongoose
//     workload is hundreds to thousands of verb calls and property reads. So the
//     memo has a real working set to amortize over.
//   - A store-global memo stamped with the global commit clock would be WRONG
//     for any transaction whose readTS lags the clock (a long-running or
//     retried task reads an older snapshot through the slot history —
//     StoreTxn.objectLocked). It would only be usable when
//     tx.readTS == clock, which is exactly the case a global epoch cannot
//     cheaply prove per lookup. Scoping the memo to the snapshot that produced
//     it removes that class of bug entirely.
//   - A per-txn memo needs no lock. StoreTxn is single-goroutine by
//     construction: tx.object writes the unsynchronized tx.objects map on the
//     pure-READ path, so two goroutines sharing one txn would already be a
//     data race.
//
// CORRECTNESS: read-tracking is preserved exactly. The walk records every
// object it visited and whether it marked a scan or a read on it; a memo hit
// replays those same mark calls (replayVerbSteps / replayPropSteps below)
// before returning, so tx.verbScans/verbReads/propertyScans/propertyReads end
// up identical to an uncached run and committed-write conflict detection is
// unaffected.
//
// CORRECTNESS: an unowned object in tx.objects is an immutable published
// image or read clone. Local verb records and property records on unowned
// paths check that their bindings are still unowned, since a private copy can
// be mutated in place. A successful property resolution through a private
// object can be reused at the same private-mutation generation because the
// original walk or replay already made its marks. Mutable access, staged
// creation and the fast slot writer advance that generation. Live adoption,
// flush and other replacements of bindings or read sets clear the memo.
//
// Adopting or forgetting an object clears the memo before replacing an
// unowned binding. Local walk records also verify their object pointers.
//
// PART C — store-level resolution memos (sharedResolveMemo).
//
// Most per-transaction misses are a transaction's first lookup of a key, so
// verb dispatch and property resolution are also memoized across transactions,
// each memo guarded by its own shape clock: an entry made on a snapshot at or
// after the clock answers any snapshot at or after it, since nothing that
// could change a walk's path or stopping point has happened in between. A
// reading transaction that uses an entry depends on the clock instead of on
// marks along the path, and fails validation if the clock moves past its
// snapshot; a writing transaction gets the walk's exact marks. See
// lookupVerbDispatchMemo and lookupPropMemo.

// resolveCacheCap bounds the verb memo, propResolveCap the property memo. MOO
// code can synthesize unlimited distinct verb and property names, so a memo is
// dropped wholesale once it reaches its cap: the house pattern from
// builtins/regexcache.go.
const resolveCacheCap = 512

// objIDSetLinearMax is the size at which the walk's visited set stops being a
// linearly-scanned slice and promotes to a map. Real ancestry chains are
// shallow (< 8 on mongoose), where a linear scan of an already-hot slice beats
// hashing; the promotion keeps a pathological wide graph from going quadratic.
const objIDSetLinearMax = 24

// objIDSet is a reusable "visited" set for one ancestry walk.
type objIDSet struct {
	list []types.ObjID
	set  map[types.ObjID]struct{}
}

func (s *objIDSet) reset() {
	s.list = s.list[:0]
	if s.set != nil {
		clear(s.set)
	}
}

// add records id and reports whether it was NEWLY added (not already visited).
func (s *objIDSet) add(id types.ObjID) bool {
	if s.set != nil {
		if _, ok := s.set[id]; ok {
			return false
		}
		s.set[id] = struct{}{}
		return true
	}
	for _, v := range s.list {
		if v == id {
			return false
		}
	}
	s.list = append(s.list, id)
	if len(s.list) > objIDSetLinearMax {
		s.set = make(map[types.ObjID]struct{}, 2*len(s.list))
		for _, v := range s.list {
			s.set[v] = struct{}{}
		}
	}
	return true
}

// verbWalkStep records one object VISITED by a verb-resolution walk: the
// pointer tx.object returned for it (so a replay can prove the txn's view of
// that object is unchanged) and whether the walk marked a verb scan on it.
type verbWalkStep struct {
	id      types.ObjID
	obj     *Object
	scanned bool
}

// propWalkStep is the property-walk counterpart. `valid` mirrors
// validLiveObject(obj) (an invalid object records an absence dependency);
// `found` distinguishes the markPropertyRead case from the markPropertyScan
// case. A found step keeps only the version the walk read: the name it read
// is the walk's key, and the memo stores millions of steps, so a whole
// Property per step was most of the bytes the memo allocated. A record of a
// store-level memo hit (lookupPropMemo) also uses an invalid-flagged step, for
// its start object, which it checks but does not mark.
type propWalkStep struct {
	id      types.ObjID
	obj     *Object
	version uint64
	valid   bool
	found   bool
	owned   bool // obj is a private copy (set by replayPropMemo)
}

// verbScratch is the reusable state of one verb-ancestry walk.
type verbScratch struct {
	stack   []types.ObjID
	visited objIDSet
	steps   []verbWalkStep
	inUse   bool
}

// propScratch is the reusable state of one property-ancestry walk.
type propScratch struct {
	queue   []types.ObjID
	visited objIDSet
	steps   []propWalkStep
	inUse   bool
}

// plainScratch holds the worklist and visited set for property descendant walks.
type plainScratch struct {
	stack   []types.ObjID
	visited objIDSet
	inUse   bool
}

// The direct transaction is shared between goroutines, so its walks cannot use
// its own scratch: each takes one from these pools and puts it back. A direct
// walk's steps are never read (its memos are off), so it returns none.
var (
	directVerbScratch  = sync.Pool{New: func() any { return new(verbScratch) }}
	directPropScratch  = sync.Pool{New: func() any { return new(propScratch) }}
	directPlainScratch = sync.Pool{New: func() any { return new(plainScratch) }}
)

// verbResolveKey keys the verb memo by the QUERIED name, verbatim. Storing the
// resolved target under the exact string the caller asked for is what preserves
// alias and `*` wildcard semantics (matchVerbNameLowered): the memo never has
// to reproduce the matching rules, only the answer they produced. Keeping the
// raw (not lowercased) name also means a case variant simply occupies its own
// entry instead of relying on the map's key canonicalization holding.
type verbResolveKey struct {
	objID          types.ObjID
	name           string
	requireExecute bool
	parentOnly     bool
}

type verbResolveEntry struct {
	verb *Verb // nil records a negative resolution (verb not found)
	walk *verbWalkRecord
	// memo, when set, identifies a store-level dispatch memo hit. memoSeen
	// records the marks it supplied, and verb identifies the marked verb on
	// an immutable definer (see lookupVerbDispatchMemo).
	memo     *verbDispatchMemoEntry
	definer  types.ObjID
	memoSeen uint8
	// provenAt is the dispatch shape clock this transaction last checked the
	// memo's path at. The answer holds until the clock moves again.
	provenAt uint64
}

// Only ancestry walks need their own steps and error. Shared memo hits keep
// that information in the shared entry, so their transaction slots stay small.
type verbWalkRecord struct {
	steps []verbWalkStep
	// err is the exact error value the miss produced, memoized alongside it.
	// A "verb not found" error is built with fmt.Errorf on every failed lookup,
	// and MOO code probes for absent verbs constantly (:huh dispatch,
	// respond_to). Since the message is a pure function of the queried name —
	// which is part of the key — reusing the value is indistinguishable from
	// rebuilding it, minus three allocations per probe.
	err error
}

type propResolution uint8

const (
	resolveDiscard propResolution = iota + 1 // zero is an ordinary value lookup
	resolveMetadata
)

type propResolveKey struct {
	objID types.ObjID
	name  string
	// Metadata has a receiver existence mark and may have no provider
	// dependency. A discarded read has a resolved value but no existence mark.
	kind propResolution
}

type propResolveEntry struct {
	query propResolveKey
	// ownedAt is len(tx.owned) when the path was last seen to hold no private
	// object. A transaction only gains private objects while it keeps its memo,
	// so an unchanged count needs no second look.
	ownedAt         int
	ownedGeneration uint64
	// exists is set once a caller that had recorded the receiver's existence
	// was answered from this record.
	exists bool
	// Writers can reuse the immutable path after recording its exact marks.
	// Unowned bindings stay unchanged until invalidateResolveCaches.
	memo  *propMemoEntry
	prop  Property
	ec    types.ErrorCode // E_PROPNF records a negative resolution
	key   string          // the canonical name every found step read
	steps []propWalkStep
}

// propResolveCache holds only one snapshot's memo records. Release returns
// the empty storage to the pool once the snapshot is no longer usable.
type propResolveCache struct {
	entries []propResolveEntry
	// slots is an open-addressed table over entries: one more than an entry's
	// index, or zero. Its length is a power of two and it is never more than
	// half full.
	slots []uint16
	steps []propWalkStep
	// WAIF reads and writes reuse a successful snapshot resolution that
	// already recorded both the class existence and property reads.
	waifRead waifReadMemo
	// Nonzero once a resolution through a private object is filed.
	ownedGeneration uint64
	ownedName       string
	ownedNames      uint8
	hasOwnedRead    bool
}

const (
	propResolveMinSlots = 64
	// propResolveCap bounds the table. A task that walks the world resolves
	// thousands of distinct properties and comes back to them.
	propResolveCap = 8192
)

var propResolveCachePool = sync.Pool{New: func() any {
	return &propResolveCache{slots: make([]uint16, propResolveMinSlots)}
}}

func (cache *propResolveCache) clear() {
	cache.waifRead = waifReadMemo{}
	if len(cache.entries) != 0 {
		clear(cache.entries)
		cache.entries = cache.entries[:0]
		clear(cache.slots)
	}
	clear(cache.steps)
	cache.steps = cache.steps[:0]
	cache.ownedGeneration = 0
	cache.ownedName = ""
	cache.ownedNames = 0
	cache.hasOwnedRead = false
}

// find returns key's record, or nil, and the slot that holds it or would. The
// record is good until the next put or clear.
func (cache *propResolveCache) find(key propResolveKey) (*propResolveEntry, uint64) {
	mask := uint64(len(cache.slots) - 1)
	h := (maphash.String(resolveSeed, key.name) ^ uint64(key.objID)) * 0x9e3779b97f4a7c15
	h ^= uint64(key.kind) * 0x9e3779b97f4a7c15
	for at := h >> 32 & mask; ; at = (at + 1) & mask {
		i := cache.slots[at]
		if i == 0 {
			return nil, at
		}
		if entry := &cache.entries[i-1]; entry.query == key {
			return entry, at
		}
	}
}

// liveProperty answers FindLiveProperty from a record that already holds the
// receiver's existence as well as the property, through immutable objects only.
// The transaction has every mark both would make.
func (tx *StoreTxn) liveProperty(objID types.ObjID, name string) (PropertyView, types.ErrorCode, bool) {
	cache := tx.propResolve
	if cache == nil || tx.live() {
		return PropertyView{}, types.E_NONE, false
	}
	entry, _ := cache.find(propResolveKey{objID: objID, name: name})
	if entry == nil || !entry.exists || entry.ownedGeneration != 0 || !entry.current(tx, nil) {
		return PropertyView{}, types.E_NONE, false
	}
	if len(tx.owned) != 0 {
		isolationprobe.Note("property_writer_memo")
	}
	if entry.ec != types.E_NONE {
		return PropertyView{}, entry.ec, true
	}
	return entry.prop.View(entry.key), types.E_NONE, true
}

// accessRecord returns the transaction's current record of an access-only
// resolution, or nil.
func (tx *StoreTxn) accessRecord(key propResolveKey) *propResolveEntry {
	cache := tx.propResolve
	if cache == nil || tx.live() {
		return nil
	}
	entry, _ := cache.find(key)
	if entry == nil || !entry.current(tx, nil) {
		return nil
	}
	if len(tx.owned) != 0 {
		isolationprobe.Note("property_writer_memo")
	}
	return entry
}

// put files entry, replacing the record of the same query.
func (cache *propResolveCache) put(entry propResolveEntry) {
	if old, at := cache.find(entry.query); old != nil {
		*old = entry
	} else {
		if 2*len(cache.entries) >= len(cache.slots) {
			cache.slots = make([]uint16, 2*len(cache.slots))
			for i := range cache.entries {
				_, at := cache.find(cache.entries[i].query)
				cache.slots[at] = uint16(i + 1)
			}
			_, at = cache.find(entry.query)
		}
		cache.entries = append(cache.entries, entry)
		cache.slots[at] = uint16(len(cache.entries))
	}
}

// invalidateOwnedPropResolve invalidates results that could depend on a
// private object while keeping records for immutable paths.
func (tx *StoreTxn) invalidateOwnedPropResolve() {
	if cache := tx.propResolve; cache != nil {
		if cache.ownedGeneration != 0 {
			cache.invalidateOwned()
		} else {
			cache.waifRead = waifReadMemo{}
		}
	}
}

func (cache *propResolveCache) invalidateOwned() {
	cache.ownedGeneration++
	cache.waifRead = waifReadMemo{}
	cache.ownedName = ""
	cache.ownedNames = 0
	cache.hasOwnedRead = false
}

// A cached slot write changes only that property's value and clear state.
// A memo holding one canonical name can survive writes to a different slot.
func (cache *propResolveCache) invalidateOwnedPropValue(name string) {
	if cache.ownedNames == 0 {
		cache.hasOwnedRead = false
	} else if cache.ownedNames > 1 || cache.ownedName == name {
		cache.invalidateOwned()
	}
}

// verbMemoActive gates the store-global verb dispatch memo. A memo entry names
// its definer and verb-list index, so it stays exact while every private copy
// keeps the snapshot's verb lists and parents: property-value, location and
// verb-code writes privatize objects without changing dispatch. Verb deletion
// and explicit invalidation set privateVerbShape; topology and verb-definition
// builtins mutate the live store, which disables the memo in
// materializeVerbMemoMarks. Commit still fails a memo user whose snapshot
// predates a verb-shape change (validateVerbReadsLocked).
func (tx *StoreTxn) verbMemoActive(key verbResolveKey) bool {
	// A fresh numbered leaf has no descendants in the snapshot. The
	// decentralized recycle path likewise accepts only childless objects.
	// Neither changes resolution for any existing, unrelated receiver.
	return !tx.live() && !tx.privateVerbShape &&
		tx.createdObject(key.objID) == nil && !tx.isRecycledStaged(key.objID)
}

// invalidateResolveCaches drops both memos. Called from the paths that REPLACE
// a txn object-cache binding or the txn read set without owning the object
// (AdoptLive*, ForgetObject, MarkLiveMutated, Commit/Flush).
func (tx *StoreTxn) invalidateResolveCaches() {
	if tx == nil {
		return
	}
	tx.seenValid, tx.lastFlags = seenObjects{}, nil
	tx.invalidateVerbAndWriteCaches()
	tx.clearPropResolve()
	tx.invalidateWaifClasses()
	tx.invalidateObjectBytes()
}

func (tx *StoreTxn) invalidateVerbAndWriteCaches() {
	tx.forgetAncestry()
	tx.clearLastPropWrite()
	tx.verbResolveGen++
	clear(tx.verbResolve)
}

func (tx *StoreTxn) clearPropResolve() {
	if cache := tx.propResolve; cache != nil {
		cache.clear()
	}
}

func (tx *StoreTxn) releasePropResolve() {
	if cache := tx.propResolve; cache != nil {
		tx.propResolve = nil
		cache.clear()
		// Do not keep one long task's storage for every later one.
		if cap(cache.steps) > resolveCacheCap {
			cache.steps = nil
		}
		if len(cache.slots) > 2*resolveCacheCap {
			cache.entries, cache.slots = nil, make([]uint16, propResolveMinSlots)
		}
		propResolveCachePool.Put(cache)
	}
}

// verbStepsCurrent reports whether the txn's view of every object the recorded
// walk visited is still the identical immutable, unowned *Object pointer.
func (tx *StoreTxn) verbStepsCurrent(steps []verbWalkStep) bool {
	for i := range steps {
		if tx.owned[steps[i].id] != 0 || tx.objects.value(steps[i].id) != steps[i].obj {
			return false
		}
	}
	return true
}

// replayVerbSteps re-registers the read set the recorded walk produced. It is
// only called after verbStepsCurrent has passed for the WHOLE list, so the
// marks are never applied partially.
func (tx *StoreTxn) replayVerbSteps(steps []verbWalkStep) {
	for i := range steps {
		if steps[i].scanned {
			tx.markVerbScan(steps[i].id, steps[i].obj)
		} else {
			tx.markResolutionAbsence(steps[i].id, steps[i].obj)
		}
	}
}

// propStepsCurrent reports whether the txn's view of every object the recorded
// walk visited is still the identical, unowned *Object pointer. root, when not
// nil, is the txn's view of the walk's first object, so its map lookup is
// skipped. A transaction that owns nothing skips the ownership checks.
func (tx *StoreTxn) propStepsCurrent(steps []propWalkStep, root *Object) bool {
	i := 0
	if root != nil && len(steps) > 0 {
		if root != steps[0].obj {
			return false
		}
		i = 1
	}
	for ; i < len(steps); i++ {
		if tx.objects.value(steps[i].id) != steps[i].obj {
			return false
		}
	}
	return len(tx.owned) == 0 || !tx.anyPropStepOwned(steps)
}

// anyPropStepOwned reports whether the txn owns an object steps visited.
func (tx *StoreTxn) anyPropStepOwned(steps []propWalkStep) bool {
	for i := range steps {
		if tx.owned[steps[i].id] != 0 {
			return true
		}
	}
	return false
}

func (entry *propResolveEntry) current(tx *StoreTxn, root *Object) bool {
	if entry.ownedGeneration != 0 {
		cache := tx.propResolve
		return cache != nil && cache.ownedGeneration == entry.ownedGeneration
	}
	if entry.ownedAt == len(tx.owned) {
		return true
	}
	if entry.memo == nil {
		if !tx.propStepsCurrent(entry.steps, root) {
			return false
		}
	} else {
		for _, step := range entry.memo.path {
			if tx.owned[step.id] != 0 {
				return false
			}
		}
	}
	entry.ownedAt = len(tx.owned)
	return true
}

func (tx *StoreTxn) replayPropSteps(key string, steps []propWalkStep) {
	for i := range steps {
		st := &steps[i]
		if !st.valid {
			// The read-only memo also records a checked but unmarked live root.
			if !validLiveObject(st.obj) {
				tx.markResolutionAbsence(st.id, st.obj)
			}
			continue
		}
		if st.found {
			// The read set needs only the version. Conflict diagnostics also
			// record the value read, from the step's object: propStepsCurrent
			// proved it is the immutable image the walk read.
			prop := Property{version: st.version}
			if tx.diag != nil {
				if full, ok := st.obj.properties.lookup(key); ok {
					prop = full
				}
			}
			if st.owned {
				tx.markPropertyReadKey(st.id, key, prop)
			} else if !tx.readOnlyMode {
				// Staging a write takes a private copy first, so a slot of an
				// object the transaction has not copied has no staged write.
				tx.recordPropertyRead(propertyReadKey{objID: st.id, name: key}, prop)
			}
		} else {
			tx.markPropertyShapeScan(st.id, st.obj)
		}
	}
}

// A successful later check proves a path at that cut, not at every
// intermediate snapshot: an override could be set and cleared between
// checks. Older readers must start from the original proof and consult
// their own object images. Never use a path from a future shape.
type memoProof struct {
	producedAt     uint64
	checkedThrough atomic.Uint64
}

func (p *memoProof) validateAt(tx *StoreTxn, last uint64, changed func(uint64) bool) bool {
	through := p.checkedThrough.Load()
	if tx.readTS < last {
		return p.producedAt <= tx.readTS && !changed(p.producedAt)
	}
	if through < last {
		if changed(through) {
			return false
		}
		if len(tx.owned) == 0 {
			p.checkedThrough.CompareAndSwap(through, last)
		}
	}
	return true
}

type verbDispatchMemoEntry struct {
	memoProof
	sitePath atomic.Pointer[verbSitePath]
	found    bool
	definer  types.ObjID
	// The shape clock protects definition order; first aliases are not unique.
	index int
	// path lists the objects the producing walk scanned, in order. While the
	// shape clock holds, a walk on any later snapshot scans the same objects,
	// so a writing txn can record exact scan marks without re-matching names.
	path []types.ObjID
	// err is the "verb not found" error the producing walk built for a miss.
	// Its text is a pure function of the queried name, which is part of the
	// key, and callers only test it for nil or read its text, so every txn
	// hitting the miss returns this value instead of building its own.
	err error
}

// changedAncestor checks the verb-list and parent stamp on every scanned
// object, including a negative lookup. The accessor supplies either the
// selected snapshot or the live image under the publication lock.
func (entry *verbDispatchMemoEntry) changedAncestor(since uint64, object func(types.ObjID) *Object, checkChildren bool) (types.ObjID, bool) {
	for _, id := range entry.path {
		obj := object(id)
		if !validLiveObject(obj) || obj.verbVersion > since || checkChildren && obj.childrenVersion > since {
			return id, true
		}
	}
	return types.ObjNothing, false
}

// lookupVerbDispatchMemo consults the store-level dispatch memo. A hit
// defers the path's scan marks until validation or first write, plus the usual read
// mark on the resolved verb, which is first fetched from this txn's view of
// the definer so a concurrent code edit is seen exactly as it would be by a walk.
// err is the "verb not found" error of a negative resolution.
//
// local is the txn's own record of an earlier hit on this key, if any. It
// carries the memo entry and which of the marks this txn already holds, so a
// verb called in a loop pays the shared map's lookup and both marks once, and a
// repeat immutable hit only re-checks the clock. The record lives in
// tx.verbResolve. Privatizing a header preserves its verb nodes and marks.
// Changing verb code or shape, replacing live bindings or removing read
// marks invalidates those records.
//
// On a hit, record is what tx.verbResolve[key] holds when it returns.
func (tx *StoreTxn) lookupVerbDispatchMemo(key verbResolveKey, local verbResolveEntry) (verb *Verb, definer types.ObjID, record verbResolveEntry, err error, hit bool) {
	s := tx.store
	if s == nil || tx.verbMemoDisabled || tx.liveMutated {
		// A live-mutated txn commits through the coarse path, which validates
		// scan marks, not the clock; it must never hold mark-less resolutions.
		return nil, types.ObjNothing, local, nil, false
	}
	entry := local.memo
	if entry == nil {
		raw, ok := s.dispatch.load(key)
		if !ok {
			return nil, types.ObjNothing, local, nil, false
		}
		entry = raw
		local = verbResolveEntry{} // a stale walk record says nothing about entry
	}
	// Read the entry before the clock. A concurrent publisher can replace
	// the shared entry with one newer than this snapshot.
	last := s.dispatch.shapeChangeTS.Load()
	if !entry.validateAt(tx, last, func(through uint64) bool {
		// A lookup after an edit on this path must walk the old snapshot
		// and record its exact scans, invalidating any call-site copy.
		// The snapshot alone cannot reveal the concurrent edit. Verb and
		// child stamps advance even when the edit was later undone.
		if tx.readTS < last {
			if !tx.locked {
				shard := s.mu.lockReader()
				defer shard.RUnlock()
			}
			_, changed := entry.changedAncestor(through, s.liveObjectLocked, true)
			return changed
		}
		// Numbered creation changes the child set of its parents. Rebuild
		// shared paths touching those objects, without aborting transactions
		// that already observed the same upward dispatch path.
		_, changed := entry.changedAncestor(through, tx.object, true)
		return changed
	}) {
		return nil, types.ObjNothing, local, nil, false
	}
	local.provenAt = last
	// A txn that has staged writes will be validated at commit; give it the
	// walk's exact scan marks rather than a dependency on the global shape
	// clock, which every coarse commit advances.
	// A reader inside an exclusive hold must distinguish changes to
	// this path from unrelated edits when deciding whether to wait.
	precise := len(tx.owned) > 0 || tx.overlapsHold
	need := verbMemoNoted
	if precise {
		need = verbMemoReplayed
	}
	if !entry.found {
		if local.memoSeen < need {
			if !tx.recordVerbMemoHit(key, entry, precise) {
				return nil, types.ObjNothing, local, nil, false
			}
			local.memo, local.memoSeen, local.definer = entry, need, types.ObjNothing
			tx.storeVerbResolveEntry(key, local)
		}
		return nil, types.ObjNothing, local, entry.err, true
	}
	// A marked verb from an unowned definer is immutable. Rebinding the
	// definer or dropping its read marks invalidates this local record.
	// A transaction that began writing must still replay the memo's scans.
	if local.verb != nil && local.memoSeen >= need {
		return local.verb, entry.definer, local, nil, true
	}
	obj := tx.object(entry.definer)
	if !validLiveObject(obj) {
		return nil, types.ObjNothing, local, nil, false
	}
	if entry.index < 0 || entry.index >= len(obj.verbList) {
		return nil, types.ObjNothing, local, nil, false
	}
	verb = obj.verbList[entry.index]
	if verb == nil || (key.requireExecute && !verb.perms.Has(VerbExecute)) {
		return nil, types.ObjNothing, local, nil, false
	}
	if local.memoSeen < need && !tx.recordVerbMemoHit(key, entry, precise) {
		return nil, types.ObjNothing, local, nil, false
	}
	// An unowned definer is an immutable image, so the same *Verb yields the
	// same read mark; a private copy can be edited in place and is re-marked.
	marked := verb
	if precise && tx.owned[entry.definer] != 0 {
		marked = nil
	}
	if marked == nil || local.verb != marked {
		tx.markVerbRead(entry.definer, verb)
	}
	if local.memoSeen < need || local.verb != marked {
		local.memo, local.verb, local.definer = entry, marked, entry.definer
		local.memoSeen = max(local.memoSeen, need)
		tx.storeVerbResolveEntry(key, local)
	}
	return verb, entry.definer, local, nil, true
}

var verbResolvePool = sync.Pool{New: func() any {
	return make(map[verbResolveKey]verbResolveEntry)
}}

// A publishing commit clears its map for direct handoff to BeginSnapshotAfter.
// Recycle populated maps from readers once their references have been cleared.
func (tx *StoreTxn) releaseVerbResolve() {
	if len(tx.verbResolve) > 0 {
		clear(tx.verbResolve)
		verbResolvePool.Put(tx.verbResolve)
		tx.verbResolve = nil
	}
}

// storeVerbResolveEntry files a private resolution or a dispatch memo hit.
// A whole-cache invalidation empties the existing map so the next burst of
// lookups can reuse its backing.
func (tx *StoreTxn) storeVerbResolveEntry(key verbResolveKey, use verbResolveEntry) {
	if tx.verbResolve == nil {
		tx.verbResolve = verbResolvePool.Get().(map[verbResolveKey]verbResolveEntry)
	} else if _, present := tx.verbResolve[key]; present {
		tx.verbResolveGen++
	} else if len(tx.verbResolve) >= resolveCacheCap {
		tx.verbResolveGen++
		clear(tx.verbResolve)
	}
	tx.verbResolve[key] = use
}

const (
	verbMemoNoted    uint8 = 1 // listed in verbMemoHits
	verbMemoReplayed uint8 = 2 // its walk path's scan marks are recorded
)

// recordVerbMemoHit gives the txn what it must hold for a memo resolution:
// the walk's scan marks when precise, otherwise a place in verbMemoHits. Both
// last for the txn, so each is recorded the first time an entry is used, not on
// every call of a verb called in a loop. It reports false when the path cannot
// be replayed.
func (tx *StoreTxn) recordVerbMemoHit(key verbResolveKey, entry *verbDispatchMemoEntry, precise bool) bool {
	if tx.readOnlyMode {
		return true
	}
	var seen uint8
	if tx.meta != nil {
		seen = tx.meta.verbMemoSeen[entry]
	}
	if precise {
		if seen == verbMemoReplayed {
			return true
		}
		if !tx.replayMemoPath(entry.path) {
			return false
		}
		tx.setVerbMemoSeen(entry, verbMemoReplayed)
		return true
	}
	if seen == 0 {
		tx.noteVerbMemoHit(key)
		tx.setVerbMemoSeen(entry, verbMemoNoted)
	}
	return true
}

func (tx *StoreTxn) setVerbMemoSeen(entry *verbDispatchMemoEntry, state uint8) {
	lazySet(&tx.ensureMeta().verbMemoSeen, entry, state)
}

// replayMemoPath records a verb-scan mark for every object on a memoized walk
// path. It marks nothing and reports false if any object is no longer valid in
// this txn's view, so the caller can fall back to a real walk.
func (tx *StoreTxn) replayMemoPath(path []types.ObjID) bool {
	for _, id := range path {
		if !validLiveObject(tx.object(id)) {
			return false
		}
	}
	for _, id := range path {
		tx.markVerbScan(id, tx.object(id))
	}
	return true
}

func (tx *StoreTxn) noteVerbMemoHit(key verbResolveKey) {
	isolationprobe.Note("verb_memo")
	tx.usedVerbMemo = true
	m := tx.ensureMeta()
	m.verbMemoHits = append(m.verbMemoHits, key)
}

// PrepareLiveMutation must run before a task's first direct mutation of the
// live store (a staged-topology flush or a coarse builtin). Those mutations
// move dispatch.shapeChangeTS themselves, after which the memo's single clock check
// cannot distinguish the task's own change from a concurrent one and a
// live-mutated task cannot retry. So every resolution taken from the memo is
// re-walked here, on the snapshot the memo hit was equivalent to, into the
// ordinary per-ancestor scan marks that the coarse commit validates under the
// store lock; the memo is then off for the rest of the txn.
//
// Whole-store reads go too: they name no object the mutation could adopt, so the
// commit could not tell the task's own change from a concurrent one. A boundary
// that took the gate has just validated them, and nothing else commits before
// this task does.
func (tx *StoreTxn) PrepareLiveMutation() {
	if tx == nil || tx.direct {
		return
	}
	if tx.meta != nil {
		tx.meta.directoryScans = nil
		tx.meta.recycledReads = slices.DeleteFunc(tx.meta.recycledReads, func(r recycledRead) bool { return r.listed })
	}
	tx.materializeMemoMarks()
}

// materializeMemoMarks turns every resolution taken from a store-level memo
// into the walk's own marks and turns both memos off (PrepareLiveMutation).
func (tx *StoreTxn) materializeMemoMarks() {
	tx.materializeVerbMemoMarks()
	tx.materializePropMemoMarks()
}

func (tx *StoreTxn) materializeVerbMemoMarks() {
	tx.verbMemoDisabled = true
	if !tx.usedVerbMemo {
		return
	}
	var hits []verbResolveKey
	if tx.meta != nil {
		hits = tx.meta.verbMemoHits
		tx.meta.verbMemoHits = nil
		tx.meta.verbMemoSeen = nil
	}
	tx.usedVerbMemo = false
	for _, key := range hits {
		tx.walkVerb(key)
	}
}

// storeVerbDispatchMemo publishes a walk's result for other transactions.
// Shared paths contain only verb scans. A walk that skipped an absent object
// stays transaction-local because replay also needs its absence dependency.
// Anonymous receivers and transactions that mutated the live store are excluded.
func (tx *StoreTxn) storeVerbDispatchMemo(key verbResolveKey, verb *Verb, definer types.ObjID, steps []verbWalkStep, err error) {
	s := tx.store
	if s == nil || tx.liveMutated || tx.verbMemoDisabled {
		return
	}
	if len(steps) == 0 || !steps[0].scanned || steps[0].obj.anonymous {
		return
	}
	for _, step := range steps {
		if !step.scanned || tx.createdObject(step.id) != nil || tx.isRecycledStaged(step.id) {
			return
		}
	}
	entry := &verbDispatchMemoEntry{
		memoProof: memoProof{producedAt: tx.readTS},
		found:     verb != nil, definer: definer, err: err,
		path: make([]types.ObjID, len(steps)),
	}
	entry.checkedThrough.Store(tx.readTS)
	for i, step := range steps {
		entry.path[i] = step.id
	}
	if verb != nil {
		entry.index = -1
		for i, candidate := range tx.object(definer).verbList {
			if candidate == verb {
				entry.index = i
				break
			}
		}
		if entry.index < 0 {
			return
		}
	}
	s.dispatch.put(key, entry)
}

func (tx *StoreTxn) storeVerbResolve(key verbResolveKey, steps []verbWalkStep, verb *Verb, definer types.ObjID, err error) {
	if tx.live() {
		return
	}
	for _, step := range steps {
		if tx.owned[step.id] != 0 {
			return
		}
	}
	tx.storeVerbResolveEntry(key, verbResolveEntry{
		walk:    &verbWalkRecord{steps: append([]verbWalkStep(nil), steps...), err: err},
		verb:    verb,
		definer: definer,
	})
}

// storePropResolve files a resolution in the per-transaction property memo.
// A successful owned path is valid until the next private mutation.
func (tx *StoreTxn) storePropResolve(key propResolveKey, nameKey string, steps []propWalkStep, memo *propMemoEntry, prop Property, ec types.ErrorCode) {
	var owned bool
	if len(tx.owned) > 0 {
		owned = tx.anyPropStepOwned(steps)
		if owned && ec != types.E_NONE {
			return
		}
	}
	cache := tx.propResolve
	if cache == nil {
		cache = propResolveCachePool.Get().(*propResolveCache)
		tx.propResolve = cache
	} else if len(cache.entries) >= propResolveCap {
		cache.clear()
	}
	var generation uint64
	if owned {
		// In a write/read loop the first read following invalidation may be
		// the only read of this generation. Avoid immediately re-filing it.
		if cache.ownedGeneration != 0 && cache.ownedNames == 0 && !cache.hasOwnedRead {
			cache.hasOwnedRead = true
			return
		}
		if cache.ownedGeneration == 0 {
			cache.ownedGeneration = 1
		}
		if cache.ownedNames == 0 {
			cache.ownedName = nameKey
			cache.ownedNames = 1
		} else if cache.ownedName != nameKey {
			cache.ownedNames = 2
		}
		generation = cache.ownedGeneration
		// The first resolution already recorded the walk's reads. Binding
		// changes clear the memo, and mutations change the generation, so
		// an owned entry has no path to retain or replay.
		steps = nil
	}
	start := len(cache.steps)
	cache.steps = append(cache.steps, steps...)
	end := len(cache.steps)
	cache.put(propResolveEntry{
		query:           key,
		ownedAt:         len(tx.owned),
		steps:           cache.steps[start:end:end],
		memo:            memo,
		key:             nameKey,
		prop:            prop,
		ec:              ec,
		ownedGeneration: generation,
	})
}

// propMemoStep is one object a memoized property walk visited: whether it was
// a valid object, and whether it had a slot for the name.
type propMemoStep struct {
	id    types.ObjID
	slot  slotHint
	valid bool
	found bool
}

// propMemoEntry is one store-level memoized property resolution, the property
// twin of verbDispatchMemoEntry, keyed by (start object, canonical name).
// path records the walk in order. target is the index of the first slot found, whose owner,
// perms and version the result carries (walkProperty), and holder the index of
// the slot that supplied the value; holder < 0 records E_PROPNF.
//
// While props.shapeChangeTS holds, a walk on any later snapshot visits the
// same objects, finds slots on the same ones, and stops at the same holder:
// every event that could change one of those moves the clock (property
// define/delete/rename, a slot added or its clear flag flipped, parents,
// create, recycle, renumber). Only the two slots' contents can differ between
// snapshots, and a hit reads those from its own snapshot.
type propMemoEntry struct {
	memoProof
	path   []propMemoStep
	target int
	holder int
}

// Changes to parents, definitions and slot membership advance the object's
// shape version. A clear flip on an existing slot changes only its own
// version. Check that slot where the walk passed through a clear override.
func (entry *propMemoEntry) changedAncestor(name string, since uint64, object func(types.ObjID) *Object) (types.ObjID, bool) {
	for i, step := range entry.path {
		obj := object(step.id)
		if validLiveObject(obj) != step.valid {
			return step.id, true
		}
		if !step.valid {
			continue
		}
		if obj.propertyShapeVersion > since {
			return step.id, true
		}
		if step.found && obj.propertyVersion > since {
			if slot, ok := obj.properties.lookupHinted(name, step.slot); !ok || slot.clear != (i != entry.holder) {
				return step.id, true
			}
		}
	}
	return types.ObjNothing, false
}

// propMemoActive gates the store-level property memo. A live transaction reads
// the store as it is now, and a live-mutated one commits through the coarse
// path, which validates marks, not the clock; neither may hold a mark-less
// resolution. propMemoDisabled is set before a task's first live mutation
// (materializePropMemoMarks).
func (tx *StoreTxn) propMemoActive() bool {
	return tx.store != nil && !tx.live() && !tx.liveMutated && !tx.propMemoDisabled
}

// lookupPropMemo returns the store-level path for the transaction's snapshot.
//
// A transaction with no staged writes gets read marks on the slot that
// supplied the metadata and the slot that supplied the value, fetched from its
// own view, and in place of marks on the rest of the walk path a txn-level
// dependency on this path, validated at commit (readPropMemo).
//
// A transaction with staged writes gets exactly the marks the walk would have
// made instead, since it is validated at commit and every coarse commit moves
// the clock (replayPropMemo).
func (tx *StoreTxn) lookupPropMemo(key propResolveKey) *propMemoEntry {
	s := tx.store
	entry, ok := s.props.load(key)
	if !ok {
		return nil
	}
	if !entry.validateAt(tx, s.props.shapeChangeTS.Load(), func(through uint64) bool {
		_, changed := entry.changedAncestor(key.name, through, tx.object)
		return changed
	}) {
		return nil
	}
	return entry
}

// propMemoSlot returns obj's slot for name, if obj is valid and has one.
func propMemoSlot(obj *Object, name string, hint slotHint) (Property, bool) {
	if !validLiveObject(obj) {
		return Property{}, false
	}
	return obj.properties.lookupHinted(name, hint)
}

// readPropMemo answers a memo hit for a transaction with no staged writes
// (lookupPropMemo). It reports false, having marked nothing, if this txn's
// view does not hold the slots the entry names as the walk found them, which
// the clock rules out.
func (tx *StoreTxn) readPropMemo(key propResolveKey, root *Object, entry *propMemoEntry, record *[3]propWalkStep) (Property, types.ErrorCode, []propWalkStep, bool) {
	if root == nil {
		root = tx.object(key.objID)
	}
	start := propWalkStep{id: key.objID, obj: root} // checked, never marked
	if entry.holder < 0 {
		record[0] = start
		tx.notePropMemoHit(key, entry)
		return Property{}, types.E_PROPNF, record[:1], true
	}
	targetID, holderID := entry.path[entry.target].id, entry.path[entry.holder].id
	targetObj := root
	if entry.target != 0 {
		targetObj = tx.object(targetID)
	}
	holderObj := targetObj
	if entry.holder != entry.target {
		holderObj = tx.object(holderID)
	}
	target, ok := propMemoSlot(targetObj, key.name, entry.path[entry.target].slot)
	if !ok {
		return Property{}, types.E_NONE, nil, false
	}
	holder, ok := propMemoSlot(holderObj, key.name, entry.path[entry.holder].slot)
	if !ok || holder.clear {
		return Property{}, types.E_NONE, nil, false
	}
	n := 0
	if entry.target != 0 {
		record[n] = start
		n++
	}
	record[n] = propWalkStep{id: targetID, obj: targetObj, valid: true, found: true, version: target.version}
	n++
	tx.markPropertyReadKey(targetID, key.name, target)
	prop := target
	if entry.holder != entry.target {
		record[n] = propWalkStep{id: holderID, obj: holderObj, valid: true, found: true, version: holder.version}
		n++
		tx.markPropertyReadKey(holderID, key.name, holder)
		prop.value = holder.value
		prop.clear = false
	}
	tx.notePropMemoHit(key, entry)
	return prop, types.E_NONE, record[:n], true
}

// replayPropMemo answers a memo hit for a transaction with staged writes: it
// records the marks the producing walk made, on this txn's view of each object,
// and builds the result from the slots that view holds. An object the txn has
// not privatized is its snapshot's image, which the clock vouches for. A
// private copy can differ from it by the txn's own writes, but never in its
// parents (a path through an object whose parents it changed is not replayed),
// so the walk would visit it in the same place and act on it the same way exactly
// when it is valid alike, has a slot for the name alike, and that slot is
// clear except at the holder. It reports false, having marked nothing, when
// that does not hold.
//
// One pass over the path fetches each object and looks up each slot it needs
// once. After validating the path, replayPropSteps records the marks.
// File unowned paths by reference, and copy successful owned paths into the
// transaction memo with the private-mutation generation.
func (tx *StoreTxn) replayPropMemo(key propResolveKey, name string, entry *propMemoEntry, file bool) (prop Property, ec types.ErrorCode, hit bool) {
	sc := &tx.walkScratch().prop
	if sc.inUse {
		sc = &propScratch{}
	}
	steps := sc.steps[:0]
	unowned := true
	for i, st := range entry.path {
		obj := tx.object(st.id)
		owned := tx.owned[st.id] != 0
		unowned = unowned && !owned
		if validLiveObject(obj) != st.valid || owned && tx.parentsStaged(st.id) {
			sc.steps = steps[:0]
			return Property{}, types.E_NONE, false
		}
		if !st.valid {
			steps = append(steps, propWalkStep{id: st.id, obj: obj})
			continue
		}
		if !st.found && !owned {
			steps = append(steps, propWalkStep{id: st.id, obj: obj, valid: true})
			continue
		}
		slot, found := obj.properties.lookupHinted(name, st.slot)
		if found != st.found {
			// Unreachable for an unowned object while the clock holds.
			sc.steps = steps[:0]
			return Property{}, types.E_NONE, false
		}
		if !found {
			steps = append(steps, propWalkStep{id: st.id, obj: obj, valid: true})
			continue
		}
		if owned {
			if slot.clear != (i != entry.holder) {
				sc.steps = steps[:0]
				return Property{}, types.E_NONE, false
			}
		} else if i == entry.holder && slot.clear {
			sc.steps = steps[:0]
			return Property{}, types.E_NONE, false
		}
		steps = append(steps, propWalkStep{id: st.id, obj: obj, valid: true, found: true, owned: owned, version: slot.version})
		if i == entry.target {
			prop = slot
		}
		if i == entry.holder {
			prop.value = slot.value
			prop.clear = false
		}
	}
	tx.replayPropSteps(name, steps)
	sc.steps = steps[:0]
	if entry.holder < 0 {
		prop = Property{}
		ec = types.E_PROPNF
	}
	if file {
		if unowned {
			tx.storePropResolve(key, name, nil, entry, prop, ec)
		} else {
			tx.storePropResolve(key, name, steps, nil, prop, ec)
		}
	}
	return prop, ec, true
}

type propMemoHit struct {
	key   propResolveKey
	entry *propMemoEntry
}

func (tx *StoreTxn) notePropMemoHit(key propResolveKey, entry *propMemoEntry) {
	if tx.readOnlyMode {
		return
	}
	tx.usedPropMemo = true
	m := tx.ensureMeta()
	if m.propMemoHits == nil {
		m.propMemoHits = m.firstPropMemoHit[:0]
	}
	m.propMemoHits = append(m.propMemoHits, propMemoHit{key, entry})
}

// materializePropMemoMarks is materializeVerbMemoMarks for the property memo:
// the clock-validated resolutions are walked into the walk's own marks
// (rewalkPropMemoHits), and the memo is off for the rest of the transaction.
func (tx *StoreTxn) materializePropMemoMarks() {
	tx.propMemoDisabled = true
	tx.rewalkPropMemoHits()
}

// beforeFirstOwn runs as a transaction is about to privatize or create its
// first object: from here on it stages writes and is validated at commit, so
// the clock-validated resolutions it took while reading become the walk's own
// marks. A writer is then validated on per-object marks only, and an
// unrelated property-shape change anywhere in the store no longer fails it.
// Its later memo hits replay exact marks (replayPropMemo).
func (tx *StoreTxn) beforeFirstOwn() {
	if len(tx.owned) == 0 {
		tx.rewalkPropMemoHits()
		if tx.usedVerbMemo && tx.meta != nil && !isolationprobe.Fault("verb-memo") {
			// Eviction and renewal can drop the local entry. In that case
			// reconstruct the path against this snapshot, never the live one.
			for _, key := range tx.meta.verbMemoHits {
				entry := tx.verbResolve[key].memo
				if entry == nil || !tx.recordVerbMemoHit(key, entry, true) {
					tx.walkVerb(key)
				}
			}
			tx.usedVerbMemo = false
		}
	}
}

// Replace partial reader records with fully marked paths. Retain the original
// immutable entry even if a concurrent publication cleared the shared memo.
func (tx *StoreTxn) rewalkPropMemoHits() {
	if !tx.usedPropMemo {
		return
	}
	var hits []propMemoHit
	if tx.meta != nil {
		hits = tx.meta.propMemoHits
		tx.meta.propMemoHits = nil
	}
	tx.usedPropMemo = false
	tx.clearPropResolve()
	for _, hit := range hits {
		key := hit.key
		if _, _, ok := tx.replayPropMemo(key, key.name, hit.entry, !tx.propMemoDisabled); !ok {
			tx.walkProperty(key.objID, nil, key.name)
		}
	}
	if tx.meta != nil {
		clear(tx.meta.firstPropMemoHit[:])
	}
}

// storePropMemo publishes a walk's result for other transactions. Anonymous
// objects are never memoized, nor a walk from an invalid object or through an
// object this txn has privatized.
func (tx *StoreTxn) storePropMemo(key propResolveKey, steps []propWalkStep, ec types.ErrorCode) {
	s := tx.store
	if len(steps) == 0 || !steps[0].valid || steps[0].obj.anonymous {
		return
	}
	if len(tx.owned) > 0 {
		for i := range steps {
			if tx.owned[steps[i].id] != 0 {
				return
			}
		}
	}
	entry := &propMemoEntry{path: make([]propMemoStep, len(steps)), target: -1, holder: -1}
	entry.producedAt = tx.readTS
	entry.checkedThrough.Store(tx.readTS)
	for i := range steps {
		st := &steps[i]
		entry.path[i] = propMemoStep{id: st.id, valid: st.valid, found: st.found}
		if st.found {
			entry.path[i].slot = st.obj.properties.hint(key.name)
			if entry.target < 0 {
				entry.target = i
			}
		}
	}
	if ec == types.E_NONE {
		// The walk stops at the slot that supplied the value.
		entry.holder = len(steps) - 1
	}
	s.props.put(key, entry)
}

// resolveCacheLenForTest exposes the memo sizes to in-package tests. Verbs
// counts recorded walks; a record of a dispatch memo hit holds no walk. Props
// counts the records that can still answer.
func (tx *StoreTxn) resolveCacheLenForTest() (verbs, props int) {
	for _, entry := range tx.verbResolve {
		if entry.memo == nil {
			verbs++
		}
	}
	if tx.propResolve != nil {
		for i := range tx.propResolve.entries {
			if tx.propResolve.entries[i].current(tx, nil) {
				props++
			}
		}
	}
	return verbs, props
}
