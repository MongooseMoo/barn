package store

import (
	"cmp"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// Renewing a transaction at a stale read of a hot property.
//
// A task reads at the snapshot it began on. A property that nearly every task
// reads and then writes -- a global counter -- is rewritten many times while one
// task runs, so by the time the task reads it the snapshot's value is usually
// one some commit has already superseded. The task is then certain to lose
// validation, however short the rest of it is.
//
// FindPropertyRenewing notices this at the read. When a lookup's first read of a
// hot property returns a version that is no longer the live one, it moves the
// task onto a transaction at the current clock (renewAtCurrentClock) and makes
// the read again there.
//
// Correctness: everything the task did before the read is described by the reads
// it recorded, all taken at snapshot S0, and by its staged writes. The renewed
// transaction is opened at S1 and then, under the store lock, every carried read
// is checked to still have the version it had at S0. Versions only move forward,
// so nothing the task read changed between S0 and S1: running it on S1 from the
// start would have observed exactly what it did observe. The staged writes are
// re-staged on S1, and the result is compared with the original staging. The
// carried reads stay in the renewed transaction's read set, so its commit
// validates the whole task against the commit point as any commit does. The
// slots the stale lookup read for the first time are not carried: the task has
// used nothing from that lookup, which is repeated on S1.
//
// Keyed map state (store_txn_mapkeys.go) is carried per key: its entries are
// validated like any carried read, and a slot written only by keyed assignments
// is re-staged without a whole read, so commit still rebases it onto the live map.
//
// Renewal is declined unless the only writes staged are property values, and is
// refused when a carried read is stale or a keyed assignment is in flight. Either way the task keeps the
// transaction it had and proceeds exactly as it would have without this file.

const (
	// hotPropertyScore is the score at which reads of a property are checked.
	hotPropertyScore = 4
	// maxHotProperties bounds the published hot set.
	maxHotProperties = 256
	// maxHotCandidates bounds the scored properties.
	maxHotCandidates = 2048
	// hotPropertyDecayEvery is how many scored events pass between halvings of
	// every score, so a property that stops conflicting stops being checked.
	hotPropertyDecayEvery = 4096
)

type hotProperties struct {
	mu     sync.Mutex
	scores map[propertyReadKey]uint32
	events uint32
	// set is the hot keys, replaced wholesale so readers load it lock-free.
	set atomic.Pointer[map[propertyReadKey]struct{}]
	// renewals, refusals and declines count what renewing a transaction at a
	// stale hot read did (HotReadStats).
	renewals atomic.Uint64
	refusals atomic.Uint64
	declines atomic.Uint64
}

// noteHotProperty scores one lost validation on key, or one stale read of it
// found while it was hot.
func (s *Store) noteHotProperty(key propertyReadKey) {
	h := &s.hotProps
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.scores == nil {
		h.scores = make(map[propertyReadKey]uint32)
	}
	if _, scored := h.scores[key]; !scored && len(h.scores) >= maxHotCandidates {
		return
	}
	h.scores[key]++
	h.events++
	decay := h.events >= hotPropertyDecayEvery
	if decay {
		h.events = 0
		for k, score := range h.scores {
			if score /= 2; score == 0 {
				delete(h.scores, k)
			} else {
				h.scores[k] = score
			}
		}
	}
	if decay || h.scores[key] == hotPropertyScore {
		h.publishLocked()
	}
}

func (h *hotProperties) publishLocked() {
	var hot []propertyReadKey
	for key, score := range h.scores {
		if score >= hotPropertyScore {
			hot = append(hot, key)
		}
	}
	slices.SortFunc(hot, func(a, b propertyReadKey) int {
		return cmp.Or(
			cmp.Compare(h.scores[b], h.scores[a]),
			cmp.Compare(a.objID, b.objID),
			cmp.Compare(a.name, b.name),
		)
	})
	if len(hot) > maxHotProperties {
		hot = hot[:maxHotProperties]
	}
	set := make(map[propertyReadKey]struct{}, len(hot))
	for _, key := range hot {
		set[key] = struct{}{}
	}
	h.set.Store(&set)
}

// hotPropertySet returns the hot keys; the map is never written after it is
// published.
func (s *Store) hotPropertySet() map[propertyReadKey]struct{} {
	if p := s.hotProps.set.Load(); p != nil {
		return *p
	}
	return nil
}

// MarkHotProperty makes reads of objID.name hot at once.
func (s *Store) MarkHotProperty(objID types.ObjID, name string) {
	key := propertyReadKey{objID: objID, name: propertyNameKey(name)}
	for range hotPropertyScore {
		s.noteHotProperty(key)
	}
}

// HotReadStats reports renewals made at a stale hot read, renewals refused
// because a carried read was stale too, and renewals declined because the
// transaction had staged something other than property values.
func (s *Store) HotReadStats() (renewed, refused, declined uint64) {
	return s.hotProps.renewals.Load(), s.hotProps.refusals.Load(), s.hotProps.declines.Load()
}

// FindPropertyRenewing is FindProperty for a caller that can replace its
// transaction. It returns the transaction to use from here on: tx itself, or a
// renewed one (tx is then released) when this lookup read a hot property at a
// superseded version and tx could be moved to the current clock.
func (tx *StoreTxn) FindPropertyRenewing(objID types.ObjID, name string) (PropertyView, types.ErrorCode, *StoreTxn) {
	return tx.findPropertyRenewing(objID, nil, name, 0)
}

// FindLivePropertyRenewing is ObjectExists(objID) and then, when objID exists,
// FindPropertyRenewing(objID, name), with one fetch of objID for both. A
// missing or recycled objID returns ObjectExists's code and tx.
func (tx *StoreTxn) FindLivePropertyRenewing(objID types.ObjID, name string) (PropertyView, types.ErrorCode, *StoreTxn) {
	return tx.FindLivePropertyAtRenewing(objID, name, 0)
}

// FindLivePropertyAtRenewing keeps the ordinary hot-read renewal path while
// looking up the current transaction's memo at a static VM read site.
func (tx *StoreTxn) FindLivePropertyAtRenewing(objID types.ObjID, name string, site int) (PropertyView, types.ErrorCode, *StoreTxn) {
	obj, ec := tx.existingObject(objID)
	if ec != types.E_NONE {
		return PropertyView{}, ec, tx
	}
	return tx.findPropertyRenewing(objID, obj, name, site)
}

// findPropertyRenewing is FindPropertyRenewing given root, tx's view of objID,
// or nil to fetch it.
func (tx *StoreTxn) findPropertyRenewing(objID types.ObjID, root *Object, name string, site int) (PropertyView, types.ErrorCode, *StoreTxn) {
	if tx.readOnlyMode || tx.direct || len(tx.store.hotPropertySet()) == 0 {
		prop, actualName, errCode := tx.resolvePropertyFromAt(objID, root, name, false, site)
		if errCode != types.E_NONE {
			return PropertyView{}, errCode, tx
		}
		return prop.View(actualName), types.E_NONE, tx
	}
	if tx.meta != nil {
		tx.meta.newReads = tx.meta.newReads[:0]
	}
	tx.trackNewReads = true
	prop, actualName, errCode := tx.resolvePropertyFromAt(objID, root, name, false, site)
	tx.trackNewReads = false
	var newReads []propertyReadKey
	if tx.meta != nil {
		newReads = tx.meta.newReads
	}
	if next := tx.renewAtStaleHotRead(); next != nil {
		tx = next
		// root is the old transaction's view; the renewed one fetches its own.
		prop, actualName, errCode = tx.findProperty(objID, name)
	}
	if tx.diag != nil && len(newReads) > 0 {
		// The renewed transaction read the same slots again at its clock.
		tx.diag.noteHotReads(newReads, tx.store.hotPropertySet())
	}
	if errCode != types.E_NONE {
		return PropertyView{}, errCode, tx
	}
	return prop.View(actualName), types.E_NONE, tx
}

// renewAtStaleHotRead renews tx when one of the slots in tx.meta.newReads is hot and
// was read at a version that is no longer live. It returns nil, leaving tx as
// it was, when there is no such slot or tx cannot be renewed.
func (tx *StoreTxn) renewAtStaleHotRead() *StoreTxn {
	if tx.meta == nil || len(tx.meta.newReads) == 0 {
		return nil
	}
	newReads := tx.meta.newReads
	s := tx.store
	// hot is never written after it is published and newReads is this
	// transaction's, so finding no hot key needs no store lock.
	hot := s.hotPropertySet()
	if !slices.ContainsFunc(newReads, func(key propertyReadKey) bool {
		_, isHot := hot[key]
		return isHot
	}) {
		return nil
	}
	stale := false
	var staleKey propertyReadKey
	shard := ptrShard(tx)
	s.mu.RLockShard(shard)
	for _, key := range newReads {
		if _, isHot := hot[key]; !isHot {
			continue
		}
		live := s.liveObjectLocked(key.objID)
		if !validLiveObject(live) {
			continue
		}
		if _, prop, ok := live.properties.find(key.name); ok && prop.version != tx.propertyReads.value(key) {
			stale, staleKey = true, key
			break
		}
	}
	s.mu.RUnlockShard(shard)
	if !stale {
		return nil
	}
	for _, key := range newReads {
		if _, isHot := hot[key]; isHot {
			s.noteHotProperty(key)
		}
	}
	if !tx.onlyPropertyValuesStaged() {
		s.hotProps.declines.Add(1)
		if tx.diag != nil {
			s.noteHotReadOutcome(staleKey, hotReadDeclined)
		}
		debugHotRead("declined", staleKey)
		return nil
	}
	next := tx.renewAtCurrentClock(newReads)
	if next == nil {
		s.hotProps.refusals.Add(1)
		if tx.diag != nil {
			s.noteHotReadOutcome(staleKey, hotReadRefused)
		}
		debugHotRead("refused", staleKey)
		return nil
	}
	s.hotProps.renewals.Add(1)
	if tx.diag != nil {
		s.noteHotReadOutcome(staleKey, hotReadRenewed)
	}
	if next.diag != nil {
		for _, key := range newReads {
			if _, isHot := hot[key]; isHot {
				next.diag.noteRenewed(key)
			}
		}
	}
	isolationprobe.Note("hot_renewal")
	debugHotRead("renewed", staleKey)
	return next
}

func debugHotRead(outcome string, key propertyReadKey) {
	if debugValidation {
		slog.Warn("DEBUG-HOTREAD", slog.String("outcome", outcome),
			slog.Int64("obj", int64(key.objID)), slog.String("name", key.name))
	}
}

// onlyPropertyValuesStaged reports whether tx is an ordinary optimistic
// transaction that has staged nothing but property values, on objects or WAIFs.
func (tx *StoreTxn) onlyPropertyValuesStaged() bool {
	return !tx.direct && !tx.gateExempt && !tx.liveMutated && !tx.validationFail &&
		tx.terminalErr == types.E_NONE && !tx.privateVerbShape &&
		!tx.taskWrites.have && tx.taskStates == nil && tx.recycled == nil && (tx.staged == nil || !tx.staged.hasObjectWrites())
}

// renewAtCurrentClock returns a transaction at the current clock that carries
// tx's reads, other than the property slots in drop, and tx's staged property
// values. tx is released. It returns nil, leaving tx as it was, when a carried
// read is no longer current or the staging does not come out the same.
func (tx *StoreTxn) renewAtCurrentClock(drop []propertyReadKey) *StoreTxn {
	if tx.hasRecycledReads() {
		return nil
	}
	for _, st := range tx.mapKeys {
		if st.hasPendingBase || st.pending != nil || st.hasDelta {
			// The writeback of a keyed assignment in flight would find a slot that
			// no longer holds its base and stage a whole write built on the old map.
			return nil
		}
	}
	s := tx.store
	next := tx.BeginSliceRenewal()
	// A shape notification since the old snapshot calls for checking the
	// paths on the new snapshot. next.validateReads checks later changes.
	var verbMemoStale, propMemoStale bool
	if tx.usedVerbMemo && s.dispatch.shapeChangeTS.Load() > tx.readTS {
		_, verbMemoStale = tx.changedVerbMemo(next.object)
	}
	if tx.usedPropMemo && s.props.shapeChangeTS.Load() > tx.readTS {
		_, propMemoStale = tx.changedPropMemo(next.object)
	}
	// max_object() and the like answer from the watermarks without a read mark.
	memoGuardBypassed := verbMemoStale && isolationprobe.Fault("hot-memo-guard")
	if (verbMemoStale && !memoGuardBypassed) || propMemoStale ||
		(tx.readPlayers && s.playersChangeTS.Load() > max(tx.readTS, tx.playersReadThroughVal())) ||
		next.maxObjID != tx.maxObjID || next.highWaterID != tx.highWaterID {
		next.Release()
		return nil
	}
	next.carriedReads = true
	next.scalarReads.carry(&tx.scalarReads)
	next.existenceReads.carry(&tx.existenceReads)
	next.readPlayers = tx.readPlayers
	next.relationshipReads.carry(&tx.relationshipReads)
	next.parentsReads.carry(&tx.parentsReads)
	next.locationReads.carry(&tx.locationReads)
	next.childrenReads.carry(&tx.childrenReads)
	next.propertyReads.carry(&tx.propertyReads)
	for _, key := range drop {
		next.propertyReads.remove(key)
	}
	next.accessReads.carry(&tx.accessReads)
	next.propertyScans.carry(&tx.propertyScans)
	next.propertyShapeScans.carry(&tx.propertyShapeScans)
	next.verbReads.carry(&tx.verbReads)
	next.verbScans.carry(&tx.verbScans)
	next.taskReads = tx.taskReads.clone()
	next.externalRead = tx.externalRead
	if tx.externalRead && tx.meta != nil {
		next.ensureMeta().externalEpoch = tx.meta.externalEpoch
	}
	// The carried reads were made on tx's snapshot; keep the earlier hold clock.
	if tx.overlapsHold {
		txHold := tx.holdClockVal()
		if !next.overlapsHold || txHold < next.holdClockVal() {
			if txHold != 0 || next.meta != nil {
				next.ensureMeta().holdClock = txHold
			}
		}
		next.overlapsHold = true
	}
	next.usedVerbMemo = tx.usedVerbMemo
	next.verbMemoDisabled = tx.verbMemoDisabled
	if tx.usedVerbMemo && tx.meta != nil {
		next.ensureMeta().verbMemoHits = slices.Clone(tx.meta.verbMemoHits)
		next.meta.verbMemoSeen = maps.Clone(tx.meta.verbMemoSeen)
	}
	next.usedPropMemo = tx.usedPropMemo
	next.slotSources = tx.slotSources
	next.propMemoDisabled = tx.propMemoDisabled
	if tx.meta != nil && len(tx.meta.propMemoHits) > 0 {
		m := next.ensureMeta()
		m.propMemoHits = append(m.firstPropMemoHit[:0], tx.meta.propMemoHits...)
	}
	if tx.diag != nil && next.diag != nil {
		// The slots in drop are read again at the new clock.
		tx.diag.carryOrigin(next.diag)
		next.diag.point = tx.diag.point
		next.diag.renewed = maps.Clone(tx.diag.renewed)
		next.diag.degraded = maps.Clone(tx.diag.degraded)
		next.diag.readSites, next.diag.readValues = maps.Clone(tx.diag.readSites), maps.Clone(tx.diag.readValues)
		for _, key := range drop {
			delete(next.diag.readSites, key)
			delete(next.diag.readValues, key)
		}
		// Hot slots carry; a detection does not, since next's reads are current.
		next.diag.hotReads = slices.Clone(tx.diag.hotReads)
	}
	// Carry the exact fields and staged values. A projection cannot span
	// a renewal, so validate that full override at the new clock too.
	if len(tx.waifs) > 0 {
		next.waifs = make(map[types.WaifIdentity]*waifTxnImage, len(tx.waifs))
		for id, image := range tx.waifs {
			next.waifs[id] = &waifTxnImage{
				fields: maps.Clone(image.fields), whole: image.whole, readAll: image.readAll, readRefs: image.readRefs,
				hasQuotaCeiling: image.hasQuotaCeiling, quotaCeiling: image.quotaCeiling, quotaOverflow: image.quotaOverflow,
				value: image.value, base: image.base, staged: maps.Clone(image.staged), layout: image.layout, invalidClass: image.invalidClass,
			}
			for name := range image.projection {
				next.waifs[id].observe(name)
			}
		}
	}
	// Keyed dependencies and writes are carried per key; validateReads checks the
	// carried entries at the new clock.
	for rkey, st := range tx.mapKeys {
		c := *st
		c.reads, c.written = slices.Clone(st.reads), slices.Clone(st.written)
		c.ops = slices.Clone(st.ops)
		if isolationprobe.Fault("hot-map-carry") {
			c.reads = nil // omit the observations made before the hot renewal
		}
		// next sees the slot as it is at the new clock (its keyed writes are
		// rebased onto it by restagePropertyValue), so an entry read from here on
		// is told from the snapshot's by that map. The version stays: a degrade
		// then records a whole read at the original. A keyed fetch whose entry is
		// not reported yet holds the old map, so the slot must not have moved.
		if obj := next.object(rkey.objID); validLiveObject(obj) {
			if _, prop, ok := obj.properties.find(rkey.name); ok {
				if prop.value.Type() != c.baseline.Type() || c.pendingReads > 0 && !types.SameMapValue(prop.value, c.baseline) {
					next.Release()
					return nil
				}
				c.baseline = prop.value
			}
		}
		lazySet(&next.mapKeys, rkey, &c)
	}
	if next.validateReads() != types.E_NONE {
		var conflicts []ReadConflict
		if next.meta != nil {
			conflicts = next.meta.conflicts
		}
		s.noteRefusedRenewal(conflicts)
		next.Release()
		return nil
	}
	// A renewal can enter an exclusive hold after the original lookup.
	// Expand its validated memo hits into the same exact marks that a
	// lookup starting inside the hold would have recorded.
	if next.overlapsHold && (next.usedVerbMemo || next.usedPropMemo) {
		next.beforeFirstOwn()
	}
	for key, write := range tx.propertyWrites {
		if !next.restagePropertyValue(key, write) {
			next.Release()
			return nil
		}
	}
	if !next.sameStagedPropertyValues(tx.propertyWrites) {
		next.Release()
		return nil
	}
	next.commitControl = tx.commitControl
	if tx.meta != nil {
		if tx.meta.gateWait != nil {
			next.ensureMeta().gateWait = tx.meta.gateWait
		}
		if tx.meta.commitContext != nil {
			next.ensureMeta().commitContext = tx.meta.commitContext
		}
		if tx.meta.conflictLabel.Obj != types.ObjNothing || tx.meta.conflictLabel.Verb != "" {
			next.ensureMeta().conflictLabel = tx.meta.conflictLabel
		}
		if len(tx.waifs) > 0 {
			// An internal renewal keeps the same attempt, including first
			// measurements of collection aliases. Its WAIF reads and writes
			// have already carried through validation above.
			next.ensureMeta().valueSizes = tx.meta.valueSizes
			tx.meta.valueSizes = types.ValueSizer{}
		}
	}
	if tx.diag != nil && next.diag != nil {
		// Re-staging recorded the current site; the sites the writes were
		// staged at are tx's.
		for key, site := range tx.diag.writeSites {
			lazySet(&next.diag.writeSites, key, site)
		}
	}
	if memoGuardBypassed {
		// The fault let through a renewal the guard would have refused.
		isolationprobe.Fired("hot-memo-guard")
	}
	tx.Release()
	return next
}

// restagePropertyValue stages write on tx as it was staged on the transaction
// being renewed. A slot written only through keyed assignments is staged as
// SetPropertyMapKey stages it, with no whole read, so commit still rebases its
// entries onto the live map; its written entries are set on tx's map, so the
// entries other commits changed read as they are at tx's clock. Every other
// write is SetPropertyValue.
func (tx *StoreTxn) restagePropertyValue(key propertyWriteKey, write *propertyWrite) bool {
	rkey := propertyReadKey(key)
	_, whole := tx.propertyReads.get(rkey)
	st := tx.mapKeys[rkey]
	if _, overwritten := tx.accessReads.get(rkey); overwritten && st == nil && !whole {
		_, outcome, _, _ := tx.WriteLocalProperty(key.objID, write.name, write.prop.value, func(PropertyView) error { return nil })
		return outcome == LocalWriteDone
	}
	if st == nil || len(st.written) == 0 || whole {
		return tx.SetPropertyValue(key.objID, write.name, write.prop.value) == types.E_NONE
	}
	obj := tx.mutableFacets(key.objID, facetProperties)
	if !validLiveObject(obj) {
		return false
	}
	actualName, prop, ok := obj.properties.find(write.name)
	if !ok || prop.value.Type() != types.TYPE_MAP {
		return false
	}
	before := prop
	value := write.prop.value
	if !types.SameMapValue(prop.value, write.orig.value) {
		value = prop.value
		for _, k := range st.written {
			if v, present := write.prop.value.MapGet(k); present {
				value = value.MapSet(k, v)
			}
		}
	}
	prop.value = value
	obj.properties.put(actualName, prop)
	tx.stagePropertyValueKey(key.objID, actualName, key.name, prop, value, before, true)
	return true
}

// sameStagedPropertyValues reports whether re-staging on tx produced the writes
// it started from. A write staged by anything but SetPropertyValue (an owner or
// permission change) does not come back the same, which refuses the renewal. A
// slot written only through keyed assignments is the same when its written
// entries are.
func (tx *StoreTxn) sameStagedPropertyValues(want map[propertyWriteKey]*propertyWrite) bool {
	got := tx.propertyWrites
	if len(want) != len(got) {
		return false
	}
	for key, w := range want {
		g, ok := got[key]
		if !ok || g.name != w.name || !tx.sameStagedValue(key, w.prop.value, g.prop.value) ||
			g.prop.owner != w.prop.owner || g.prop.perms != w.prop.perms ||
			g.prop.clear != w.prop.clear || g.prop.defined != w.prop.defined ||
			g.hasOrig != w.hasOrig {
			return false
		}
	}
	return true
}

// sameStagedValue compares the values two stagings of key wrote: whole, or at
// the written entries of a slot written only through keyed assignments.
func (tx *StoreTxn) sameStagedValue(key propertyWriteKey, want, got types.Value) bool {
	if want.Identical(got) {
		return true
	}
	rkey := propertyReadKey(key)
	st := tx.mapKeys[rkey]
	if _, whole := tx.propertyReads.get(rkey); whole || st == nil || len(st.written) == 0 {
		return false
	}
	for _, k := range st.written {
		w, wPresent := want.MapGet(k)
		g, gPresent := got.MapGet(k)
		if wPresent != gPresent || (wPresent && !w.Identical(g)) {
			return false
		}
	}
	return true
}
