package store

import (
	"cmp"
	"slices"
	"strings"

	"github.com/MongooseMoo/barn/types"
)

// directoryQuery selects numbered objects by one scalar: by owner, or by a
// substring of the name.
type directoryQuery struct {
	byName        bool
	owner         types.ObjID
	needle        string // lowered unless caseSensitive
	caseSensitive bool
	asciiNeedle   bool
}

func (q *directoryQuery) matches(obj *Object) bool {
	switch {
	case !q.byName:
		return obj.owner == q.owner
	case q.caseSensitive:
		return strings.Contains(obj.name, q.needle)
	case q.asciiNeedle && isASCII(obj.name):
		// strings.ToLower changes only A-Z in ASCII text; skip its copy.
		return containsASCIIFold(obj.name, q.needle)
	default:
		return strings.Contains(strings.ToLower(obj.name), q.needle)
	}
}

// directoryScan is a query over every numbered object, and the committed
// objects that answered it. The commit asks it again: an object created,
// recycled, renamed or given away since then changes the answer. own holds the
// objects the transaction had itself created, recycled or changed by then,
// which were answered from its private view.
type directoryScan struct {
	query directoryQuery
	ids   []types.ObjID
	own   map[types.ObjID]struct{}
}

func (tx *StoreTxn) hasDirectoryScans() bool {
	return tx.meta != nil && len(tx.meta.directoryScans) != 0
}

// seesLiveStore reports whether the transaction reads the published store as it
// is now: nothing else can commit before it does, or it takes no snapshot.
func (tx *StoreTxn) seesLiveStore() bool {
	return tx.live() || tx.gateExempt || tx.liveMutated
}

// ObjectsOwnedBy appends the numbered objects owner owns to dst, in ascending
// order.
func (tx *StoreTxn) ObjectsOwnedBy(owner types.ObjID, dst []types.ObjID) []types.ObjID {
	return tx.scanDirectory(directoryQuery{owner: owner}, dst)
}

// ObjectIDsByNameSubstring appends the numbered objects whose name contains
// needle to dst, in ascending order.
func (tx *StoreTxn) ObjectIDsByNameSubstring(needle string, caseSensitive bool, dst []types.ObjID) []types.ObjID {
	if !caseSensitive {
		needle = strings.ToLower(needle)
	}
	return tx.scanDirectory(directoryQuery{byName: true, needle: needle, caseSensitive: caseSensitive, asciiNeedle: isASCII(needle)}, dst)
}

func (tx *StoreTxn) scanDirectory(query directoryQuery, dst []types.ObjID) []types.ObjID {
	s := tx.store
	if !tx.locked {
		defer s.mu.lockReader().RUnlock()
	}
	own := tx.ownScalars()
	live := tx.seesLiveStore()
	start := len(dst)
	if live {
		s.dir.forEachLiveObject(func(obj *Object) {
			if _, private := own[obj.id]; !private && query.matches(obj) {
				dst = append(dst, obj.id)
			}
		})
	} else {
		for i, seg := range s.dir.segs() {
			if seg == nil {
				continue
			}
			for offset := range seg.slots {
				slot := seg.slots[offset].Load()
				if slot == nil {
					continue
				}
				id := types.ObjID(i<<dirSegShift + offset)
				obj := slot.ptr.Load()
				if obj == nil || obj.scalarVersion > tx.readTS {
					obj = tx.objectLocked(id)
				}
				if !validLiveObject(obj) || !query.matches(obj) {
					continue
				}
				if _, private := own[id]; !private {
					dst = append(dst, id)
				}
			}
		}
	}
	if !live && !tx.readOnlyMode {
		tx.recordDirectoryScan(query, dst[start:], own)
	}
	committed := len(dst)
	for id := range own {
		if obj := tx.objects.value(id); validLiveObject(obj) && !obj.anonymous && query.matches(obj) {
			dst = append(dst, id)
		}
	}
	if len(dst) > committed {
		slices.Sort(dst[start:])
	}
	return dst
}

// ownScalars is the set of objects whose existence, name or owner the
// transaction has staged.
func (tx *StoreTxn) ownScalars() map[types.ObjID]struct{} {
	st := tx.staged
	if st == nil || len(st.createdObjects)+len(st.recycleWrites)+len(st.scalarWrites) == 0 {
		return nil
	}
	own := make(map[types.ObjID]struct{}, len(st.createdObjects)+len(st.recycleWrites)+len(st.scalarWrites))
	for id := range st.createdObjects {
		own[id] = struct{}{}
	}
	for id := range st.recycleWrites {
		own[id] = struct{}{}
	}
	for id := range st.scalarWrites {
		own[id] = struct{}{}
	}
	return own
}

// recordDirectoryScan keeps the first answer to each query. Every later one
// drew on the same snapshot, and on no fewer private objects.
func (tx *StoreTxn) recordDirectoryScan(query directoryQuery, ids []types.ObjID, own map[types.ObjID]struct{}) {
	m := tx.ensureMeta()
	for i := range m.directoryScans {
		if m.directoryScans[i].query == query {
			return
		}
	}
	m.directoryScans = append(m.directoryScans, directoryScan{query, slices.Clone(ids), own})
}

func (tx *StoreTxn) validateDirectoryScansLocked(first *types.ErrorCode) {
	s := tx.store
	for i := range tx.meta.directoryScans {
		scan := &tx.meta.directoryScans[i]
		rest, changed := scan.ids, types.ObjID(types.ObjNothing)
		s.dir.forEachLiveObject(func(obj *Object) {
			if changed != types.ObjNothing {
				return
			}
			if _, private := scan.own[obj.id]; private || !scan.query.matches(obj) {
				return
			}
			if len(rest) != 0 && rest[0] == obj.id {
				rest = rest[1:]
				return
			}
			changed = obj.id
			if len(rest) != 0 {
				changed = min(changed, rest[0])
			}
		})
		if changed == types.ObjNothing && len(rest) != 0 {
			changed = rest[0]
		}
		if changed != types.ObjNothing {
			c := ReadConflict{Kind: ConflictScalar, ObjID: changed, Read: tx.readTS}
			if obj := s.load(changed); obj != nil {
				c.Live = obj.scalarVersion
			}
			tx.noteConflict(first, types.E_INVARG, c)
			return
		}
	}
}

// RecycledObjects appends every number up to max_object() that names no valid
// object to dst, in ascending order.
func (tx *StoreTxn) RecycledObjects(dst []types.ObjID) []types.ObjID {
	s := tx.store
	if !tx.locked {
		defer s.mu.lockReader().RUnlock()
	}
	r := tx.recycledView(0, false)
	r.listed = true
	start := len(dst)
	dst = tx.readRecycled(func(upper types.ObjID, history *StoreTxn) []types.ObjID {
		return r.appendFree(s, upper, history, dst)
	})
	if !tx.seesLiveStore() && !tx.readOnlyMode {
		r.list = dst[start:]
		tx.recordRecycledRead(r)
	}
	return dst
}

// appendFree appends every free number through upper to dst.
func (r *recycledRead) appendFree(s *Store, upper types.ObjID, history *StoreTxn, dst []types.ObjID) []types.ObjID {
	start := len(dst)
	for id := r.nextFree(s, 0, upper, history); id != types.ObjNothing; id = r.nextFree(s, id+1, upper, history) {
		dst = append(dst, id)
	}
	committed := len(dst)
	for id, free := range r.own {
		if free && id <= upper {
			dst = append(dst, id)
		}
	}
	if len(dst) > committed {
		slices.SortFunc(dst[start:], cmp.Compare)
	}
	return dst
}
