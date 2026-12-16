package store

import (
	"slices"
	"sync/atomic"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// store_history_gc.go — bounded history GC.
//
// s.history.byID[id] holds the OLD immutable *Object versions a read-only transaction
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
	epoch atomic.Uint64
	_     [56]byte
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

type numberedRetirement struct {
	id         types.ObjID
	ts         uint64
	prev, next *numberedRetirement
}

// recordNumberedHistory tracks the publication after which none of this ID's
// history is readable. Publications serialize under store.mu or commitMu. Each
// moves its touched IDs to the tail at that publication's timestamp, and keeps
// the previous published image available even before the shared commit clock
// advances. A reader release sees the advertised work before either path samples
// the floor.
func (s *Store) recordNumberedHistory(old *Object, ts uint64) {
	h := &s.history
	h.mu.Lock()
	h.recordNumberedHistoryLocked(old, ts)
	h.advertiseNumberedRetirementsLocked()
	h.mu.Unlock()
}

// recordNumberedHistoryLocked returns the history after appending old.
func (h *historyIndex) recordNumberedHistoryLocked(old *Object, ts uint64) []objectHistory {
	if old == nil || objectVersion(old) == ts {
		return nil
	}
	entries := withHistoryEntry(h.byID[old.id], objectHistory{ts: objectVersion(old), obj: old})
	h.byID[old.id] = entries
	entry := h.numberedByID[old.id]
	if entry == nil {
		entry = &numberedRetirement{id: old.id}
		lazySet(&h.numberedByID, old.id, entry)
	} else if entry != h.numberedLast {
		h.unlinkNumberedRetirementLocked(entry)
	}
	if entry != h.numberedLast {
		entry.prev = h.numberedLast
		if h.numberedLast == nil {
			h.numberedFirst = entry
		} else {
			h.numberedLast.next = entry
		}
		h.numberedLast = entry
	}
	entry.ts = ts
	return entries
}

func (h *historyIndex) unlinkNumberedRetirementLocked(entry *numberedRetirement) {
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

func (h *historyIndex) advertiseNumberedRetirementsLocked() {
	due := uint64(0)
	if h.numberedFirst != nil {
		due = h.numberedFirst.ts
	}
	h.numberedDue.Store(due)
}

func (s *Store) pruneNumberedRetirements() {
	due := s.history.numberedDue.Load()
	if due == 0 || s.clock.Load() < due {
		return
	}
	if oldest, live := s.oldestLiveReadTS(); live && oldest < due {
		return
	}
	h := &s.history
	h.mu.Lock()
	defer h.mu.Unlock()
	// The first eligible release takes the exact floor. Other releases recheck
	// under the same lock, so only one scans for work that has already retired.
	if due := h.numberedDue.Load(); due != 0 && s.clock.Load() >= due {
		if floor := s.historyFloor(); floor >= due {
			h.pruneNumberedRetirementsLocked(floor)
		}
	}
}

func (h *historyIndex) pruneNumberedRetirementsLocked(floor uint64) {
	for retired := h.numberedFirst; retired != nil && retired.ts <= floor; retired = h.numberedFirst {
		delete(h.byID, retired.id)
		delete(h.numberedByID, retired.id)
		h.unlinkNumberedRetirementLocked(retired)
	}
	h.advertiseNumberedRetirementsLocked()
}

// pruneHistoryBelowFloorLocked drops the dead old versions of object id from
// s.history.byID given floor. It is called holding s.history.mu (so it is serialized
// with objectLocked's header capture and with concurrent committers' appends).
//
// entries are append-ordered, hence ascending by ts (each commit draws a strictly
// larger clock value). Find the largest index k with entries[k].ts <= floor; that
// entry is the newest version a reader at exactly floor still needs, so keep it
// and everything after it, dropping [0:k). If no entry has ts<=floor (k undefined)
// every entry is still needed by some reader below floor — keep all. Reslicing
// forward (entries[k:]) leaves the backing array intact for an objectLocked walk
// that already captured the old header. A retained suffix can still pin that
// array until the history is copied or retired.
func pruneHistoryBelowFloorLocked(entries []objectHistory, floor uint64) []objectHistory {
	if len(entries) == 0 {
		return entries
	}
	// Largest index with ts <= floor (entries ascending by ts).
	k := -1
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].ts <= floor {
			k = i
			break
		}
	}
	if k <= 0 {
		// k==-1: nothing <= floor, all entries still needed. k==0: newest-<=floor
		// is already the first entry, nothing to drop.
		return entries
	}
	return entries[k:]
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

// pruneObjectHistory prunes object id's history to the current floor under
// history.mu, and to its readers when that is due. Safe to call from the
// decentralized publish path (which holds store.mu.RLock + commitMu) and
// from the coarse path (store.mu.Lock).
//
// The conflict census dates a rewrite by walking every image newer than the
// losing transaction's snapshot (propertyWasStaleAtRead), so while it is
// tracking, history is pruned to the floor only.
func (s *Store) pruneObjectHistory(id types.ObjID, floor uint64) {
	s.history.mu.Lock()
	if due := s.history.numberedDue.Load(); due != 0 && floor >= due {
		s.history.pruneNumberedRetirementsLocked(floor)
	}
	remaining := s.history.trimObjectHistoryLocked(id, floor)
	s.history.mu.Unlock()
	if !readerPruneDue(remaining) || s.conflicts.tracking.Load() {
		return
	}
	// The registry is scanned outside history.mu. Entries appended in between
	// are kept by the rule above whatever the scan saw.
	readers, clock := s.liveReadTimestamps()
	s.history.mu.Lock()
	s.history.pruneObjectToReadersLocked(id, readers, clock)
	s.history.mu.Unlock()
}

func (h *historyIndex) trimObjectHistoryLocked(id types.ObjID, floor uint64) int {
	entries := h.byID[id]
	if len(entries) < 2 {
		return len(entries)
	}
	pruned := pruneHistoryBelowFloorLocked(entries, floor)
	if len(pruned) != len(entries) {
		h.byID[id] = pruned
	}
	return len(pruned)
}

func (h *historyIndex) pruneObjectToReadersLocked(id types.ObjID, readers []uint64, clock uint64) {
	entries := h.byID[id]
	if len(entries) > 1 {
		if pruned := pruneHistoryToReaders(entries, readers, clock); len(pruned) != len(entries) {
			h.byID[id] = pruned
			isolationprobe.Note("reader_prune")
		}
	}
}

func (tx *StoreTxn) pruneAfterPublication(writes *writeSet, trim bool) {
	s := tx.store
	if trim {
		s.prunePublishedHistory(writes)
	} else if tx.locked || s.history.numberedDue.Load() <= tx.readTS {
		s.pruneNumberedRetirements()
	}
	if tx.locked || s.waifs.due.Load() <= tx.readTS {
		s.pruneWaifHistory()
	}
}

func (s *Store) prunePublishedHistory(writes *writeSet) {
	floor := s.historyFloor()
	h := &s.history
	var census []types.ObjID
	trackReaders := !s.conflicts.tracking.Load()
	h.mu.Lock()
	if due := h.numberedDue.Load(); due != 0 && floor >= due {
		h.pruneNumberedRetirementsLocked(floor)
	}
	trim := func(id types.ObjID) {
		if n := h.trimObjectHistoryLocked(id, floor); trackReaders && readerPruneDue(n) {
			census = append(census, id)
		}
	}
	for i := range writes.entries {
		trim(writes.entries[i].id)
	}
	for id := range writes.joined {
		trim(id)
	}
	h.mu.Unlock()
	if len(census) > 0 {
		readers, clock := s.liveReadTimestamps()
		h.mu.Lock()
		for _, id := range census {
			h.pruneObjectToReadersLocked(id, readers, clock)
		}
		h.mu.Unlock()
	}
}

// recordAnonymousRetirement runs under the publication locks. Advertise the entry
// before sampling the floor so a concurrent final reader cannot miss it.
func (s *Store) recordAnonymousRetirement(id types.ObjID, ts uint64) {
	h := &s.history
	h.mu.Lock()
	lazySet(&h.anonymousRetiredAt, id, ts)
	h.anonymousRetired = append(h.anonymousRetired, anonymousRetirement{id, ts})
	h.anonymousDue.Store(h.anonymousRetired[0].ts)
	h.mu.Unlock()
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
	h := &s.history
	h.mu.Lock()
	defer h.mu.Unlock()
	// A recycle also replaces the parent images. Use the same exact
	// floor for any history it just made unreachable.
	if due := h.numberedDue.Load(); due != 0 && due <= floor {
		h.pruneNumberedRetirementsLocked(floor)
	}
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
	s.history.mu.Lock()
	for id, entries := range s.history.byID {
		stats.Objects++
		stats.Entries += len(entries)
		if len(entries) > stats.MostEntries {
			stats.MostObject, stats.MostEntries = id, len(entries)
		}
	}
	s.history.mu.Unlock()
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
