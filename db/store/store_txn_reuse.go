package store

// readerKeepLimit bounds the maps a next snapshot takes over from a released
// one. Maps never shrink, so a slice that read more than this many keys of one
// kind leaves that map to the garbage collector.
const readerKeepLimit = 1 << 16

// BeginSnapshotAfter is BeginSnapshot for the next slice of the work prev ran.
// A task that yields to commit starts its next slice on a fresh snapshot, and
// most of what that slice reads it reads for the first time in the new
// transaction: every read mark and memo record is a map insert. Growing those
// maps from empty again on every slice was about a seventh of a long
// read-heavy command. prev must already be released; its read-dependency,
// object-cache and memo maps, emptied, become the new transaction's, and prev
// keeps none of them. Nothing prev read or cached carries over. A prev that is
// nil, pooled, not released or from another store keeps its own storage.
// Like BeginSliceSnapshot, the returned view is independently borrowed
// and should be returned with ReturnSliceSnapshot after its final use.
func (s *Store) BeginSnapshotAfter(prev *StoreTxn) *StoreTxn {
	tx := s.BeginSliceSnapshot(false)
	if prev == nil || prev.store != s || prev.direct || prev.slot != nil || !prev.released.Load() {
		return tx
	}
	prev.store = nil // consumed: a second BeginSnapshotAfter(prev) begins plainly
	tx.takeStorage(prev)
	return tx
}

func (tx *StoreTxn) takeStorage(prev *StoreTxn) {
	tx.scalarReads.takeStorage(&prev.scalarReads)
	tx.existenceReads.takeStorage(&prev.existenceReads)
	tx.relationshipReads.takeStorage(&prev.relationshipReads)
	tx.parentsReads.takeStorage(&prev.parentsReads)
	tx.childrenReads.takeStorage(&prev.childrenReads)
	tx.locationReads.takeStorage(&prev.locationReads)
	tx.propertyReads.takeStorage(&prev.propertyReads)
	tx.accessReads.takeStorage(&prev.accessReads)
	tx.propertyScans.takeStorage(&prev.propertyScans)
	tx.propertyShapeScans.takeStorage(&prev.propertyShapeScans)
	tx.verbReads.takeStorage(&prev.verbReads)
	tx.verbScans.takeStorage(&prev.verbScans)
	tx.objects.takeStorage(&prev.objects)
	// Commit also clears the bounded verb cache. Its empty backing is still
	// useful to the next slice; the call-site generation belongs to this one.
	tx.verbResolve, prev.verbResolve = prev.verbResolve, nil
	clear(tx.verbResolve)
	if pm := prev.meta; pm != nil {
		seen := reusableMap(pm.verbMemoSeen)
		var propHits []propMemoHit
		// The inline slot belongs to prev's metadata. Transfer grown storage.
		if cap(pm.propMemoHits) > len(pm.firstPropMemoHit) {
			propHits = reusableSlice(pm.propMemoHits)
		}
		verbHits := reusableSlice(pm.verbMemoHits)
		if prev.slot != nil {
			// The pooled slot keeps its own metadata, detached until the
			// next borrower needs it. Drop all callbacks and observations.
			*pm = txnMeta{verbMemoSeen: seen, verbMemoHits: verbHits, propMemoHits: propHits}
			return
		}
		pm.verbMemoSeen, pm.verbMemoHits, pm.propMemoHits = nil, nil, nil
		clear(pm.firstPropMemoHit[:])
		if seen != nil || verbHits != nil || propHits != nil {
			m := tx.ensureMeta()
			m.verbMemoSeen = seen
			m.verbMemoHits = verbHits
			m.propMemoHits = propHits
		}
	}
}

// reusableSlice is reusableMap for a list of keys.
func reusableSlice[T any](s []T) []T {
	if cap(s) == 0 || cap(s) > readerKeepLimit {
		return nil
	}
	clear(s[:cap(s)])
	return s[:0]
}

// reusableMap empties m for another transaction, or returns nil when m is nil,
// empty or larger than readerKeepLimit.
func reusableMap[K comparable, V any](m map[K]V) map[K]V {
	if len(m) == 0 || len(m) > readerKeepLimit {
		return nil
	}
	clear(m)
	return m
}
