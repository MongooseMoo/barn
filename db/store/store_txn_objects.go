package store

import (
	"math/bits"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

type objectScalarWrite struct {
	nameSet  bool
	name     string
	ownerSet bool
	owner    types.ObjID
	flagsSet bool
	flags    ObjectFlags
	// playerSince goes with flags.
	playerSince uint64
}

func (tx *StoreTxn) ObjectExists(objID types.ObjID) types.ErrorCode {
	_, ec := tx.existingObject(objID)
	return ec
}

// readableObject uses one image for existence, ownership, flags and enumeration.
func (tx *StoreTxn) readableObject(objID, programmer types.ObjID, wizard bool) (*Object, types.ErrorCode) {
	obj, ec := tx.existingObject(objID)
	if ec != types.E_NONE {
		return nil, types.E_INVARG
	}
	if !wizard {
		tx.markObjectScalarRead(objID, obj)
	}
	if !ObjectAllows(obj.owner, obj.flags, programmer, wizard, FlagRead) {
		return nil, types.E_PERM
	}
	return obj, types.E_NONE
}

// existingObject is ObjectExists returning the transaction's view of objID
// when it exists, so a caller that goes on to read the object need not fetch
// it again.
func (tx *StoreTxn) existingObject(objID types.ObjID) (*Object, types.ErrorCode) {
	obj := tx.object(objID)
	exists := validLiveObject(obj)
	tx.markExistenceRead(objID, obj, exists)
	if exists {
		return obj, types.E_NONE
	}
	if obj != nil && obj.recycled || obj == nil && objID >= AnonymousIdentityBase && tx.seesAnonymousRetirement(objID) {
		return nil, types.E_INVARG
	}
	return nil, types.E_INVIND
}

func (tx *StoreTxn) seesAnonymousRetirement(id types.ObjID) bool {
	s := tx.store
	if s == nil {
		return false
	}
	if !tx.locked {
		s.mu.RLock()
		defer s.mu.RUnlock()
		s.commitMu.Lock()
		defer s.commitMu.Unlock()
	}
	if !s.ids.anonymousIssued(id) || s.anonObjects.load(id) != nil {
		return false
	}
	s.history.anonymousMu.Lock()
	retiredAt := s.history.anonymousRetiredAt[id]
	s.history.anonymousMu.Unlock()
	return tx.direct || retiredAt <= tx.readTS
}

// seenObjects holds images Valid has answered true for, by object number.
// On the real workload one entry missed 76% of the time, 8 missed 39% and 16
// missed 23%.
type seenObjects [32]*Object

func (seen *seenObjects) slot(id types.ObjID) **Object {
	return &seen[uint64(id)%uint64(len(seen))]
}

// sawValid reports whether Valid has already answered true for id and marked
// the read. Only an observation of the original immutable image counts: a
// transaction-private copy may have been recycled or invalidated.
func (tx *StoreTxn) sawValid(id types.ObjID) bool {
	seen := *tx.seenValid.slot(id)
	return seen != nil && seen.id == id && (len(tx.owned) == 0 || tx.owned[id] == 0)
}

func (tx *StoreTxn) Valid(objID types.ObjID) bool {
	if tx.sawValid(objID) {
		return true
	}
	obj := tx.object(objID)
	exists := validLiveObject(obj)
	tx.markExistenceRead(objID, obj, exists)
	if exists && !tx.live() && tx.owned[objID] == 0 {
		*tx.seenValid.slot(objID) = obj
	}
	return exists
}

// An absent object has no published version. Treat its read as possibly made
// during an overlapping exclusive hold, where the object may reappear before
// the hold ends.
const absentObjectRead = ^uint64(0)

// markResolutionAbsence records a numbered object skipped by an ancestry walk.
func (tx *StoreTxn) markResolutionAbsence(id types.ObjID, obj *Object) {
	if !isolationprobe.Fault("resolution-absence") {
		tx.markExistenceRead(id, obj, false)
	}
}

// markExistenceRead records that there is a valid object at this id, or that
// there is none. A reader of its name, owner or flags marks a scalar read too.
func (tx *StoreTxn) markExistenceRead(objID types.ObjID, obj *Object, exists bool) {
	if isolationprobe.Fault("valid-reads") {
		return
	}
	if exists {
		if tx.readOnlyMode || tx.live() {
			return
		}
		if _, read := tx.existenceReads.get(objID); !read {
			tx.existenceReads.set(objID, obj.scalarVersion)
			tx.resourceAccess(ConflictScalar, objID, "", false)
		}
		return
	}
	if tx.readOnlyMode || tx.live() || objID < 0 {
		return
	}
	if tx.isRecycledStaged(objID) {
		return
	}
	if _, read := tx.scalarReads.get(objID); !read {
		tx.scalarReads.set(objID, absentObjectRead)
	}
}

func (tx *StoreTxn) ObjectName(objID types.ObjID) (string, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return "", types.E_INVIND
	}
	tx.markObjectScalarRead(objID, obj)
	return obj.name, types.E_NONE
}

// ObjectNameValue is ObjectName boxed as a TYPE_STR Value. The box is built
// when the name is written and shared by every reader, so `.name` does not
// allocate per read.
func (tx *StoreTxn) ObjectNameValue(objID types.ObjID) (types.Value, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.None, types.E_INVIND
	}
	tx.markObjectScalarRead(objID, obj)
	return obj.nameValue(), types.E_NONE
}

func (tx *StoreTxn) ObjectOwner(objID types.ObjID) (types.ObjID, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.ObjNothing, types.E_INVIND
	}
	tx.markObjectScalarRead(objID, obj)
	return obj.owner, types.E_NONE
}

func (tx *StoreTxn) ObjectFlags(objID types.ObjID) (ObjectFlags, types.ErrorCode) {
	if last := tx.lastFlags; last != nil && last.id == objID && tx.owned[objID] == 0 {
		return last.flags, types.E_NONE
	}
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return 0, types.E_INVIND
	}
	tx.markObjectScalarRead(objID, obj)
	if !tx.live() && tx.owned[objID] == 0 {
		tx.lastFlags = obj
	}
	return obj.flags, types.E_NONE
}

func (tx *StoreTxn) HasObjectFlag(objID types.ObjID, flag ObjectFlags) (bool, types.ErrorCode) {
	flags, errCode := tx.ObjectFlags(objID)
	if errCode != types.E_NONE {
		return false, errCode
	}
	return flags.Has(flag), types.E_NONE
}

// PlayerStatus reads existence, identity class, and the player flag from one image.
func (tx *StoreTxn) PlayerStatus(objID types.ObjID) (player, anonymous bool, code types.ErrorCode) {
	obj, code := tx.existingObject(objID)
	if code != types.E_NONE {
		return false, false, code
	}
	tx.markObjectScalarRead(objID, obj)
	return obj.flags.Has(FlagUser), obj.anonymous, types.E_NONE
}

// IsWizard reports the programmer's wizard flag in this transaction's view.
func (tx *StoreTxn) IsWizard(programmer types.ObjID) bool {
	wizard, ec := tx.HasObjectFlag(programmer, FlagWizard)
	return ec == types.E_NONE && wizard
}

func (tx *StoreTxn) ObjectIsAnonymous(objID types.ObjID) (bool, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		tx.markExistenceRead(objID, obj, false)
		return false, types.E_INVIND
	}
	tx.markObjectScalarRead(objID, obj)
	return obj.anonymous, types.E_NONE
}

// WriteCachedName uses an existing private scalar write. Test the live
// programmer flag each time. Non-wizards use the full protection, owner
// and player checks in the caller.
func (tx *StoreTxn) WriteCachedName(id, programmer types.ObjID, value types.Value) bool {
	if tx.lastPropWrite == nil || tx.trackNewReads || tx.diag != nil || value.Type() != types.TYPE_STR {
		return false
	}
	obj := tx.lastPropWrite.named
	if obj == nil || obj.id != id || !validLiveObject(obj) {
		return false
	}
	if programmer == id {
		if !obj.flags.Has(FlagWizard) {
			return false
		}
	} else if !tx.IsWizard(programmer) {
		return false
	}
	tx.invalidateObjectBytes()
	name := value.Str()
	if obj.name != name {
		w := tx.staged.scalarWrites[id]
		w.name = name
		tx.staged.scalarWrites[id] = w
	}
	obj.name, obj.nameVal = name, value
	return true
}

func (tx *StoreTxn) SetObjectName(objID types.ObjID, name string) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.SetObjectName(objID, name) })
	}
	obj := tx.mutableObject(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	tx.markObjectScalarRead(objID, obj)
	obj.setName(name)
	st := tx.ensureStage()
	write := st.scalarWrites[objID]
	write.nameSet = true
	write.name = name
	tx.resourceAccess(ConflictScalar, objID, "", true)
	lazySet(&st.scalarWrites, objID, write)
	if !tx.live() && tx.diag == nil && !tx.trackNewReads {
		if tx.lastPropWrite == nil {
			tx.lastPropWrite = &lastPropWriteCache{}
		}
		tx.lastPropWrite.named = obj
	}
	return types.E_NONE
}

func (tx *StoreTxn) SetObjectOwner(objID types.ObjID, owner types.ObjID) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.SetObjectOwner(objID, owner) })
	}
	obj := tx.mutableObject(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	tx.markObjectScalarRead(objID, obj)
	tx.store.owners.note(owner)
	obj.owner = owner
	st := tx.ensureStage()
	write := st.scalarWrites[objID]
	write.ownerSet = true
	tx.slotSources = true
	write.owner = owner
	tx.resourceAccess(ConflictScalar, objID, "", true)
	lazySet(&st.scalarWrites, objID, write)
	return types.E_NONE
}

func (tx *StoreTxn) SetObjectFlag(objID types.ObjID, flag ObjectFlags, enabled bool) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.SetObjectFlag(objID, flag, enabled) })
	}
	obj := tx.mutableObject(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	tx.markObjectScalarRead(objID, obj)
	if flag.Has(FlagInvalid) {
		tx.invalidateVerbAndWriteCaches()
		tx.privateVerbShape = true
	}
	if enabled {
		if flag.Has(FlagUser) && !obj.flags.Has(FlagUser) {
			obj.playerSince = tx.store.playerSeq.Add(1)
		}
		obj.flags = obj.flags.Set(flag)
	} else {
		obj.flags = obj.flags.Clear(flag)
	}
	st := tx.ensureStage()
	write := st.scalarWrites[objID]
	write.flagsSet = true
	tx.resourceAccess(ConflictScalar, objID, "", true)
	write.flags, write.playerSince = obj.flags, obj.playerSince
	lazySet(&st.scalarWrites, objID, write)
	return types.E_NONE
}

// CreateObject stages creation of a new NUMBERED object as a child of `parents`, owned
// by `owner`, committing on the decentralized MVCC path. It atomically allocates the id
// (immediately usable by the rest of the verb), builds the object's inherited-property
// image THROUGH the txn (recording the ancestor read deps that are its conflict
// footprint), saves a detached base in createdObjects for publication, caches a
// separate read-your-writes image, and stages a commutative children-add on each
// parent. Commit applies this object's staged writes to the detached base.
// A numbered create abandoned on retry gives its id back (ReturnCreatedIDs).
// Anonymous creation
// publishes immediately in the separate anonymous directory.
func (tx *StoreTxn) CreateObject(parents []types.ObjID, owner types.ObjID, anonymous ...bool) (types.ObjID, types.ErrorCode) {
	if len(anonymous) > 0 && anonymous[0] {
		return tx.store.createAnonymous(parents, owner)
	}
	return tx.CreateNumberedObject(parents, owner, false)
}

// CreateNumberedObject optionally skips WAIF references after reset_max_object.
func (tx *StoreTxn) CreateNumberedObject(parents []types.ObjID, owner types.ObjID, protectWaifs bool) (types.ObjID, types.ErrorCode) {
	if tx.direct {
		var newID types.ObjID
		errCode := tx.store.writeNow(func(w *StoreTxn) (errCode types.ErrorCode) {
			newID, errCode = w.CreateNumberedObject(parents, owner, protectWaifs)
			return errCode
		})
		return newID, errCode
	}
	newID := tx.store.allocateID()
	if protectWaifs && newID <= types.ObjID(tx.store.waifSlotMax.Load()) {
		reserved := tx.store.WaifSlots()
		for reserved[newID] {
			newID = tx.store.allocateID()
		}
	}
	if owner == types.ObjNothing {
		owner = newID
	}
	return tx.stageNumberedObject(newID, parents, owner)
}

func (tx *StoreTxn) stageNumberedObject(newID types.ObjID, parents []types.ObjID, owner types.ObjID) (types.ObjID, types.ErrorCode) {
	tx.forgetAncestry()
	tx.clearLastPropWrite()
	tx.store.owners.note(owner)
	obj := NewObject(newID, owner)
	obj.parents = append([]types.ObjID(nil), parents...)
	obj.properties = tx.copyInheritedProperties(parents, owner)
	tx.store.shareCreatedProperties(obj.properties)
	// Placeholder versions; the commit build re-stamps every version to the commit ts
	// (a brand-new object is entirely at its creation version).
	stampObjectAll(obj, tx.readTS)

	st := tx.ensureStage()
	tx.recordCreationTombstone(newID, st)
	lazySet(&st.createdObjects, newID, cloneObjectForReadTxn(obj))
	tx.invalidateOwnedPropResolve()
	tx.invalidateWaifClasses()
	tx.objects.set(newID, obj)
	tx.beforeFirstOwn()
	lazySet(&tx.owned, newID, facetsAll)

	// Add the new object to each parent's children (commutative setadd — two creates
	// under one parent commute; no read dep on the parent beyond copyInheritedProperties'
	// property-scan). Also update the cached parent for read-your-writes.
	for _, parentID := range parents {
		if p := tx.object(parentID); validLiveObject(p) {
			m := tx.mutableObject(parentID)
			if !m.children.contains(newID) {
				m.children = m.children.edit(contentsDelta{add: true, id: newID})
			}
			tx.stageChildrenDelta(parentID, contentsDelta{add: true, id: newID})
		}
	}

	if newID > tx.maxObjID {
		tx.maxObjID = newID
	}
	return newID, types.E_NONE
}

func (tx *StoreTxn) recordCreationTombstone(id types.ObjID, st *txnStagedWrites) {
	s := tx.store
	if s.load(id) == nil {
		return
	}
	// Coarse operations can install an image and then finish mutating it under
	// the write lock. Read its fields under the same lock as a snapshot lookup.
	if !tx.locked {
		s.mu.RLock()
		defer s.mu.RUnlock()
	}
	previous := s.load(id)
	if previous == nil || !previous.recycled {
		return
	}
	// A coarse flush can have published this task's recycle after readTS.
	cached := tx.objects.value(id)
	if version := objectVersion(previous); version <= tx.readTS ||
		(cached != nil && cached.recycled && objectVersion(cached) == version) {
		lazySet(&st.createdOver, id, previous)
	}
}

// MaxObject returns the highest non-anonymous id visible to this txn, including its own
// staged creates (read-your-writes for max_object()). For the direct txn that is the
// store's highest numbered id now, recycled ids included.
func (tx *StoreTxn) MaxObject() types.ObjID {
	if tx == nil {
		return -1
	}
	if tx.direct {
		return tx.store.maxObjectID()
	}
	return tx.maxObjID
}

// RecycleObject stages recycling a numbered object, as Toast's bf_recycle
// (objects.cc) ends: its contents move to #-1, each child gets the object's
// parents in its place, one child at a time, and the object becomes a
// tombstone. It stops with E_INVARG at a child those parents would give two
// properties of one name, leaving the object valid and the earlier children
// moved. release is ChangeParents's.
//
// The children and contents it read, none included, are the guard against a
// concurrent create under the object or move into it.
func (tx *StoreTxn) RecycleObject(id types.ObjID, release func(types.Value)) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.RecycleObject(id, release) })
	}
	obj := tx.object(id)
	if !validLiveObject(obj) || id >= AnonymousIdentityBase {
		return types.E_INVIND
	}
	tx.markObjectRelationshipRead(id, obj)
	for _, content := range obj.contents.copyIDs() {
		if ec := tx.MoveObject(content, types.ObjNothing, 0); ec != types.E_NONE {
			return ec
		}
	}
	children := append(obj.children.copyIDs(), obj.anonymousChildren.ids()...)
	if ec := tx.reparentRecycledChildren(id, children, release); ec != types.E_NONE {
		return ec
	}

	obj = tx.object(id)
	if loc := tx.object(obj.location); obj.location != types.ObjNothing && validLiveObject(loc) {
		tx.stageContentsDelta(tx.mutableFacetsOf(obj.location, loc, 0), contentsDelta{id: id})
	}
	for _, parentID := range obj.parents {
		tx.stageChildEdge(parentID, obj, false, nil)
	}

	// Stage the tombstone and reflect it in the cache (read-your-writes).
	tx.forgetAncestry()
	tx.clearLastPropWrite()
	st := tx.ensureStage()
	lazySet(&st.recycleWrites, id, true)
	tx.invalidateWaifClasses()
	m := tx.mutableObject(id)
	m.contents = objectContents{}
	m.location = types.ObjNothing
	m.properties = newPropTable()
	m.recycled = true
	m.flags = m.flags.Set(FlagRecycled | FlagInvalid)
	return types.E_NONE
}

// reparentRecycledChildren gives each child of id the parents of id in its
// place.
func (tx *StoreTxn) reparentRecycledChildren(id types.ObjID, children []types.ObjID, release func(types.Value)) types.ErrorCode {
	if len(children) == 0 {
		return types.E_NONE
	}
	moves := &childMoves{edges: make(map[types.ObjID]struct{ removed, added []contentsDelta })}
	defer func() { tx.stageChildEdges(moves) }()
	mayConflict := tx.recycleMayConflict(children)
	for _, childID := range children {
		child := tx.object(childID)
		if !validLiveObject(child) {
			continue
		}
		parents := parentsAfterRecycle(child.parents, id, tx.object(id).parents)
		if mayConflict {
			conflict, ec := tx.HasDuplicatePropertyInAncestry(parents)
			if ec != types.E_NONE {
				return ec
			}
			if conflict {
				return types.E_INVARG
			}
		}
		if ec := tx.changeParents(childID, parents, release, moves); ec != types.E_NONE {
			return ec
		}
	}
	return types.E_NONE
}

// IsRecycled reports whether id resolves to a recycled numbered tombstone in this txn's
// view, including a recycle this task staged decentrally but has not yet committed. A
// recycled anonymous object is not a recycled id: Toast's recycled_objects() lists only
// numbered ids (bf_recycled_objects, objects.cc:1258-1276), and an anonymous create does
// not take one (db_make_anonymous, db_objects.cc:425-437).
func (tx *StoreTxn) IsRecycled(id types.ObjID) bool {
	if tx.isRecycledStaged(id) {
		return true
	}
	obj := tx.object(id)
	return obj != nil && obj.recycled && !obj.anonymous
}

// VisitRecycledObjects walks invalid numbers through the published maximum.
// A loaded recycled marker has no directory entry. A live recycle leaves a
// tombstone. Neither the directory nor the allocation high water alone can
// describe this range. The callback runs with the shared Store lock held.
// The live bitmap skips 64 valid numbers per word; each candidate it leaves
// is confirmed against its image, as a publisher sharing the lock can swap the
// image before it clears the bit.
func (s *Store) VisitRecycledObjects(start types.ObjID, visit func(types.ObjID) bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	upper := s.maxObjectID()
	segs := s.dir.segs()
	for id := max(0, start); id <= upper; id++ {
		if int(id>>dirSegShift) < len(segs) {
			if seg := segs[id>>dirSegShift]; seg != nil {
				word := seg.liveMask[(id&dirSegMask)/64].Load()
				free := ^word & (^uint64(0) << (id & 63))
				if free == 0 {
					id |= 63
					continue
				}
				id = id&^63 + types.ObjID(bits.TrailingZeros64(free))
				if id > upper {
					return
				}
			}
		}
		if !validLiveObject(s.load(id)) && !visit(id) {
			return
		}
	}
}
