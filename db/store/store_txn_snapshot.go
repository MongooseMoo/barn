package store

import (
	"maps"
	"slices"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// object returns the transaction's view of objID. The direct transaction is
// shared between goroutines and keeps no cache: its readTS is the largest
// timestamp, so each call returns what is published now.
func (tx *StoreTxn) object(objID types.ObjID) *Object {
	if tx.direct {
		shard := tx.store.mu.lockReader()
		obj := tx.objectLocked(objID)
		if obj != nil {
			extendReadThrough(&tx.store.directRead, obj.propertyVersion)
		}
		shard.RUnlock()
		return obj
	}
	if obj, ok := tx.objects.get(objID); ok {
		return obj
	}
	if tx.store == nil {
		tx.objects.set(objID, nil)
		return nil
	}

	// A writeNow writer's caller already holds store.mu.Lock.
	if !tx.locked {
		obj := tx.readObject(objID)
		tx.objects.set(objID, obj)
		return obj
	}

	obj := tx.objectLocked(objID)
	tx.objects.set(objID, obj)
	return obj
}

// readObject resolves an image at readTS without retaining it in the task
// cache. The lock also excludes coarse writers while they finish an image.
func (tx *StoreTxn) readObject(objID types.ObjID) *Object {
	shard := ptrShard(tx)
	tx.store.mu.RLockShard(shard)
	obj := tx.objectLocked(objID)
	tx.store.mu.RUnlockShard(shard)
	return obj
}

// objectFacets names the parts of a txn-private copy that the copy holds by
// itself. A private copy starts as a shallow copy of the image it was taken from
// (facetObject: its own struct, every slice, map and node shared) and takes its
// own copy of a facet the first time a write changes that facet in place.
type objectFacets uint8

const (
	facetObject objectFacets = 1 << iota
	facetProperties
	facetPropOrder
	facetVerbs
	// facetsAll is every facet a write can change in place. Parents,
	// anonymousChildren and chparentChildren are only ever replaced whole.
	facetsAll = facetObject | facetProperties | facetPropOrder | facetVerbs
)

// mutableObject returns a txn-PRIVATE copy of the cached object whose own fields
// (name, owner, flags, location, versions, counts) may be set, materializing it
// (copy-on-write) if the cache holds a shared alias. A staging method that changes
// a facet in place (the properties table, propOrder, the verb
// list or a verb node) obtains the object through mutableFacets naming that
// facet instead, so the aliased published image is never written.
func (tx *StoreTxn) mutableObject(objID types.ObjID) *Object {
	return tx.mutableFacets(objID, 0)
}

// mutableFacets is mutableObject for a caller that will change facets in place:
// each one is the copy's own once this returns. Idempotent: repeat writes reuse
// the same private copy and its facets.
func (tx *StoreTxn) mutableFacets(objID types.ObjID, facets objectFacets) *Object {
	return tx.mutableFacetsOf(objID, tx.object(objID), facets)
}

// mutableFacetsOf is mutableFacets given obj, what tx.object(objID) returned
// with nothing staged since, so a caller holding the object need not fetch it
// again.
func (tx *StoreTxn) mutableFacetsOf(objID types.ObjID, obj *Object, facets objectFacets) *Object {
	if obj == nil {
		return nil
	}
	// Complete private staging normally. Commit or a boundary will discard
	// the speculation before it can publish or perform an external effect.
	tx.RequireReadTracking()
	tx.invalidateObjectByteEstimate()
	tx.invalidateOwnedPropResolve()
	if tx.owned[objID] == 0 {
		tx.beforeFirstOwn()
		obj = tx.privatizeCached(objID, obj)
	}
	tx.ownFacets(objID, obj, facets)
	return obj
}

// privatizeCached installs a shallow txn-private copy of base as the cache entry
// for objID and marks it owned. It takes NO store lock, so callers already holding
// store.mu (e.g. AdoptLiveRelationships) can use it directly without nesting the
// RLock. base is the object whose non-refreshed facets are preserved into the
// private copy (the current cached alias, or the live image when nothing is
// cached yet).
func (tx *StoreTxn) privatizeCached(objID types.ObjID, base *Object) *Object {
	// Copying the header preserves dispatch and all read marks. Local walk
	// hits check ownership, and actual verb edits invalidate site records.
	tx.clearLastPropWrite()
	clone := new(Object)
	*clone = *base
	tx.objects.set(objID, clone)
	lazySet(&tx.owned, objID, facetObject)
	return clone
}

// ownFacets gives obj, the txn's private copy of objID, its own copy of each of
// facets it still shares.
func (tx *StoreTxn) ownFacets(objID types.ObjID, obj *Object, facets objectFacets) {
	missing := facets &^ tx.owned[objID]
	if missing == 0 {
		return
	}
	if missing&facetProperties != 0 {
		// A numbered image's slots are immutable. Commit applies the staged
		// writes to its own image, independently of this private view.
		obj.properties = obj.properties.clone()
	}
	if missing&facetPropOrder != 0 {
		obj.propOrder = slices.Clone(obj.propOrder)
	}
	if missing&facetVerbs != 0 {
		obj.verbList = sharedVerbList(obj.verbList)
	}
	tx.owned[objID] |= missing
}

func (tx *StoreTxn) objectLocked(objID types.ObjID) (image *Object) {
	if tx.meta != nil && tx.meta.replayReads != nil {
		reads := tx.meta.replayReads
		if !reads.check(objID) {
			return nil
		}
		defer func() { reads.record(objID, image) }()
	}
	// Read aliasing: published images (and their history entries)
	// are IMMUTABLE after publish — every runtime mutation goes through
	// republishForMutation, which supersedes the slot with a fresh image and never
	// writes the old one. So a read transaction can ALIAS the image pointer directly
	// instead of deep-cloning the whole object (properties + verbs + code) on every
	// first touch. The txn-local mutable copy is created only on the first STAGED
	// WRITE to the object (mutableObject/privatizeCached, true copy-on-write).
	// Both held publication controls exclude #11 from the reader's cut.
	if cut := isolationprobe.StaleCut(); cut != 0 && objID == 11 {
		return tx.store.historyHead(objID).at(cut)
	}
	var live *Object
	if slot := tx.store.dir.slot(objID); slot != nil {
		live = slot.imageAt(tx.readTS)
	}
	if live == nil {
		live = tx.store.anonObjects.load(objID)
	}
	if live == nil && objID >= AnonymousIdentityBase {
		// A retired identity is no longer discoverable on first touch.
		// Readers already holding the image retain their private binding.
		return nil
	}
	if live != nil && objectVersion(live) <= tx.readTS {
		return live
	}

	return tx.store.historyHead(objID).at(tx.readTS)
}

// The mark helpers record a snapshot transaction's read set. A live transaction
// (the direct one, or a writeNow writer) has no read set to validate.

func (tx *StoreTxn) markObjectScalarRead(objID types.ObjID, obj *Object) {
	if tx == nil || tx.readOnlyMode || tx.live() || obj == nil {
		return
	}
	if _, exists := tx.scalarReads.get(objID); exists {
		return
	}
	tx.scalarReads.set(objID, obj.scalarVersion)
	tx.resourceAccess(ConflictScalar, objID, "", false)
}

func (tx *StoreTxn) markObjectRelationshipRead(objID types.ObjID, obj *Object) {
	if tx == nil || tx.readOnlyMode || tx.live() || obj == nil {
		return
	}
	if _, exists := tx.relationshipReads.get(objID); exists {
		return
	}
	tx.relationshipReads.set(objID, obj.relationshipVersion)
	tx.resourceAccess(ConflictRelationship, objID, "", false)
}

func (tx *StoreTxn) markObjectParentsRead(objID types.ObjID, obj *Object) {
	if tx == nil || tx.readOnlyMode || tx.live() || obj == nil {
		return
	}
	if _, exists := tx.parentsReads.get(objID); exists {
		return
	}
	tx.parentsReads.set(objID, obj.parentsVersion)
	tx.resourceAccess(ConflictParents, objID, "", false)
}

func (tx *StoreTxn) markPropertyRead(objID types.ObjID, name string, prop Property) {
	if tx == nil || tx.readOnlyMode || tx.live() {
		return
	}
	tx.markPropertyReadKey(objID, propertyNameKey(name), prop)
}

// markPropertyReadKey is markPropertyRead for a name already in canonical
// (lowercase) key form — the map key returned by a properties lookup — so the
// hot read path lowers a name once per resolution instead of once per mark.
func (tx *StoreTxn) markPropertyReadKey(objID types.ObjID, key string, prop Property) {
	if tx == nil || tx.readOnlyMode || tx.live() {
		return
	}
	rkey := propertyReadKey{objID: objID, name: key}
	if tx.staged == nil && len(tx.propertyWrites) == 0 {
		tx.recordPropertyRead(rkey, prop)
		return
	}
	// A whole read already recorded at this version leaves nothing to add,
	// whatever is staged.
	if version, seen := tx.propertyReads.get(rkey); seen && version == prop.version {
		return
	}
	wkey := propertyWriteKey(rkey)
	if st := tx.staged; st != nil {
		if _, staged := st.propertyDefines[wkey]; staged {
			return
		}
		// A slot this txn renamed has no slot of that name in the published image.
		if _, staged := st.propertyRenames[wkey]; staged {
			return
		}
	}
	if _, staged := tx.propertyWrites[wkey]; staged {
		// A slot written only through keyed assignments holds the snapshot's
		// other entries, which commit replaces with the live ones. Reading it any
		// other way depends on all of them, so it is a whole read at the version
		// the transaction saw.
		if st := tx.mapKeys[rkey]; st != nil && (len(st.written) > 0 && !isolationprobe.Fault("map-key-whole-read") || st.hasDelta && !isolationprobe.Fault("list-delta-escape")) {
			if _, whole := tx.propertyReads.get(rkey); !whole {
				tx.propertyReads.set(rkey, st.version)
				if st.hasDelta && tx.diag != nil {
					tx.diag.noteDegraded(rkey, DegradeProjection)
				}
			}
		}
		return
	}
	tx.recordPropertyRead(rkey, prop)
}

// recordPropertyRead adds a read of a slot that has no staged write.
func (tx *StoreTxn) recordPropertyRead(rkey propertyReadKey, prop Property) {
	if !tx.propertyReads.add(rkey, prop.version) {
		return
	}
	if tx.trackNewReads {
		m := tx.ensureMeta()
		m.newReads = append(m.newReads, rkey)
	}
	if tx.sampleReadClocks {
		m := tx.ensureMeta()
		lazySet(&m.readClocks, rkey, tx.store.clock.Load())
		if tx.diag != nil {
			tx.diag.noteRead(rkey, &prop)
		}
	}
}

// markPropertyAccess records that the slot can be read, whatever its value. It
// reports false when only an ordinary read mark is right.
func (tx *StoreTxn) markPropertyAccess(objID types.ObjID, key string, prop Property) bool {
	if tx.readOnlyMode || tx.live() || tx.liveMutated {
		return false
	}
	rkey := propertyReadKey{objID: objID, name: key}
	if _, read := tx.accessReads.get(rkey); read {
		return true
	}
	if _, read := tx.propertyReads.get(rkey); read {
		return true
	}
	if st := tx.mapKeys[rkey]; st != nil {
		return true // its validation covers all but the value
	}
	if _, staged := tx.propertyWrites[propertyWriteKey(rkey)]; staged {
		return false
	}
	if st := tx.staged; st != nil {
		if _, defined := st.propertyDefines[propertyWriteKey(rkey)]; defined || st.createdObjects[objID] != nil || len(st.propertyRenames) != 0 {
			return false
		}
	}
	tx.accessReads.set(rkey, accessOf(prop))
	return true
}

func (tx *StoreTxn) markPropertyScan(objID types.ObjID, obj *Object) {
	if tx == nil || tx.readOnlyMode || tx.live() || obj == nil {
		return
	}
	tx.propertyScans.set(objID, obj.propertyVersion)
	tx.resourceAccess(ConflictPropertyScan, objID, "", false)
}

// markPropertyShapeScan records that this txn's result depends on which slots
// obj HAS (an ancestry walk fell through it), not on any slot's value. It is
// validated against propertyShapeVersion, which value writes do not move.
func (tx *StoreTxn) markPropertyShapeScan(objID types.ObjID, obj *Object) {
	if tx == nil || tx.readOnlyMode || tx.live() || obj == nil {
		return
	}
	if version, ok := tx.propertyShapeScans.get(objID); ok && version == obj.propertyShapeVersion {
		return
	}
	tx.propertyShapeScans.set(objID, obj.propertyShapeVersion)
	tx.resourceAccess(ConflictPropertyShape, objID, "", false)
}

func (tx *StoreTxn) markVerbRead(objID types.ObjID, verb *Verb) {
	if tx == nil || tx.readOnlyMode || tx.live() || verb == nil {
		return
	}
	key := verbKey{objID: objID, id: verb.id}
	if tx.staged != nil {
		if _, staged := tx.staged.verbWrites[key]; staged {
			return
		}
	}
	tx.verbReads.set(key, verb.version)
	if tx.diag != nil && len(verb.names) > 0 {
		tx.resourceAccess(ConflictVerb, objID, verb.names[0], false)
	}
}

func (tx *StoreTxn) markVerbScan(objID types.ObjID, obj *Object) {
	if tx == nil || tx.readOnlyMode || tx.live() || obj == nil {
		return
	}
	if _, exists := tx.verbScans.get(objID); exists {
		return
	}
	tx.verbScans.set(objID, obj.verbVersion)
	tx.resourceAccess(ConflictVerbScan, objID, "", false)
}

// cloneObjectNonVerbState retains all non-verb defensive copies made by a full
// clone. Metadata-only verb publication must preserve these ownership boundaries
// too: builders may have supplied retained relationship/order slice inputs.
func cloneObjectNonVerbState(obj *Object) *Object {
	if obj == nil {
		return nil
	}
	clone := *obj
	clone.parents = append([]types.ObjID(nil), obj.parents...)
	clone.children = obj.children.clone()
	clone.contents = newContents(obj.contents.clone())
	clone.propOrder = append([]string(nil), obj.propOrder...)

	clone.properties = obj.properties.clone()
	// Every writer of chparentChildren makes the map when it is nil.
	clone.chparentChildren = nil
	if len(obj.chparentChildren) > 0 {
		clone.chparentChildren = maps.Clone(obj.chparentChildren)
	}
	return &clone
}

func cloneObjectForReadTxn(obj *Object) *Object {
	clone := cloneObjectNonVerbState(obj)
	if clone == nil {
		return nil
	}

	clone.verbList = make([]*Verb, 0, len(obj.verbList))
	for _, verb := range obj.verbList {
		clone.verbList = append(clone.verbList, cloneVerbForReadTxn(verb))
	}

	return clone
}

// cloneObjectSharingVerbs is cloneObjectForReadTxn without copying the verb
// nodes: the clone has its own verb list holding the same nodes, except that a
// node over borrowed input is copied. A node is never written while the clone
// shares it; the code that changes one replaces it first (ownVerbAt).
func cloneObjectSharingVerbs(obj *Object) *Object {
	clone := cloneObjectNonVerbState(obj)
	if clone == nil {
		return nil
	}
	clone.verbList = sharedVerbList(obj.verbList)
	return clone
}

// sharedVerbList returns a new verb list holding list's nodes, except that a
// node over borrowed input is copied.
func sharedVerbList(list []*Verb) []*Verb {
	shared := make([]*Verb, len(list))
	for i, verb := range list {
		if verb != nil && !verb.backingOwned {
			verb = cloneVerbForReadTxn(verb)
		}
		shared[i] = verb
	}
	return shared
}

// ownVerbAt replaces obj.verbList[index] with a copy obj alone holds and returns
// it. obj is a private copy or an image a commit is building, whose list may
// share its nodes with a published image. The copy shares the node's names and
// code, which a write replaces rather than changes.
func ownVerbAt(obj *Object, index int) *Verb {
	verb := *obj.verbList[index]
	obj.verbList[index] = &verb
	return &verb
}

func cloneVerbForReadTxn(verb *Verb) *Verb {
	if verb == nil {
		return nil
	}
	clone := *verb
	clone.names = append([]string(nil), verb.names...)
	// lowerNames is immutable once built (renames build a fresh slice), so the
	// clone can share the backing array instead of copying.
	clone.lowerNames = verb.lowerNames
	// codeKey rides along in the struct copy: the clone's code is byte-identical
	// to the original's, so the key still describes it. A later write to the
	// clone goes through setCodeOwned/setCodeCopy, which replace the source array
	// and refresh both together. Proven-owned source is therefore immutable even
	// in a txn-private node. Borrowed constructor/loader input still needs copying.
	if !verb.backingOwned {
		clone.code = append([]string(nil), verb.code...)
	}
	clone.backingOwned = true
	return &clone
}
