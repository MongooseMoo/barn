package store

import (
	"slices"
	"sync/atomic"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// store_history_gc.go — bounded history GC.
//
// Each object slot holds the OLD immutable *Object versions a read-only transaction
// needs for time-travel: a reader at readTS=R sees the newest version with
// version<=R; if the live image's version is > R it walks history newest->oldest
// for the newest entry with ts<=R. Without pruning the list grows unbounded
// (one entry per committed write per object). This file adds the live-readTS
// floor tracker and the per-object prune that frees provably-dead old versions.
//
// THE INVARIANT (never violated): a history entry H for object O may be freed
// only if some NEWER version of O has ts<=floor, where
//   floor = min readTS of any currently-live StoreTxn (or the current clock if
//           no txn is live).
// Then every current/future reader runs at readTS>=floor and sees that newer
// version (or beyond), never H, and no reader at readTS<floor exists. Per object
// the rule is: keep the newest entry with ts<=floor plus every entry with
// ts>floor; drop the strictly-older entries. The newest entry with ts<=floor is
// retained because a reader at exactly floor still needs it.
//
// The floor alone lets one long-lived reader retain every version written
// while it lives. pruneHistoryToReaders applies the same invariant per reader:
// of the entries above the floor it keeps only those some live or future
// reader can be served.

// Each reader occupies its own cache line until Release. Zero is quiescent,
// readTS+1 pins the corresponding epoch. Blocks grow to peak concurrency,
// independent of the number of publications or the lifetime of the store.
type readerPin struct {
	epoch    atomic.Uint64
	observed atomic.Uint64 // high water survives Release and pin reuse
	_        [48]byte
}

type readerRegistry struct {
	pins [32]readerPin
	next atomic.Pointer[readerRegistry]
}

func (r *readerRegistry) pin(shard uintptr, ts uint64) *readerPin {
	for {
		for i := range r.pins {
			p := &r.pins[(shard+uintptr(i))&(uintptr(len(r.pins))-1)]
			if p.epoch.Load() == 0 && p.epoch.CompareAndSwap(0, ts+1) {
				if ts > p.observed.Load() {
					p.observed.Store(ts)
				}
				return p
			}
		}
		if r.next.Load() == nil {
			r.next.CompareAndSwap(nil, new(readerRegistry))
		}
		r = r.next.Load()
	}
}

// A collector samples the publication clock BEFORE looking for pins. If
// it missed our pin (including a newly linked block), our confirming clock
// read must therefore be at least its cut. If our clock changed, repeat the
// handshake on our own slot before using the snapshot. This also covers a
// census that saw a previous value of our pin while we were registering.
func (tx *StoreTxn) pinCurrent(shard uintptr) uint64 {
	s := tx.store
	ts := s.clock.Load()
	tx.pin = s.readers.pin(shard, ts)
	for {
		next := s.clock.Load()
		if next == ts {
			return ts
		}
		ts = next
		tx.pin.epoch.Store(ts + 1)
		if ts > tx.pin.observed.Load() {
			tx.pin.observed.Store(ts)
		}
	}
}

func (r *readerRegistry) visit(f func(uint64)) {
	for ; r != nil; r = r.next.Load() {
		for i := range r.pins {
			if epoch := r.pins[i].epoch.Load(); epoch != 0 {
				f(epoch - 1)
			}
		}
	}
}

func (s *Store) oldestLiveReadTS() (oldest uint64, have bool) {
	s.readers.visit(func(ts uint64) {
		if !have || ts < oldest {
			oldest, have = ts, true
		}
	})
	return
}

func (s *Store) historyFloor() uint64 {
	floor := s.clock.Load()
	if oldest, have := s.oldestLiveReadTS(); have && oldest < floor {
		return oldest
	}
	return floor
}

// The head is attached to a stable object slot, and is visible before
// publication of its replacement. Readers need only their epoch pin.
// The immutable revisions stay alive while a reader is walking a detached
// suffix. The queue lock serializes changes to the chain and its metadata.
type objectRevision struct {
	objectHistory
	older atomic.Pointer[objectRevision]
}

func (s *Store) historySlot(id types.ObjID) *objectSlot {
	if slot := s.dir.slot(id); slot != nil {
		return slot
	}
	return s.anonObjects.slot(id)
}

func (s *Store) historyHead(id types.ObjID) *objectRevision {
	if slot := s.historySlot(id); slot != nil {
		return slot.older.Load()
	}
	return nil
}

func (head *objectRevision) at(ts uint64) *Object {
	for p := head; p != nil; p = p.older.Load() {
		if p.ts <= ts {
			return p.obj
		}
	}
	return nil
}

// Only the diagnostic census and exact-reader pruning need ascending order.
func (head *objectRevision) entries() []objectHistory {
	var entries []objectHistory
	for p := head; p != nil; p = p.older.Load() {
		entries = append(entries, p.objectHistory)
	}
	slices.Reverse(entries)
	return entries
}

type numberedRetirement struct {
	id         types.ObjID
	slot       *objectSlot
	ts, second uint64
	depth      int
	prev, next *numberedRetirement
}

// Only slots with superseded images are linked into the queues. Walk each
// once for snapshot roots and diagnostics, without scanning the directory.
func (h *historyIndex) heads(yield func(types.ObjID, *objectRevision) bool) {
	for i := range h.queues {
		q := &h.queues[i]
		q.mu.Lock()
		for r := q.numberedFirst; r != nil; r = r.next {
			if !yield(r.id, r.slot.older.Load()) {
				q.mu.Unlock()
				return
			}
		}
		q.mu.Unlock()
	}
}

func (s *Store) recordNumberedHistory(old *Object, ts uint64) (depth int, second uint64) {
	if old == nil || objectVersion(old) == ts {
		return 0, 0
	}
	slot := s.historySlot(old.id)
	h := s.history.queue(old.id)
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := slot.retirement
	if entry == nil {
		entry = &numberedRetirement{id: old.id, slot: slot}
		slot.retirement = entry
	} else {
		h.unlinkNumberedRetirementLocked(entry)
	}
	previous := slot.older.Load()
	node := &objectRevision{objectHistory: objectHistory{ts: objectVersion(old), obj: old}}
	// A coarse operation can supersede the same version more than once.
	if previous != nil && previous.ts == node.ts {
		previous = previous.older.Load()
	} else {
		entry.depth++
		if entry.depth == 2 {
			entry.second = node.ts
		}
	}
	node.older.Store(previous)
	slot.older.Store(node)
	// Disjoint publications can enqueue in either order. Only concurrent
	// writers can have a later timestamp, so usually this is a tail insert.
	prev := h.numberedLast
	for prev != nil && prev.ts > ts {
		prev = prev.prev
	}
	entry.prev = prev
	if prev == nil {
		entry.next = h.numberedFirst
		h.numberedFirst = entry
	} else {
		entry.next = prev.next
		prev.next = entry
	}
	if entry.next == nil {
		h.numberedLast = entry
	} else {
		entry.next.prev = entry
	}
	entry.ts = ts
	h.advertiseNumberedRetirementsLocked()
	return entry.depth, entry.second
}

func (h *retirementQueue) unlinkNumberedRetirementLocked(entry *numberedRetirement) {
	if entry.prev == nil {
		h.numberedFirst = entry.next
	} else {
		entry.prev.next = entry.next
	}
	if entry.next == nil {
		h.numberedLast = entry.prev
	} else {
		entry.next.prev = entry.prev
	}
	entry.prev, entry.next = nil, nil
}

func (h *retirementQueue) advertiseNumberedRetirementsLocked() {
	due := uint64(0)
	if h.numberedFirst != nil {
		due = h.numberedFirst.ts
	}
	h.numberedDue.Store(due)
}

func (s *Store) pruneNumberedRetirements() {
	s.retireThrough(s.clock.Load(), false)
}

// A release needs at most one pin scan, shared by every eligible queue.
func (s *Store) retireThrough(limit uint64, haveFloor bool) {
	for i := range s.history.queues {
		h := &s.history.queues[i]
		if due := h.numberedDue.Load(); due != 0 && due <= limit {
			if !haveFloor {
				limit = min(limit, s.historyFloor())
				haveFloor = true
			}
			if due <= limit {
				h.mu.Lock()
				for retired := h.numberedFirst; retired != nil && retired.ts <= limit; retired = h.numberedFirst {
					retired.slot.older.Store(nil)
					retired.slot.retirement = nil
					h.unlinkNumberedRetirementLocked(retired)
				}
				h.advertiseNumberedRetirementsLocked()
				h.mu.Unlock()
			}
		}
	}
}

// historyReaderPruneMin is the shortest history that is pruned to its readers.
const historyReaderPruneMin = 8

// readerPruneDue reports whether a history of n entries left by the floor
// prune should also be pruned to its readers. That prune reads every
// registration and copies what it keeps, so it runs each time the length
// reaches a power of two: a history that some reader really does need is
// rescanned once per doubling, and one that was cut back is rescanned only
// after it has grown to the same length again.
func readerPruneDue(n int) bool {
	return n >= historyReaderPruneMin && n&(n-1) == 0
}

// liveReadTimestamps returns the clock and, in ascending order, the readTS of
// every live transaction together with that clock. A registration missed
// by the scan confirms a cut at or above clock (see pinCurrent).
func (s *Store) liveReadTimestamps() (readers []uint64, clock uint64) {
	clock = s.clock.Load()
	s.readers.visit(func(ts uint64) { readers = append(readers, ts) })
	readers = append(readers, clock)
	slices.Sort(readers)
	return readers, clock
}

// pruneHistoryToReaders returns entries without the versions no reader can be
// served. readers and clock are what liveReadTimestamps returned.
//
// Entry i is the object's image from entries[i].ts until the next entry's ts,
// and the newest entry until the live image's version, which is not known here.
// A reader at R is served the newest entry with ts<=R, so entry i is needed by
// exactly the readers in that interval. A transaction that begins after the
// scan reads at or above clock, so it is served either the entry whose
// interval holds clock or one above it. Kept are therefore: the newest entry,
// every entry above clock, and every entry whose interval holds a reader or
// clock.
//
// The floor prune is the special case of one reader. It keeps everything above
// the oldest reader; this drops the versions that were written and superseded
// between two readers, which is all of them while one long task holds the
// floor and short tasks come and go at the clock.
//
// The kept entries are copied to a new slice: a snapshot read walks a captured
// header without the lock, so entries cannot be moved in place.
func pruneHistoryToReaders(entries []objectHistory, readers []uint64, clock uint64) []objectHistory {
	if len(entries) < 2 {
		return entries
	}
	needed := func(i int) bool {
		if i == len(entries)-1 || entries[i].ts > clock {
			return true
		}
		r, _ := slices.BinarySearch(readers, entries[i].ts)
		return r < len(readers) && readers[r] < entries[i+1].ts
	}
	keep := 0
	for i := range entries {
		if needed(i) {
			keep++
		}
	}
	if keep == len(entries) {
		return entries
	}
	kept := make([]objectHistory, 0, keep)
	for i := range entries {
		if needed(i) {
			kept = append(kept, entries[i])
		}
	}
	return kept
}

func (s *Store) pruneObjectHistory(id types.ObjID, floor uint64) {
	s.retireThrough(floor, true)
	s.trimRevisions(id, floor)
}

// Keep everything newer than the floor and the first version serving it.
// With a pinned floor, compact long chains against the exact active cuts,
// except during conflict tracking which requires intervening versions.
func (s *Store) trimRevisions(id types.ObjID, floor uint64) {
	slot := s.historySlot(id)
	if slot == nil {
		return
	}
	q := s.history.queue(id)
	q.mu.Lock()
	defer q.mu.Unlock()
	r := slot.retirement
	if r == nil || r.depth < 2 {
		return
	}
	head := slot.older.Load()
	if r.second <= floor {
		prev := head
		p := head
		depth := 1
		for p.ts > floor {
			prev = p
			p = p.older.Load()
			depth++
		}
		p.older.Store(nil)
		r.depth = depth
		r.second = prev.ts
	}
	if readerPruneDue(r.depth) && !s.conflicts.tracking.Load() {
		readers, clock := s.liveReadTimestamps()
		kept := pruneHistoryToReaders(head.entries(), readers, clock)
		if len(kept) < r.depth {
			var latest *objectRevision
			for _, h := range kept {
				n := &objectRevision{objectHistory: h}
				n.older.Store(latest)
				latest = n
			}
			slot.older.Store(latest)
			r.depth = len(kept)
			if len(kept) > 1 {
				r.second = kept[1].ts
			}
			isolationprobe.Note("reader_prune")
		}
	}
}

func (tx *StoreTxn) pruneAfterPublication(writes *writeSet, trim bool) {
	s := tx.store
	if trim {
		s.prunePublishedHistory(writes)
	} else if tx.locked {
		s.pruneNumberedRetirements()
	} else {
		s.retireThrough(tx.readTS, false)
	}
	if tx.locked || s.waifs.due.Load() <= tx.readTS {
		s.pruneWaifHistory()
	}
}

func (s *Store) prunePublishedHistory(writes *writeSet) {
	floor := s.historyFloor()
	s.retireThrough(floor, true)
	for i := range writes.entries {
		s.trimRevisions(writes.entries[i].id, floor)
	}
	for id := range writes.joined {
		s.trimRevisions(id, floor)
	}
}

// recordAnonymousRetirement runs under the publication locks. Advertise the entry
// before sampling the floor so a concurrent final reader cannot miss it.
func (s *Store) recordAnonymousRetirement(id types.ObjID, ts uint64) {
	h := &s.history
	h.anonymousMu.Lock()
	lazySet(&h.anonymousRetiredAt, id, ts)
	h.anonymousRetired = append(h.anonymousRetired, anonymousRetirement{id, ts})
	h.anonymousDue.Store(h.anonymousRetired[0].ts)
	h.anonymousMu.Unlock()
}

func (s *Store) pruneAnonymousRetirements() {
	due := s.history.anonymousDue.Load()
	if due == 0 || s.clock.Load() < due {
		return
	}
	if oldest, live := s.oldestLiveReadTS(); live && oldest < due {
		return
	}
	floor := s.historyFloor()
	if floor < due {
		return
	}
	s.retireThrough(floor, true)
	h := &s.history
	h.anonymousMu.Lock()
	defer h.anonymousMu.Unlock()
	for len(h.anonymousRetired) > 0 && h.anonymousRetired[0].ts <= floor {
		delete(h.anonymousRetiredAt, h.anonymousRetired[0].id)
		h.anonymousRetired = h.anonymousRetired[1:]
	}
	if len(h.anonymousRetired) == 0 {
		h.anonymousRetired, h.anonymousRetiredAt = nil, nil
		h.anonymousDue.Store(0)
	} else {
		h.anonymousDue.Store(h.anonymousRetired[0].ts)
	}
}

// HistoryStats is a point-in-time count of the superseded object images the
// store retains and of what holds the live-read floor behind the clock.
type HistoryStats struct {
	Objects, Entries int         // objects with history, and their entries in total
	MostObject       types.ObjID // the object with the most entries
	MostEntries      int
	Floor, Clock     uint64
	Readers          int // live readTS registrations
}

// HistoryStats counts retained history for diagnostics.
func (s *Store) HistoryStats() HistoryStats {
	stats := HistoryStats{Floor: s.historyFloor(), Clock: s.clock.Load()}
	s.mu.RLock()
	for id, head := range s.history.heads {
		n := 0
		for p := head; p != nil; p = p.older.Load() {
			n++
		}
		stats.Objects++
		stats.Entries += n
		if n > stats.MostEntries {
			stats.MostObject, stats.MostEntries = id, n
		}
	}
	s.mu.RUnlock()
	stats.Readers = s.ActiveReadTransactions()
	return stats
}

// release deregisters this transaction's readTS exactly once. Idempotent: the
// second caller is a no-op.
func (tx *StoreTxn) release() {
	if tx == nil {
		return
	}
	if tx.released.Swap(true) {
		return
	}
	tx.releasePropResolve()
	tx.releaseVerbSites()
	tx.forgetAncestry()
	tx.releaseVerbResolve()
	tx.noteEarlyRelease()
	tx.commitControl = nil
	if tx.store != nil {
		if tx.pin != nil {
			tx.pin.epoch.Store(0)
		}
		tx.store.pruneNumberedRetirements()
		tx.store.pruneAnonymousRetirements()
		if tx.store.waifs.pending.Load() {
			tx.store.pruneWaifHistory()
		}
	}
}

// Release deregisters this transaction's readTS from the live-read floor. Every
// holder of a BeginSnapshot transaction must call it when it finishes with the
// txn (commit+re-begin, or drop): an unreleased txn pins the history floor for
// the life of the store. It is safe to call multiple times. After Release the
// txn must not be used to read again.
func (tx *StoreTxn) Release() {
	if tx == nil || tx.direct {
		return
	}
	tx.release()
}
