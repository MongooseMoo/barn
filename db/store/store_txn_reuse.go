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
// nil, not released or from another store gives a plain BeginSnapshot.
func (s *Store) BeginSnapshotAfter(prev *StoreTxn) *StoreTxn {
	tx := s.BeginSnapshot(0)
	if prev == nil || prev.store != s || prev.direct || !prev.released.Load() {
		return tx
	}
	prev.store = nil // consumed: a second BeginSnapshotAfter(prev) begins plainly
	tx.scalarReads, prev.scalarReads = reusableMap(prev.scalarReads), nil
	tx.relationshipReads, prev.relationshipReads = reusableMap(prev.relationshipReads), nil
	tx.locationReads, prev.locationReads = reusableMap(prev.locationReads), nil
	tx.propertyReads, prev.propertyReads = reusableMap(prev.propertyReads), nil
	tx.propertyScans, prev.propertyScans = reusableMap(prev.propertyScans), nil
	tx.propertyShapeScans, prev.propertyShapeScans = reusableMap(prev.propertyShapeScans), nil
	tx.verbReads, prev.verbReads = reusableMap(prev.verbReads), nil
	tx.verbScans, prev.verbScans = reusableMap(prev.verbScans), nil
	tx.objects, prev.objects = reusableMap(prev.objects), nil
	// Commit also clears the bounded verb cache. Its empty backing is still
	// useful to the next slice; the call-site generation belongs to this one.
	tx.verbResolve, prev.verbResolve = prev.verbResolve, nil
	clear(tx.verbResolve)
	if pm := prev.meta; pm != nil {
		seen := reusableMap(pm.verbMemoSeen)
		var propHits []propResolveKey
		// The inline slot belongs to prev's metadata. Transfer grown storage.
		if cap(pm.propMemoHits) > len(pm.firstPropMemoHit) {
			propHits = reusableSlice(pm.propMemoHits)
		}
		if seen != nil || cap(pm.verbMemoHits) > 0 || propHits != nil {
			m := tx.ensureMeta()
			m.verbMemoSeen = seen
			m.verbMemoHits = reusableSlice(pm.verbMemoHits)
			m.propMemoHits = propHits
		}
		pm.verbMemoSeen, pm.verbMemoHits, pm.propMemoHits = nil, nil, nil
		clear(pm.firstPropMemoHit[:])
	}
	return tx
}

// reusableSlice is reusableMap for a list of keys.
func reusableSlice[T any](s []T) []T {
	if cap(s) == 0 || cap(s) > readerKeepLimit {
		return nil
	}
	clear(s)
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
