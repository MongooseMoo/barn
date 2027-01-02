package store

import (
	"context"
	"errors"
	"fmt"
	"github.com/MongooseMoo/barn/internal/changecheck"
	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/internal/parallel"
	"github.com/MongooseMoo/barn/internal/publication"
	"github.com/MongooseMoo/barn/types"
	"hash/maphash"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"unsafe"
	"weak"
)

// objectSlot is the per-id storage cell in Store.dir. The published image
// (slot.ptr) is an IMMUTABLE *Object once readers can reach it: its fields and
// the *Property/*Verb nodes it owns are never written again. Readers Load() the
// pointer once and use that frozen snapshot — no lock, no torn read. The
// decentralized committer builds a NEW *Object and publishes it via
// slot.ptr.Store with the slot or structural barrier held exclusively.
// A coarse writer publishes a fresh clone and mutates it while still
// holding store.mu.Lock, before any reader can load it (republishForMutation).
//
// A slot has stable identity for its lifetime in the directory.
type objectSlot struct {
	ptr         atomic.Pointer[Object]
	pending     atomic.Pointer[objectWrites] // presented until the committed image is in ptr
	older       atomic.Pointer[objectRevision]
	retirement  *numberedRetirement // protected by the ID's retirement queue
	values      sync.RWMutex        // shared for property dependencies, exclusive for writers
	readThrough atomic.Uint64       // latest property reader or writer among parallel commits
}

// rwLockShardCount shards reader-heavy store RWMutexes so concurrent shared
// acquisitions (BeginSnapshot, snapshot object misses, commits) do not bounce
// one shared reader-count cache line across every core.
const rwLockShardCount = 32

type paddedRWMutex struct {
	mu sync.RWMutex
	_  [64 - unsafe.Sizeof(sync.RWMutex{})]byte
}

// shardedRWMutex is a distributed reader-writer lock: shared callers lock one
// cache-line-padded shard; exclusive callers acquire every shard in ascending
// order and release in reverse order, preserving exact mutual exclusion without
// shared-cache-line contention across parallel readers.
type shardedRWMutex struct {
	shards [rwLockShardCount]paddedRWMutex
	// beforeUnlock, when set, ends every exclusive hold. The lock guards it.
	beforeUnlock func()
}

func (m *shardedRWMutex) RLock()                 { m.shards[0].mu.RLock() }
func (m *shardedRWMutex) RUnlock()               { m.shards[0].mu.RUnlock() }
func (m *shardedRWMutex) RLockShard(s uintptr)   { m.readShard(s).RLock() }
func (m *shardedRWMutex) RUnlockShard(s uintptr) { m.readShard(s).RUnlock() }

// lockReader returns the actual shard acquired. A growing goroutine stack
// may move between acquisition and release, so never recompute it at unlock.
func (m *shardedRWMutex) lockReader() *sync.RWMutex {
	var local byte
	p := uintptr(unsafe.Pointer(&local))
	shard := m.readShard((p >> 12) ^ (p >> 18))
	shard.RLock()
	return shard
}

func (m *shardedRWMutex) readShard(s uintptr) *sync.RWMutex {
	return &m.shards[s&(rwLockShardCount-1)].mu
}

func (m *shardedRWMutex) Lock() {
	for i := range m.shards {
		m.shards[i].mu.Lock()
	}
}

func (m *shardedRWMutex) TryLock() bool {
	for i := range m.shards {
		if !m.shards[i].mu.TryLock() {
			for j := i - 1; j >= 0; j-- {
				m.shards[j].mu.Unlock()
			}
			return false
		}
	}
	return true
}

func (m *shardedRWMutex) Unlock() {
	if m.beforeUnlock != nil {
		m.beforeUnlock()
	}
	for i := len(m.shards) - 1; i >= 0; i-- {
		m.shards[i].mu.Unlock()
	}
}

// ptrShard maps a StoreTxn pointer to a lock shard using its 8KB-span address,
// which Go's per-P mcache naturally separates across cores without a shared
// atomic counter.
func ptrShard(tx *StoreTxn) uintptr {
	p := uintptr(unsafe.Pointer(tx))
	return (p >> 13) ^ (p >> 18)
}

// AnonymousIdentityBase is the first identity id an anonymous object can
// have. Anonymous identities count up from it, apart from numbered ids, which
// count up from 0 and only ever move by one past the highest live numbered
// object (create(), recreate(), renumber(), reset_max_object()), so the two
// never meet. A Toast anonymous object has no number at all (its id is NOTHING
// and its identity is its pointer; objects.cc bf_create, db_make_anonymous),
// so creating one takes no number from create(). An anonymous object loaded
// from a database file under serialization id n gets identity
// AnonymousIdentityBase + n (LoadedAnonymousIdentity).
const AnonymousIdentityBase types.ObjID = 1 << 62

// LoadedAnonymousIdentity returns the identity of the anonymous object a
// database file names by serialization id serial. NOTHING and other negative
// ids, which name no object, are kept.
func LoadedAnonymousIdentity(serial types.ObjID) types.ObjID {
	if serial < 0 {
		return serial
	}
	return AnonymousIdentityBase + serial
}

// idAllocator is the store's object id allocator.
type idAllocator struct {
	// max (highest non-anon id, for max_object()) and highWater (highest
	// allocated numbered id, for NextID()) are atomic so a decentralized
	// committer (holding only store.mu.RLock) can allocate an id and CAS-max them
	// without the exclusive lock. After NewStore, allocateID(), casMaxID(),
	// ReturnCreatedIDs() and ResetMaxObject() are the only mutators
	// (AddRecycledSlot uses casMaxID).
	// anonHighWater is the highest anonymous identity handed out, at or above
	// AnonymousIdentityBase-1; allocateAnonymousID and AddAnonymous move it.
	max           atomic.Int64
	highWater     atomic.Int64
	anonHighWater atomic.Int64
	// returned holds numbers that abandoned creates gave back while a later
	// number was still allocated, guarded by store.mu.Lock (ReturnCreatedIDs).
	returned map[types.ObjID]struct{}
	// Sorted, disjoint ranges of issued anonymous IDs, guarded by issuedMu.
	// A retired identity stays reserved without retaining an object image.
	issuedMu        sync.RWMutex
	issuedAnonymous []anonymousIDRange
}

type anonymousIDRange struct {
	first, last types.ObjID
}

// issueAnonymous records id and returns false if it was already issued.
// Consecutive allocations extend one range, even if their objects are recycled.
func (a *idAllocator) issueAnonymous(id types.ObjID) bool {
	a.issuedMu.Lock()
	defer a.issuedMu.Unlock()
	ranges := a.issuedAnonymous
	i := a.anonymousRange(id)
	if i < len(ranges) && ranges[i].first <= id {
		return false
	}
	joinsLeft := i > 0 && ranges[i-1].last == id-1
	joinsRight := i < len(ranges) && ranges[i].first-1 == id
	switch {
	case joinsLeft && joinsRight:
		ranges[i-1].last = ranges[i].last
		a.issuedAnonymous = slices.Delete(ranges, i, i+1)
	case joinsLeft:
		ranges[i-1].last = id
	case joinsRight:
		ranges[i].first = id
	default:
		a.issuedAnonymous = slices.Insert(ranges, i, anonymousIDRange{first: id, last: id})
	}
	return true
}

func (a *idAllocator) anonymousRange(id types.ObjID) int {
	n := len(a.issuedAnonymous)
	if n == 0 || a.issuedAnonymous[n-1].last < id {
		return n
	}
	return sort.Search(n, func(i int) bool {
		return a.issuedAnonymous[i].last >= id
	})
}

func (a *idAllocator) anonymousIssued(id types.ObjID) bool {
	if id < AnonymousIdentityBase {
		return false
	}
	a.issuedMu.RLock()
	defer a.issuedMu.RUnlock()
	i := a.anonymousRange(id)
	return i < len(a.issuedAnonymous) && a.issuedAnonymous[i].first <= id
}

// waifVersions holds the domain WAIF images are published in, and the
// histories of superseded WAIF images kept for older readers. See
// store_txn_waif.go.
type waifVersions struct {
	// Protect validation through visibility by identity, separately from
	// the queue of superseded WAIF images.
	values [64]sync.RWMutex

	// Direct WAIF lookups hold the live store lock exclusively. The winning
	// property shape clock covers changes to definitions and ancestry.
	directClasses      map[types.ObjID]*types.WaifLayout
	directClassVersion uint64

	// mu guards history, queue and pruneVisits. A publisher takes the store
	// publication lock first. A pruner acquires mu without the store lock.
	mu      sync.Mutex
	domain  *types.WaifDomain
	history map[types.WaifIdentity]*waifHistoryEntry
	queue   waifHistoryQueue // the same entries, ordered by due
	pending atomic.Bool
	// due is the smallest due timestamp in queue, or zero when it is empty. A
	// reader floor below it can prune nothing; every publication lowers it to
	// cover new history before sampling that floor.
	due atomic.Uint64
	// pruneVisits counts the entries pruneWaifHistoryLocked has examined.
	pruneVisits uint64
}

// historyIndex holds each object's superseded images, for readers whose
// snapshot predates the live image. See store_history_gc.go.
type historyIndex struct {
	queues      [16]retirementQueue
	anonymousMu sync.Mutex
	// An old snapshot must distinguish an identity that was recycled after
	// it began from one that was already retired. Keep timestamps only while
	// a registered reader can see that distinction.
	anonymousRetiredAt map[types.ObjID]uint64
	anonymousRetired   []anonymousRetirement // ascending timestamp
	anonymousDue       atomic.Uint64
}

type retirementQueue struct {
	mu                          sync.Mutex
	numberedFirst, numberedLast *numberedRetirement
	numberedDue                 atomic.Uint64
	_                           [32]byte
}

func (h *historyIndex) queue(id types.ObjID) *retirementQueue {
	return &h.queues[uintptr(id)&(uintptr(len(h.queues))-1)]
}

type anonymousRetirement struct {
	id types.ObjID
	ts uint64
}

// waifRootsMemo memoizes the PersistentWaifRoots top-level scan. epoch
// advances whenever the set of WAIFs held directly by live objects' property
// values may have changed; cache is valid for one epoch. See
// noteWaifRootsChanged.
type waifRootsMemo struct {
	epoch atomic.Uint64
	cache atomic.Pointer[persistentWaifRootsEntry]
}

// sharedResolveMemo is a store-level memo of ancestry resolutions, shared by
// every transaction. Each shard bounds its own entries. shapeChangeTS is the
// timestamp of the most recent change that can alter any memoized resolution:
// a newer stamp requires checking the scanned path at the requested cut.
//
// The store keeps two: dispatch, for verb resolution (the clock moves on verb
// add/delete/rename/code image, parents, recycle, renumber; see
// StoreTxn.lookupVerbDispatchMemo), and props, for property resolution (the
// clock moves on property define/delete/rename, a slot added or its clear flag
// flipped, parents, create, recycle, renumber; see StoreTxn.lookupPropMemo).
type sharedResolveMemo[K comparable, V any] struct {
	shards        [rwLockShardCount]resolveShard[K, V]
	shapeChangeTS atomic.Uint64
}

type resolveShard[K comparable, V any] struct {
	mu      sync.RWMutex
	entries map[K]*V
}

const sharedResolveMemoCap = 1 << 17

var resolveSeed = maphash.MakeSeed()

func (m *sharedResolveMemo[K, V]) shard(key K) *resolveShard[K, V] {
	return &m.shards[maphash.Comparable(resolveSeed, key)%uint64(len(m.shards))]
}

func (m *sharedResolveMemo[K, V]) load(key K) (*V, bool) {
	sh := m.shard(key)
	sh.mu.RLock()
	entry, ok := sh.entries[key]
	sh.mu.RUnlock()
	return entry, ok
}

func (m *sharedResolveMemo[K, V]) put(key K, entry *V) {
	sh := m.shard(key)
	sh.mu.Lock()
	if len(sh.entries) >= sharedResolveMemoCap/len(m.shards) {
		if _, present := sh.entries[key]; !present {
			sh.entries = nil
		}
	}
	lazySet(&sh.entries, key, entry)
	sh.mu.Unlock()
}

// lockedPropPool interns the shared property bases of every object, loaded or
// created, for the life of the store. mu guards pool: transactional creates
// share their tables without holding the store's mu.
type lockedPropPool struct {
	mu   sync.Mutex
	pool *propSharePool
}

type Store struct {
	sliceSnapshots sync.Pool // *sliceStorage exclusively owned by a runtime attempt
	mu             shardedRWMutex
	retryKeys      retryKeyTable
	// Structural barrier inside store.mu. Value updates share it and
	// protect their dependencies in objectSlot.values and waifs.values.
	commitMu   sync.RWMutex
	lastGap    atomic.Uint64 // latest clock advance outside the slot protocol
	directRead atomic.Uint64 // latest property version returned outside a snapshot
	playersMu  sync.Mutex
	dir        objectDir // segmented lock-free directory: id -> *objectSlot
	// directTxn is the shared transaction used when code executes outside an
	// optimistic task snapshot. It runs the same method bodies as a snapshot
	// transaction, but it reads what is published now and records nothing, and
	// each write is staged on a private transaction and published at once
	// (writeNow). It never accumulates transaction state.
	directTxn       StoreTxn
	directAncestors atomic.Pointer[ancestorListMemo]
	taskOptions     [7]atomic.Pointer[directOption]
	// writer is that private transaction: writeNow resets and uses it under
	// mu.Lock, so one writer serves every direct write (lockedWriter).
	writer StoreTxn
	// ids allocates object ids and keeps recycled ones (idAllocator).
	ids   idAllocator
	clock publication.Clock
	// playersChangeTS is the most recent numbered player membership change.
	playersChangeTS atomic.Uint64
	// players stays in membership order under the same locks as publishLocked.
	// The immutable cached list owns its own copy for lock-free readers.
	players      []playerEntry
	playerSeq    atomic.Uint64 // last playerSince handed out
	playerList   atomic.Pointer[playerListSnapshot]
	childList    atomic.Pointer[enumerationList]
	propertyList atomic.Pointer[enumerationList]
	// history holds superseded object images (historyIndex).
	history historyIndex
	// waifs versions WAIF images (waifVersions).
	waifs waifVersions
	// tasks holds the task rows (store_task_rows.go).
	tasks taskRowTable

	// readers registers live transactions' read timestamps (readerRegistry).
	readers readerRegistry

	// anonCreations is a monotonic counter bumped every time an anonymous object
	// is created via CreateObject(..., anonymous=true). It lets the orphan-anon GC
	// fast-path detect, without taking s.mu, whether any anonymous object could
	// have been created since a task's GC floor; if not, the orphan recycle
	// candidate set (anon with id >= floor) is provably empty and the O(N)
	// reachability sweep can be skipped. Read/written atomically.
	anonCreations atomic.Uint64

	// anonObjects holds anonymous objects out-of-band, keyed by the identity id
	// they were loaded/created with. Anonymous objects NEVER live in the regular
	// numbered object space (dir) and never occupy a regular numeric id:
	// in ToastStunt they exist only as _TYPE_ANON values at runtime and are
	// assigned above-max serialization ids at dump time. Keeping them here (not in
	// dir) preserves that invariant and avoids the id collisions that crash
	// Toast's loader.
	anonObjects anonymousDirectory
	// dirAnonymous counts directory slots whose current image has the anonymous
	// flag. Only Add of an anonymous object (test fixtures) puts one there, so it
	// is zero in production and the anonymous scans skip the directory walk.
	// publishLocked maintains it.
	dirAnonymous atomic.Int64
	// directoryAnonymous contains only the ids tracked by dirAnonymous.
	// Writers update it while holding the same store locks as slot publication.
	directoryAnonymous sync.Map

	// MVCC commit observability counters. Bumped lock-free, mirroring the
	// anonCreations pattern. commitAttempts/Successes/Conflicts are bumped inside
	// StoreTxn.Commit; commitRetries is bumped by the execution runtime each time
	// it loops back after a retryable conflict. These are observation-only and
	// never affect control flow.
	commitAttempts  atomic.Uint64
	commitSuccesses atomic.Uint64
	commitConflicts atomic.Uint64
	commitRetries   atomic.Uint64
	// sharedGateWaits/sharedGateWaitNS count the ordinary commits that took the
	// shared commit gate and their total wait for it. Unobserved acquisitions
	// contribute only when they queue. Escalated commits skip the shared gate.
	sharedGateWaits  atomic.Uint64
	sharedGateWaitNS atomic.Int64
	// sharedGateBlocked/sharedGateBlockedNS are the subset of those made by
	// tracking transactions (conflict census tracking) that had to queue
	// behind an exclusive holder or request, and their wait.
	sharedGateBlocked   atomic.Uint64
	sharedGateBlockedNS atomic.Int64
	// propertyWriteElisions counts SetPropertyValue calls dropped because the
	// slot already held an Identical value (see SetPropertyValue).
	propertyWriteElisions atomic.Uint64
	// waifRoots memoizes the PersistentWaifRoots scan (waifRootsMemo).
	waifRoots waifRootsMemo
	// directRefs indexes the anonymous and WAIF references each object's
	// property values hold directly (directRefIndex).
	directRefs directRefIndex
	// dispatch is the verb dispatch memo and props the property resolution
	// memo, each with its invalidation stamp (sharedResolveMemo).
	dispatch       sharedResolveMemo[verbResolveKey, verbDispatchMemoEntry]
	dispatchDomain *byte // shared call sites must not retain an entire Store
	props          sharedResolveMemo[propResolveKey, propMemoEntry]
	// hotProps tracks the properties whose reads keep losing validation, and
	// counts what renewing a transaction at such a read did. See
	// store_hot_read.go.
	hotProps hotProperties
	// conflicts counts, per key, what commits lost validation on. See
	// store_conflict_census.go.
	conflicts conflictCensus

	// commitGate serializes an escalated commit attempt against all ordinary
	// commits. Ordinary StoreTxn.Commit holds it shared (outermost, before any
	// store lock — lock order is commitGate, then s.mu). A task that keeps
	// losing validation acquires an exclusive grant, re-executes,
	// and commits a txn marked gateExempt: with no ordinary commit able to
	// interleave between its snapshot and its validation, it cannot lose again.
	commitGate        commitgate.Gate
	commitEscalations atomic.Uint64
	// exclusiveGrantClock is the clock when the latest exclusive grant of
	// commitGate was taken, recorded before its holder can publish anything
	// (noteExclusiveGrant). BeginSnapshot uses it to tell whether a snapshot
	// includes part of a holder's attempt.
	exclusiveGrantClock atomic.Uint64
	// exclusiveGrantSeq numbers the exclusive grants of commitGate. A
	// transaction bound to a grant publishes under that number, which tells a
	// finalizer tag the publication was tentative (types.FinalizerTag).
	exclusiveGrantSeq atomic.Uint64
	// anonTags holds the finalizer tag of each task-created anonymous object
	// (types.ObjID -> *types.FinalizerTag); a WAIF carries its own.
	anonTags sync.Map
	// externalWrites counts writes to state outside the store that tasks read
	// optimistically (store_external_reads.go).
	externalWrites atomic.Uint64
	sqlite         sqliteRegistry

	// Live waifs by class. Weak, so the registry roots nothing; a class
	// property rename or delete reaches every WAIF of the class through it.
	// Class migrations take the store lock first, then the registry read lock.
	waifRegistry [waifRegistryShardCount]waifRegistryShard
	// Ordinary appends beyond all WAIF references never need a registry walk.
	waifSlotMax atomic.Int64
	// verbCacheStats is verb_cache_stats()'s current interval: the
	// verbCacheCleared bit plus the miss count. One word, so a clear, a miss and
	// a consume each take effect whole.
	verbCacheStats atomic.Uint64

	pendingFinalizations []types.Value

	// propPool interns shared property bases (lockedPropPool).
	propPool lockedPropPool
	// owners holds every id an object, verb or property slot was ever given as
	// its owner (ownerIDs).
	owners ownerIDs
	// A loaded definition can itself be CLEAR. In that case even a named
	// inherited slot on a descendant need not have a value provider.
	verifyInheritedSlots atomic.Bool

	// recorder is told of every change to saved state (change_record.go). held
	// is what the holder of mu.Lock has changed so far, nil without a recorder.
	recorder atomic.Pointer[func(*Change)]
	held     *heldChange
	checker  *changeChecker // nil unless built with the changecheck tag
}

func NewStore() *Store {
	s := &Store{
		dispatchDomain: new(byte),
		waifs:          waifVersions{domain: new(types.WaifDomain)},
		propPool:       lockedPropPool{pool: newPropSharePool()},
	}
	s.directTxn.store = s
	s.directTxn.direct = true
	s.directTxn.readTS = math.MaxUint64
	s.ids.max.Store(-1)
	s.ids.highWater.Store(-1)
	s.ids.anonHighWater.Store(int64(AnonymousIdentityBase) - 1)
	if changecheck.Enabled {
		s.startChangeCheck()
	}
	return s
}

// DirectTxn returns the store-owned pass-through transaction. It is immutable,
// safe to share between goroutines, and performs every operation directly on
// live state without staging, validation, commit, or release bookkeeping.
func (s *Store) DirectTxn() *StoreTxn {
	if s == nil {
		return nil
	}
	return &s.directTxn
}

// maxObjectID returns the highest non-anonymous object id, or -1 if none. Lock-free.
func (s *Store) maxObjectID() types.ObjID { return types.ObjID(s.ids.max.Load()) }

// highWater returns the highest allocated numbered id, or -1. Lock-free.
func (s *Store) highWater() types.ObjID { return types.ObjID(s.ids.highWater.Load()) }

// allocateID atomically allocates the next numbered object id (bumping
// ids.highWater). It is the single allocator for numbered and decentralized
// creates, so no two allocations collide even without the store lock.
func (s *Store) allocateID() types.ObjID { return types.ObjID(s.ids.highWater.Add(1)) }

// allocateAnonymousID allocates the next identity under the publication locks.
func (s *Store) allocateAnonymousID() (types.ObjID, types.ErrorCode) {
	if s.ids.anonHighWater.Load() == math.MaxInt64 {
		return types.ObjNothing, types.E_QUOTA
	}
	id := types.ObjID(s.ids.anonHighWater.Add(1))
	s.ids.issueAnonymous(id)
	return id, types.E_NONE
}

// NextAnonymousID returns the identity the next anonymous object will get,
// or the last identity if the range is exhausted. It is a lower bound for
// identifying objects created during a task.
func (s *Store) NextAnonymousID() types.ObjID {
	return types.ObjID(min(s.ids.anonHighWater.Load(), math.MaxInt64-1) + 1)
}

// casMaxID raises *a to v when v is larger — a monotonic max safe under concurrent
// committers (two decentralized creates may publish out of id order; a plain Store
// would lose the larger value).
func casMaxID(a *atomic.Int64, v types.ObjID) {
	for {
		cur := a.Load()
		if int64(v) <= cur {
			return
		}
		if a.CompareAndSwap(cur, int64(v)) {
			return
		}
	}
}

// load returns the currently-published immutable *Object for id, or nil if the
// slot does not exist. The returned *Object is a frozen snapshot: read its fields
// freely; never mutate it (it may be shared with concurrent readers). The
// directory lookup is lock-free; the atomic Load is the acquire barrier that
// publishes the image.
func (s *Store) load(id types.ObjID) *Object {
	if slot := s.dir.slot(id); slot != nil {
		return slot.imageAt(^uint64(0))
	}
	return nil
}

// loadImage includes both the numbered directory (including tombstones)
// and live out-of-band anonymous identities.
func (s *Store) loadImage(id types.ObjID) *Object {
	if obj := s.load(id); obj != nil {
		return obj
	}
	return s.anonObjects.load(id)
}

// slotFor returns the slot for id, creating it if absent. The directory is a
// concurrent segmented array, so slot creation is a lock-free CAS and does NOT
// require store.mu exclusively — which is what lets a decentralized create() publish
// a new object without a stop-the-world lock.
func (s *Store) slotFor(id types.ObjID) *objectSlot {
	return s.dir.getOrCreate(id)
}

// publishLocked publishes obj into id's slot for a holder of store.mu.Lock,
// which may go on editing obj until it releases the lock.
func (s *Store) publishLocked(id types.ObjID, obj *Object) {
	s.noteObjectChanged(id)
	s.installImage(id, obj)
}

// installImage puts obj into id's slot, creating the slot if needed. Shared
// publishers hold playersMu for membership changes. The caller records the
// change.
func (s *Store) installImage(id types.ObjID, obj *Object) {
	if id >= AnonymousIdentityBase && obj != nil && obj.anonymous {
		if slot := s.anonObjects.slot(id); slot != nil {
			slot.ptr.Store(obj)
			return
		}
	}
	if isPlayerImage(obj) {
		if obj.playerSince == 0 {
			obj.playerSince = s.playerSeq.Add(1)
		} else if obj.playerSince > s.playerSeq.Load() {
			s.playerSeq.Store(obj.playerSince) // loading: nothing else counts yet
		}
	}
	prev := s.slotFor(id).ptr.Swap(obj)
	if live := validLiveObject(obj); live != validLiveObject(prev) {
		s.dir.setLive(id, live)
	}
	if since := playerSince(obj); playerSince(prev) != since {
		s.setPlayerMembershipLocked(id, since, objectVersion(obj))
	}
	wasAnonymous := prev != nil && prev.anonymous
	if isAnonymous := obj != nil && obj.anonymous; isAnonymous != wasAnonymous {
		if isAnonymous {
			s.dirAnonymous.Add(1)
			s.directoryAnonymous.Store(id, struct{}{})
		} else {
			s.dirAnonymous.Add(-1)
			s.directoryAnonymous.Delete(id)
		}
	}
}

func (s *Store) bumpClock() uint64 {
	ts := s.clock.Load() + 1
	if ts == 0 {
		ts++
	}
	s.lastGap.Store(ts)
	s.clock.Store(ts)
	if s.held != nil {
		s.held.steps++
	}
	return ts
}

// AnonCreationCount returns the number of anonymous objects created via
// CreateObject(..., anonymous=true) over the store's lifetime. It is read
// atomically without taking s.mu, so it can be sampled at task start (alongside
// the GC floor) and compared at task end to learn whether any anonymous object
// was created since the floor. When the count is unchanged, the orphan-anon
// recycle candidate set is provably empty and the O(N) reachability sweep can be
// skipped entirely.
func (s *Store) AnonCreationCount() uint64 {
	return s.anonCreations.Load()
}

// MVCC commit observability accessors. All lock-free.
func (s *Store) CommitAttempts() uint64  { return s.commitAttempts.Load() }
func (s *Store) CommitSuccesses() uint64 { return s.commitSuccesses.Load() }

// SharedGateWait reports how many commits took the shared commit gate and
// their cumulative wait. Acquisitions without an observer or diagnostics
// contribute time only when they queue.
func (s *Store) SharedGateWait() (uint64, time.Duration) {
	return s.sharedGateWaits.Load(), time.Duration(s.sharedGateWaitNS.Load())
}

// SharedGateBlocked reports how many of those shared acquisitions queued
// behind an exclusive holder or request, and their cumulative wait. Only
// transactions begun with conflict census tracking on are counted.
func (s *Store) SharedGateBlocked() (uint64, time.Duration) {
	return s.sharedGateBlocked.Load(), time.Duration(s.sharedGateBlockedNS.Load())
}

// PropertyWriteElisions is the number of property writes dropped as no-ops
// because the target slot already held an Identical value.
func (s *Store) PropertyWriteElisions() uint64 { return s.propertyWriteElisions.Load() }
func (s *Store) CommitConflicts() uint64       { return s.commitConflicts.Load() }
func (s *Store) CommitRetries() uint64         { return s.commitRetries.Load() }

// ActiveReadTransactions returns the number of StoreTxn read timestamps currently
// registered with history GC, including multiple transactions at the same timestamp.
func (s *Store) ActiveReadTransactions() int {
	total := 0
	s.readers.visit(func(uint64) { total++ })
	return total
}

// NoteCommitRetry records one engine-side conflict retry (loop-back). The
// engine, which does the retrying, lives in another package.
func (s *Store) NoteCommitRetry() { s.commitRetries.Add(1) }

func (s *Store) CommitEscalations() uint64 { return s.commitEscalations.Load() }

// AcquireExclusive returns owner-held FIFO admission. Cancellation only
// withdraws the wait; it never revokes a grant returned to executing code.
func (s *Store) AcquireExclusive(ctx context.Context) (*commitgate.Grant, error) {
	return s.countEscalation(s.commitGate.Acquire(ctx, commitgate.Exclusive))
}

// AcquireExclusiveTracked is AcquireExclusive for a requester named label, for
// diagnostics tracking; the grant reports what was ahead of it
// (commitgate.Gate.AcquireTracked).
func (s *Store) AcquireExclusiveTracked(ctx context.Context, label any) (*commitgate.Grant, error) {
	return s.countEscalation(s.commitGate.AcquireTracked(ctx, commitgate.Exclusive, label))
}

func (s *Store) countEscalation(g *commitgate.Grant, err error) (*commitgate.Grant, error) {
	if err == nil {
		s.noteExclusiveGrant()
		s.commitEscalations.Add(1)
	}
	return g, err
}

// noteExclusiveGrant records the clock at an exclusive grant of commitGate.
// The caller holds the grant and has published nothing under it yet. No
// ordinary commit can move the clock while the grant is held, so a snapshot
// taken during the hold at a later clock may include the holder's publications.
func (s *Store) noteExclusiveGrant() {
	s.exclusiveGrantClock.Store(s.clock.Load())
	s.exclusiveGrantSeq.Add(1)
}

// ExclusiveGrantSeq is the number of the latest exclusive grant of the commit
// gate. Read while holding that grant, it names the hold.
func (s *Store) ExclusiveGrantSeq() uint64 { return s.exclusiveGrantSeq.Load() }

func (s *Store) readTimestamp() uint64 {
	return s.clock.Load()
}

// bumpClockLocked advances the global commit clock and returns the new value.
// The caller holds store.mu.Lock, excluding concurrent publishers.
func (s *Store) bumpClockLocked() uint64 {
	return s.bumpClock()
}

// noteWaifRootsChanged invalidates the PersistentWaifRoots memo. Every path
// that can change which WAIFs or anonymous objects live directly in a
// persistent property value must call it, and refreshDirectRefs for each object
// it changed, AFTER the change is visible: the direct writers (under
// store.mu.Lock, where the scan cannot interleave) and a commit after its
// publishes. A value write whose old and
// new values cannot hold a finalizable (MayHoldFinalizable false) leaves the
// epoch alone, which is what keeps the memo hot on ordinary workloads.
func (s *Store) noteWaifRootsChanged() { s.waifRoots.epoch.Add(1) }

// Keep one result per enumeration without pinning an obsolete object image.
// Only published images are immutable. Callers check access and record reads
// before looking here, including when another transaction populated the entry.
type enumerationList struct {
	image weak.Pointer[Object]
	value types.Value
}

func (tx *StoreTxn) enumeration(obj *Object, last *atomic.Pointer[enumerationList], build func(*Object) types.Value) types.Value {
	if tx.owned[obj.id] != 0 {
		return build(obj)
	}
	if entry := last.Load(); entry != nil && entry.image.Value() == obj {
		return entry.value
	}
	value := build(obj)
	last.Store(&enumerationList{image: weak.Make(obj), value: value})
	return value
}

// noteVerbShapeChanged records that verb resolution may now differ from any
// memoized result. The caller holds store.mu.Lock, excluding snapshots until
// the clock and stamp have both moved. Transactions whose snapshots predate
// the stamp and transactions that already dispatched through the memo
// check the scanned path for changes.
func (s *Store) noteVerbShapeChanged() { s.dispatch.shapeChangeTS.Store(s.bumpClock()) }

// noteResolutionShapeChanged is noteVerbShapeChanged for a change that can also
// alter property resolution (parents, recycle, renumber, an object added). One
// clock value stamps both memos. The caller holds store.mu.Lock, so no snapshot
// can begin between the change and the stamp.
func (s *Store) noteResolutionShapeChanged() {
	ts := s.bumpClock()
	s.dispatch.shapeChangeTS.Store(ts)
	s.props.shapeChangeTS.Store(ts)
}

type objectHistory struct {
	ts  uint64
	obj *Object
}

func objectVersion(obj *Object) uint64 {
	if obj == nil {
		return 0
	}
	version := obj.scalarVersion
	if obj.relationshipVersion > version {
		version = obj.relationshipVersion
	}
	if obj.propertyVersion > version {
		version = obj.propertyVersion
	}
	if obj.verbVersion > version {
		version = obj.verbVersion
	}
	return version
}

func (s *Store) rememberObjectLocked(obj *Object, ts uint64) {
	if obj == nil {
		return
	}
	s.recordNumberedHistory(cloneObjectForReadTxn(obj), ts)

	// The coarse path holds store.mu.Lock until the replacement is visible, so a
	// new snapshot cannot register between advancing the clock and publication.
	s.pruneObjectHistory(obj.id, s.historyFloor())
}

// republishForMutation supersedes old's published image with a fresh, in-place-
// mutable CLONE and retains the OLD image immutably in history, returning the fresh
// clone for the caller to mutate. It replaces the rememberObjectLocked(obj) +
// mutate-obj-in-place pattern at every coarse (store.mu.Lock-held) mutation site.
//
// Callers hold s.mu.Lock EXCLUSIVE, so the freshly published image is not yet
// aliasable by any reader (readers take s.mu.RLock) and may be mutated in place
// race-free; the OLD image — which pre-existing lock-free read aliases may still
// hold — is never mutated. This makes published images truly immutable (the
// objectSlot contract above), which is what lets read transactions ALIAS the
// published image instead of deep-cloning it on every touch.
//
// Callers MUST mutate the RETURNED image, not the object they passed in.
func (s *Store) republishForMutation(old *Object, ts uint64) *Object {
	if old == nil {
		return nil
	}
	fresh := s.republishImageForMutation(old, cloneObjectForReadTxn(old), ts)
	s.pruneObjectHistory(old.id, s.historyFloor())
	return fresh
}

// republishImageForMutation republishes and records an image under
// s.mu.Lock. The caller prunes that history at a safe reader floor.
func (s *Store) republishImageForMutation(old, fresh *Object, ts uint64) *Object {
	s.publishLocked(old.id, fresh)
	s.recordNumberedHistory(old, ts)
	return fresh
}

func stampObjectScalar(obj *Object, ts uint64) {
	if obj != nil {
		obj.scalarVersion = ts
	}
}

func stampObjectRelationship(obj *Object, ts uint64) {
	if obj != nil {
		obj.relationshipVersion = ts
	}
}

func stampObjectParents(obj *Object, ts uint64) {
	if obj != nil {
		obj.parentsVersion = ts
	}
}

func stampObjectProperties(obj *Object, ts uint64) {
	if obj != nil {
		obj.propertyVersion = ts
		obj.propertyShapeVersion = ts
	}
}

func stampObjectVerbs(obj *Object, ts uint64) {
	if obj != nil {
		obj.verbVersion = ts
	}
}

func stampVerb(verb *Verb, ts uint64) {
	if verb != nil {
		verb.version = ts
	}
}

func stampObjectAll(obj *Object, ts uint64) {
	stampObjectScalar(obj, ts)
	stampObjectRelationship(obj, ts)
	stampObjectParents(obj, ts)
	if obj != nil {
		obj.childrenVersion = ts
	}
	stampObjectProperties(obj, ts)
	stampObjectVerbs(obj, ts)
}

// liveObjectLocked resolves the live object with identity id, whether it lives in
// the numbered directory (s.dir) or out-of-band in s.anonObjects. It is the single
// source of truth for "where does a live object with this id live", and every
// per-id resolver routes through it so that a valid object value resolves
// identically regardless of which map backs it — a numbered object, a
// database-loaded anonymous object, or a runtime-created anonymous object
// (create(...,1) routes to s.anonObjects; see CreateObject). Unlike
// lookupAnonymousLocked it does NOT require obj.anonymous: it resolves ANY live
// object. Recycled/invalid objects resolve to nil (validLiveObject filter).
// Caller holds s.mu.
//
// MVCC note: the numbered lookup goes through s.load (slot.imageAt) so the
// resolved image is the currently-published immutable snapshot, not a raw slot.
func (s *Store) liveObjectLocked(id types.ObjID) *Object {
	if obj := s.loadImage(id); validLiveObject(obj) {
		return obj
	}
	return nil
}

// parentObjectLocked returns the live object a parent id names. Parents are
// numbered objects only (Toast is_obj_or_list_of_objs, db_file.cc links an
// anonymous object only to valid numbered parents), so a parent id never
// resolves to an anonymous object that happens to share it.
func (s *Store) parentObjectLocked(id types.ObjID) *Object {
	if obj := s.load(id); validLiveObject(obj) {
		return obj
	}
	return nil
}

// Get returns a flat, read-only ObjectView for a live object, plus ok=false if
// the object does not exist or is recycled/invalid. The store never hands out a
// live *Object to external callers.
func (s *Store) Get(id types.ObjID) (ObjectView, bool) {
	shard := s.mu.readShard(uintptr(id))
	shard.RLock()
	defer shard.RUnlock()

	obj := s.liveObjectLocked(id)
	if obj == nil {
		return ObjectView{}, false
	}
	return obj.view(), true
}

// GetUnsafe returns a flat, read-only ObjectView without checking recycled
// status, plus ok=false if the slot was never allocated. Used by the database
// round-trip tool, which must inspect recycled slots too.
func (s *Store) GetUnsafe(id types.ObjID) (ObjectView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	obj := s.load(id)
	if obj == nil {
		return ObjectView{}, false
	}
	return obj.view(), true
}

var errObjectExists = errors.New("already exists")

// Add adds a new object to the store.
// Returns error if object ID already exists.
func (s *Store) Add(obj *Object) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.load(obj.id) != nil {
		return fmt.Errorf("object #%d: %w", obj.id, errObjectExists)
	}

	// Detach builder input once so later images can share published backing.
	obj = cloneObjectForReadTxn(obj)
	ts := s.bumpClockLocked()
	s.noteWaifRootsChanged()
	s.noteResolutionShapeChanged()
	stampObjectAll(obj, ts)
	s.noteImportedObject(obj)
	s.insertObjectLocked(obj)
	s.refreshDirectRefs(obj.id)
	return nil
}

// AddLoaded builds and adds the numbered objects of a loaded database, as Add
// would one at a time, preparing them on several processors. All of them get
// one version. On an error none is added.
func (s *Store) AddLoaded(builders []*ObjectBuilder) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	seen := make(map[types.ObjID]struct{}, len(builders))
	for _, b := range builders {
		if _, repeated := seen[b.ID()]; repeated || s.load(b.ID()) != nil {
			return fmt.Errorf("add loaded object #%d: %w", b.ID(), errObjectExists)
		}
		seen[b.ID()] = struct{}{}
	}

	ts := s.bumpClockLocked()
	s.noteWaifRootsChanged()
	s.noteResolutionShapeChanged()
	objects := make([]*Object, len(builders))
	holders := make([]directRefHolder, len(builders))
	parallel.Each(len(builders), func() func(int) {
		return func(i int) {
			obj := cloneObjectForReadTxn(builders[i].Build())
			stampObjectAll(obj, ts)
			s.noteImportedObject(obj)
			objects[i] = obj
			holders[i] = newDirectRefHolder(obj.id, obj)
		}
	})
	for _, obj := range objects {
		s.insertObjectLocked(obj)
	}
	s.publishDirectRefs(holders, 0)
	return nil
}

// AddAnonymous ingests an anonymous object loaded from the database into the
// store's out-of-band anonymous collection, keyed by its identity: the reader
// gives an object saved under serialization id n, and every _TYPE_ANON value
// naming it, the identity LoadedAnonymousIdentity(n). The identity never
// enters the directory, ids.max or ids.highWater, so a numbered create() can
// never take it. An object with a numbered id is refused. Returns an error
// when the identity already exists.
func (s *Store) AddAnonymous(obj *Object) error {
	if obj.id < AnonymousIdentityBase {
		panic(fmt.Sprintf("store: anonymous object added with numbered id #%d; anonymous identities start at AnonymousIdentityBase", obj.id))
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.ids.issueAnonymous(obj.id) {
		return fmt.Errorf("anonymous object #%d already exists", obj.id)
	}
	obj = cloneObjectNonVerbState(obj)
	obj.anonymous = true
	ts := s.bumpClockLocked()
	s.noteWaifRootsChanged()
	stampObjectAll(obj, ts)
	s.noteImportedObject(obj)
	s.anonObjects.insert(obj)
	s.noteObjectChanged(obj.id)
	casMaxID(&s.ids.anonHighWater, obj.id)
	return nil
}

// AddRecycledSlot counts a numbered slot loaded as recycled. The slot holds no
// object, but max_object() and the next create() must stay above it, as Toast
// keeps recycled slots in num_objects across a restart.
func (s *Store) AddRecycledSlot(id types.ObjID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noteMaxObjectChanged()
	casMaxID(&s.ids.highWater, id)
	casMaxID(&s.ids.max, id)
}

func (s *Store) insertObjectLocked(obj *Object) {
	s.publishLocked(obj.id, obj)

	// High water ID tracks all allocations (including anonymous); max object ID
	// excludes anonymous. Both are monotonic maxes (CAS) so concurrent decentralized
	// committers never lose the larger value.
	casMaxID(&s.ids.highWater, obj.id)
	if !obj.anonymous {
		casMaxID(&s.ids.max, obj.id)
	}
}

func (s *Store) ObjectIDsByNameSubstring(needle string, caseSensitive bool) []types.ObjID {
	return s.DirectTxn().CoarseObjectIDsByNameSubstring(needle, caseSensitive, nil)
}

// CoarseObjectIDsByNameSubstring scans live topology. The caller holds the
// coarse commit boundary and has applied staged creates and recycles. Names
// written since that boundary remain private and override the live name.
// The matches are appended to dst.
func (tx *StoreTxn) CoarseObjectIDsByNameSubstring(needle string, caseSensitive bool, dst []types.ObjID) []types.ObjID {
	s := tx.store
	s.mu.RLock()
	defer s.mu.RUnlock()

	var scalars map[types.ObjID]objectScalarWrite
	if tx.staged != nil {
		scalars = tx.staged.scalarWrites
	}
	searchNeedle := needle
	if !caseSensitive {
		searchNeedle = strings.ToLower(searchNeedle)
	}
	asciiNeedle := isASCII(searchNeedle)

	result := dst
	s.dir.forEachLiveObject(func(obj *Object) {
		name := obj.name
		if write, ok := scalars[obj.id]; ok && write.nameSet {
			name = write.name
		}
		var found bool
		switch {
		case caseSensitive:
			found = strings.Contains(name, searchNeedle)
		case asciiNeedle && isASCII(name):
			// strings.ToLower changes only A-Z in ASCII text; skip its copy.
			found = containsASCIIFold(name, searchNeedle)
		default:
			found = strings.Contains(strings.ToLower(name), searchNeedle)
		}
		if found {
			result = append(result, obj.id)
		}
	})
	return result
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// containsASCIIFold reports whether lowered, which has no upper-case letters,
// occurs in s with A-Z read as a-z.
func containsASCIIFold(s, lowered string) bool {
	n := len(lowered)
	for i := 0; i+n <= len(s); i++ {
		j := 0
		for j < n {
			c := s[i+j]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != lowered[j] {
				break
			}
			j++
		}
		if j == n {
			return true
		}
	}
	return false
}

func (s *Store) ObjectsOwnedBy(owner types.ObjID) []types.ObjID {
	return s.DirectTxn().CoarseObjectsOwnedBy(owner, nil)
}

// CoarseObjectsOwnedBy scans live numbered objects in ascending order.
// The caller holds the coarse boundary and has flushed staged topology.
// Owner writes made since that boundary still override the live owners.
// The matches are appended to dst.
func (tx *StoreTxn) CoarseObjectsOwnedBy(owner types.ObjID, dst []types.ObjID) []types.ObjID {
	s := tx.store
	s.mu.RLock()
	defer s.mu.RUnlock()

	var scalars map[types.ObjID]objectScalarWrite
	if tx.staged != nil {
		scalars = tx.staged.scalarWrites
	}
	result := dst
	s.dir.forEachLiveObject(func(obj *Object) {
		objectOwner := obj.owner
		if write := scalars[obj.id]; write.ownerSet {
			objectOwner = write.owner
		}
		if objectOwner == owner {
			result = append(result, obj.id)
		}
	})
	return result
}

// VisitAliasStrings calls fn with each string element of objID's "aliases"
// property, resolved as any property read is (a clear slot reads its
// ancestor's value), until fn returns false. It does nothing for an invalid
// object or a missing or non-list value. fn runs under the store read lock and
// must not call back into the store.
func (s *Store) VisitAliasStrings(objID types.ObjID, fn func(string) bool) {
	defer s.mu.lockReader().RUnlock()

	_, prop, errCode := s.findPropertyLocked(objID, "aliases")
	if errCode != types.E_NONE {
		return
	}
	// This lookup bypasses DirectTxn.object but exposes the same value.
	extendReadThrough(&s.directRead, prop.version)
	visitAliases(prop.value, fn)
}

// VisitAliasStrings resolves inherited aliases in the caller's snapshot.
func (tx *StoreTxn) VisitAliasStrings(objID types.ObjID, fn func(string) bool) {
	if tx.direct {
		tx.store.VisitAliasStrings(objID, fn)
		return
	}
	if prop, ec := tx.FindProperty(objID, "aliases"); ec == types.E_NONE {
		visitAliases(prop.Value, fn)
	}
}

func visitAliases(listVal types.Value, fn func(string) bool) {
	if listVal.Type() != types.TYPE_LIST {
		return
	}
	for i := 1; i <= listVal.Len(); i++ {
		if elem := listVal.Get(i); elem.Type() == types.TYPE_STR && !fn(elem.Str()) {
			return
		}
	}
}
