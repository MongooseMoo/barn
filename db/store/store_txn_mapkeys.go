package store

import (
	"slices"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// Keyed access to a map-valued property. A task that reads obj.prop[k] depends
// on the entry at k, not on the whole map, and a task that runs obj.prop[k] = v
// changes only that entry. Recording those dependencies per key lets two
// transactions that touch different keys of one shared map both commit: the
// reader validates the entries it read, and the writer's entries are applied to
// the map as it is at commit.
//
// Only accesses that the VM can see never let the map escape use this: a property
// read followed directly by an index, and an indexed assignment to a property.
// Every other read of the property is a whole read, recorded as before. A slot is
// eligible only when it holds a map directly on a numbered object (not clear,
// not inherited).

// mapKeyRead is one entry a transaction observed: the value at key, or that key
// was absent.
type mapKeyRead struct {
	presenceOnly, caseSensitive bool
	key                         types.Value
	value                       types.Value
	present                     bool
}

// mapKeyState is what a transaction depends on and changed in one map-valued
// slot through keyed access.
type mapKeyState struct {
	// owner, perms and version are the slot as the transaction first saw it. The
	// permission checks depended on owner and perms, so a change to them conflicts;
	// version is what a whole read records if this state degrades.
	owner    types.ObjID
	perms    PropertyPerms
	defined  bool
	version  uint64
	name     string // original-case name
	reads    []mapKeyRead
	written  []types.Value
	ops      []projection
	pending  *projection
	hasDelta bool
	// baseline is the immutable map at the first eligible fetch, before any
	// keyed writes. It distinguishes snapshot entries from our own entries in
	// a captured map even when evaluating its index changes the slot again.
	baseline types.Value
	// pendingBase is the map a keyed-write base fetch returned and its
	// writeback has not consumed yet.
	pendingBase    types.Value
	hasPendingBase bool
	// pendingReads counts keyed read fetches whose entry has not been reported
	// yet: the VM holds each fetched map while it evaluates the index, which may
	// renew the transaction or cross the effect boundary. Until the entry is
	// reported, baseline must stay the map those fetches returned, or the entry
	// cannot be told from an own write. A fetch whose index raises an error
	// never reports; the count then only keeps this slot conservative.
	pendingReads int
	// sizeLimit is the smallest positive map-size limit a keyed write here
	// was checked against: a map of that many bytes or more is E_QUOTA. The
	// map built at commit is held to it. Zero means none.
	sizeLimit int
}

// nestedInto reports whether the transaction wrote inside the entry at key.
// Such a write keeps the siblings other transactions put there, so the entry as
// this transaction sees it is only partly its own.
func (st *mapKeyState) nestedInto(key types.Value) bool {
	for i := range st.ops {
		if op := &st.ops[i]; op.plan.Kind == slotop.NestedSet && types.MapKeysEqual(op.arg, key) {
			return true
		}
	}
	return false
}

func (st *mapKeyState) wrote(key types.Value) bool {
	for _, k := range st.written {
		if types.MapKeysEqual(k, key) {
			return true
		}
	}
	return false
}

// keyedSlot returns the transaction's view of objID.name when keyed access may
// track it: a map held directly by a numbered object, with no whole read of the
// slot recorded yet. A staged non-keyed write disqualifies the slot too: the
// transaction then reads its own value and depends on nothing more. Staged entry
// edits do not: observe tells an entry this transaction set or deleted from one
// the snapshot held.
func (tx *StoreTxn) keyedSlot(objID types.ObjID, name string, forWrite bool) (string, Property, bool) {
	if tx == nil || tx.readOnlyMode || tx.direct || tx.store == nil || tx.liveMutated {
		return "", Property{}, false
	}
	obj := tx.object(objID)
	if !validLiveObject(obj) || obj.anonymous {
		return "", Property{}, false
	}
	actualName, prop, ok := obj.properties.find(name)
	if !ok || prop.clear || prop.value.Type() != types.TYPE_MAP {
		return "", Property{}, false
	}
	rkey := propertyReadKey{objID: objID, name: actualName}
	if _, whole := tx.propertyReads.get(rkey); whole {
		return "", Property{}, false
	}
	// A slot this transaction defined, or on an object it created, is its own:
	// reading it depends on nothing in the live store.
	if st := tx.staged; st != nil {
		if _, defined := st.propertyDefines[propertyWriteKey(rkey)]; defined || st.createdObjects[objID] != nil {
			return "", Property{}, false
		}
	}
	st := tx.mapKeys[rkey]
	if st != nil && (st.pending != nil || st.hasDelta && forWrite && len(st.ops) >= maxProjectionOps) {
		return "", Property{}, false
	}
	if _, staged := tx.propertyWrites[propertyWriteKey(rkey)]; staged && (st == nil || !st.hasDelta && len(st.written) == 0) {
		return "", Property{}, false
	}
	return actualName, prop, true
}

func (tx *StoreTxn) mapKeyStateFor(objID types.ObjID, actualName string, prop Property) *mapKeyState {
	rkey := propertyReadKey{objID: objID, name: propertyNameKey(actualName)}
	st := tx.mapKeys[rkey]
	if st == nil {
		st = &mapKeyState{owner: prop.owner, perms: prop.perms, defined: prop.defined, version: prop.version, name: actualName, baseline: prop.value}
		lazySet(&tx.mapKeys, rkey, st)
		if tx.diag != nil {
			tx.diag.noteRead(rkey, nil)
		}
	}
	return st
}

// MapPropertyForKey resolves objID.name for a keyed read (forWrite false) or the
// base fetch of a keyed assignment (forWrite true). When the slot is eligible it
// records no whole read and reports keyed; the caller must then report the key
// it reads through ObserveMapKey, or write back through SetPropertyMapKey.
// Otherwise it is FindProperty and keyed is false.
func (tx *StoreTxn) MapPropertyForKey(objID types.ObjID, name string, forWrite bool) (PropertyView, bool, types.ErrorCode) {
	return tx.MapPropertyForKeyAt(objID, name, forWrite, 0)
}

// MapPropertyForKeyAt uses the operand's memo for whole-slot fallbacks.
// Eligible keyed slots always capture the current base before evaluation.
func (tx *StoreTxn) MapPropertyForKeyAt(objID types.ObjID, name string, forWrite bool, site int) (PropertyView, bool, types.ErrorCode) {
	actualName, prop, ok := tx.keyedSlot(objID, name, forWrite)
	if !ok {
		p, key, ec := tx.resolvePropertyFromAt(objID, nil, name, false, site)
		if ec != types.E_NONE {
			return PropertyView{}, false, ec
		}
		return p.View(key), false, ec
	}
	st := tx.mapKeyStateFor(objID, actualName, prop)
	if forWrite {
		st.pendingBase, st.hasPendingBase = prop.value, true
	} else {
		st.pendingReads++
	}
	return prop.View(actualName), true, types.E_NONE
}

// ObserveMapKey records the entry at key in the map a keyed fetch returned.
// The captured map precedes index evaluation, which may itself write the slot.
// Only an entry differing from the original snapshot is our own value and adds
// no dependency; the current written keys cannot classify an earlier capture.
func (tx *StoreTxn) ObserveMapKey(objID types.ObjID, name string, captured, key types.Value) {
	if tx == nil {
		return
	}
	st := tx.mapKeys[propertyReadKey{objID: objID, name: propertyNameKey(name)}]
	if st == nil {
		return
	}
	if st.pendingReads > 0 {
		st.pendingReads--
	}
	st.observe(captured, key)
}

// observe records the entry at key in captured, a map fetched while baseline
// was the slot's original value.
func (st *mapKeyState) observe(captured, key types.Value) {
	if isolationprobe.Fault("map-key-capture") && st.wrote(key) {
		return // restore the pre-fix classification after index side effects
	}
	if st.nestedInto(key) {
		// The replay of our own writes on an unchanged original entry yields
		// what captured holds, so the original is the dependency.
		captured = st.baseline
	}
	for _, r := range st.reads {
		if !r.presenceOnly && types.MapKeysEqual(r.key, key) {
			return // the first observation is the dependency
		}
	}
	value, present := captured.MapGet(key)
	if captured != st.baseline {
		original, originallyPresent := st.baseline.MapGet(key)
		if present != originallyPresent || (present && !value.Identical(original)) {
			return
		}
	}
	st.reads = append(st.reads, mapKeyRead{key: key, value: value, present: present})
}

// ObserveMapPresence records only what maphaskey returned. A subsequent
// subscript on this key must still add an exact value dependency.
func (tx *StoreTxn) ObserveMapPresence(id types.ObjID, name string, captured, key types.Value) {
	if tx == nil {
		return
	}
	st := tx.mapKeys[propertyReadKey{objID: id, name: propertyNameKey(name)}]
	if st == nil {
		return
	}
	if st.pendingReads > 0 {
		st.pendingReads--
	}
	st.observePresence(captured, key, false)
}

func (st *mapKeyState) observePresence(m, key types.Value, sensitive bool) {
	_, present := m.GetWithCase(key, sensitive)
	if _, old := st.baseline.GetWithCase(key, sensitive); old != present {
		return
	}
	for _, r := range st.reads {
		if r.presenceOnly && r.caseSensitive == sensitive && r.key.Identical(key) {
			return
		}
	}
	st.reads = append(st.reads, mapKeyRead{key: key, present: present, presenceOnly: true, caseSensitive: sensitive})
}

// ReadMapKeyedSlotWhole turns the keyed dependency on objID.name, if any, into
// a whole read at the version the transaction first saw: a keyed fetch whose
// map then reached more than one entry's worth of code depends on all of it.
func (tx *StoreTxn) ReadMapKeyedSlotWhole(objID types.ObjID, name string) {
	if tx == nil {
		return
	}
	rkey := propertyReadKey{objID: objID, name: propertyNameKey(name)}
	if st := tx.mapKeys[rkey]; st != nil {
		tx.degradeMapKey(rkey, st, DegradeMaphaskey)
	}
}

// pendingKeyedBase returns the slot state when the keyed base fetched for an
// assignment is still the transaction's view of objID.name, so the map the
// assignment built differs from that view only at its key.
func (tx *StoreTxn) pendingKeyedBase(objID types.ObjID, name string) (string, Property, *mapKeyState, bool) {
	actualName, prop, ok := tx.keyedSlot(objID, name, true)
	if !ok {
		return "", Property{}, nil, false
	}
	st := tx.mapKeys[propertyReadKey{objID: objID, name: propertyNameKey(actualName)}]
	if st == nil || !st.hasPendingBase || !types.SameMapValue(st.pendingBase, prop.value) {
		if st != nil {
			st.hasPendingBase = false
		}
		return "", Property{}, nil, false
	}
	return actualName, prop, st, true
}

// KeyedWritebackView returns the slot an assignment's writeback will stage
// keyed, for its permission check, or false when the writeback is an ordinary
// property assignment. It records no read.
func (tx *StoreTxn) KeyedWritebackView(objID types.ObjID, name string) (PropertyView, bool) {
	actualName, prop, _, ok := tx.pendingKeyedBase(objID, name)
	if !ok {
		return PropertyView{}, false
	}
	return prop.View(actualName), true
}

// SetPropertyMapKey is the writeback of objID.name[key] = ...: next is the map the
// assignment built from the base MapPropertyForKey returned, already checked
// against sizeLimit (zero for none). It stays keyed when that base is still the
// transaction's view of the slot. Otherwise (the base was not keyed, was
// consumed, or the assignment's own evaluation changed the slot) it is an
// ordinary SetPropertyValue, which records a whole read.
func (tx *StoreTxn) SetPropertyMapKey(objID types.ObjID, name string, key, next types.Value, sizeLimit int) types.ErrorCode {
	tx.clearLastPropWrite()
	if objID >= AnonymousIdentityBase {
		// As SetPropertyValue: a value written into an anonymous object escapes.
		tx.store.MarkFinalizersEscaped(key)
		tx.store.MarkFinalizersEscaped(next)
	}
	actualName, prop, st, ok := tx.pendingKeyedBase(objID, name)
	if !ok || next.Type() != types.TYPE_MAP {
		return tx.SetPropertyValue(objID, name, next)
	}
	st.hasPendingBase = false
	if sizeLimit > 0 && (st.sizeLimit == 0 || sizeLimit < st.sizeLimit) {
		st.sizeLimit = sizeLimit
	}
	value, _ := next.MapGet(key)
	if current, present := prop.value.MapGet(key); present && current.Identical(value) && !st.wrote(key) {
		// Same-value elision, per key: the entry already holds value, so the
		// write is dropped and the transaction depends on that entry instead.
		st.observe(prop.value, key)
		if tx.store != nil {
			tx.store.propertyWriteElisions.Add(1)
		}
		return types.E_NONE
	}
	if st.hasDelta {
		// Keep assignments after a deletion in program order. Preserve
		// the keyed setter's first-refused quota convention.
		if sizeLimit == 1 {
			return tx.SetPropertyValue(objID, name, next)
		}
		st.appendKey(key, value, sizeLimit)
	}
	obj := tx.mutableFacets(objID, facetProperties)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	before := prop
	prop.value = next
	obj.properties.put(actualName, prop)
	if !st.hasDelta && !st.wrote(key) {
		st.written = append(st.written, key)
	}
	if tx.stagePropertyValueKey(objID, actualName, actualName, prop, next, before, true) == nil {
		if st.hasDelta {
			if !st.cancelEntryEdits() {
				tx.degradeMapKey(propertyReadKey{objID: objID, name: actualName}, st, DegradeProjection)
			}
			return types.E_NONE
		}
		// The keyed writes net to the slot's original value and stagePropertyValue
		// dropped them. Their outcome depends on those entries now.
		for _, k := range st.written {
			v, present := next.MapGet(k)
			st.reads = append(st.reads, mapKeyRead{key: k, value: v, present: present})
		}
		st.written = nil
	}
	return types.E_NONE
}

var keyedAssignment = slotop.Plan{Kind: slotop.AliasSet}

func (st *mapKeyState) appendKey(key, value types.Value, firstRefused int) {
	st.ops = append(st.ops, projection{plan: &keyedAssignment, arg: key, value: value, limit: firstRefused - 1})
}

// Promote the existing keyed patch only when a following delete needs
// ordered replay. Plain index assignments keep their compact write set.
func (st *mapKeyState) promoteKeys(current types.Value) bool {
	if len(st.written) == 0 || len(st.ops)+len(st.written) >= maxProjectionOps || st.sizeLimit == 1 {
		return false
	}
	for _, k := range st.written {
		v, _ := current.MapGet(k)
		st.appendKey(k, v, st.sizeLimit)
	}
	st.written = nil
	st.hasDelta = true
	return true
}

// degradeMapKeysVia turns every keyed dependency into a whole read of its slot at
// the version the transaction first saw. A path that cannot validate per key or
// apply entries to the live map (live mutation, flush, rename) then behaves
// exactly as it does for any property read; via names that path for the census.
func (tx *StoreTxn) degradeMapKeysVia(via DegradePath) {
	for rkey, st := range tx.mapKeys {
		tx.degradeMapKey(rkey, st, via)
	}
	tx.mapKeys = nil
}

// degradeMapKey turns the keyed dependency on one slot into a whole read, made
// by path via.
func (tx *StoreTxn) degradeMapKey(rkey propertyReadKey, st *mapKeyState, via DegradePath) {
	if _, whole := tx.propertyReads.get(rkey); !whole {
		tx.propertyReads.set(rkey, st.version)
		if tx.diag != nil {
			// The whole read is at st.version, whose value is the baseline.
			tx.diag.noteRead(rkey, &Property{value: st.baseline})
			tx.diag.noteDegraded(rkey, via)
		}
	}
	delete(tx.mapKeys, rkey)
}

// boundaryMapKeys runs at the irreversible-effect boundary before validation and
// returns the keyed reads the renewed transaction carries. The boundary itself
// validates per key and rebases keyed writes as any commit does. A keyed
// assignment whose base was fetched and not yet written back was built on the
// map as it is now; kept keyed, its writeback after the boundary would put that
// base over entries other commits changed, so its slot degrades to a whole read
// here. A carried read of an entry this transaction wrote takes the value the
// boundary is about to publish; every other carried read keeps the value the
// boundary validates against the live map. A keyed read whose entry is not yet
// reported holds the map as the snapshot had it, so its slot degrades too: the
// boundary then validates that map whole, and the whole read stays after it.
func (tx *StoreTxn) boundaryMapKeys() map[propertyReadKey]*mapKeyState {
	var carried map[propertyReadKey]*mapKeyState
	for rkey, st := range tx.mapKeys {
		if st.hasPendingBase || st.pendingReads > 0 || st.pending != nil || st.hasDelta || len(st.ops) > 0 && len(st.written) > 0 {
			tx.degradeMapKey(rkey, st, DegradeBoundary)
			continue
		}
		if _, whole := tx.propertyReads.get(rkey); whole {
			continue
		}
		c := &mapKeyState{name: st.name, baseline: st.baseline, reads: slices.Clone(st.reads), ops: slices.Clone(st.ops)}
		if w, staged := tx.propertyWrites[propertyWriteKey(rkey)]; staged {
			for i, r := range c.reads {
				if st.wrote(r.key) {
					c.reads[i].value, c.reads[i].present = w.prop.value.GetWithCase(r.key, r.caseSensitive)
				}
			}
		}
		lazySet(&carried, rkey, c)
	}
	return carried
}

// carryBoundaryMapKeys installs on the renewed transaction tx the keyed reads
// boundaryMapKeys returned, at tx's view of each slot: the map the boundary
// published. That view is the baseline later keyed reads are told apart from
// and the version a degrade records. A slot that no longer holds a map is read
// whole at its current version; a slot that is gone drops out.
func (tx *StoreTxn) carryBoundaryMapKeys(carried map[propertyReadKey]*mapKeyState) {
	for rkey, c := range carried {
		obj := tx.object(rkey.objID)
		if !validLiveObject(obj) {
			continue
		}
		_, prop, ok := obj.properties.find(rkey.name)
		if !ok {
			continue
		}
		if prop.clear || prop.value.Type() != c.baseline.Type() {
			tx.propertyReads.set(rkey, prop.version)
			continue
		}
		c.owner, c.perms, c.version, c.baseline = prop.owner, prop.perms, prop.version, prop.value
		c.defined = prop.defined
		lazySet(&tx.mapKeys, rkey, c)
	}
}

// validateMapKeysLocked checks each keyed slot without a whole read: present, not
// clear, same owner and perms, still a map, and every observed entry unchanged.
func (tx *StoreTxn) validateMapKeysLocked(first *types.ErrorCode) {
	if isolationprobe.Fault("map-key-reads") {
		return
	}
	for rkey, st := range tx.mapKeys {
		if _, whole := tx.propertyReads.get(rkey); whole {
			continue
		}
		c := ReadConflict{Kind: ConflictMapKey, ObjID: rkey.objID, Name: rkey.name, Read: st.version}
		errCode := types.E_INVARG
		live := tx.store.liveObjectLocked(rkey.objID)
		if !validLiveObject(live) {
			c.Missing, errCode = true, types.E_INVIND
			tx.noteConflict(first, errCode, c)
			continue
		}
		_, prop, ok := live.properties.find(rkey.name)
		switch {
		case !ok:
			c.Missing = true
		case prop.clear || prop.value.Type() != st.baseline.Type():
			c.Live = prop.version
		case !isolationprobe.Fault("map-key-metadata") && (prop.owner != st.owner || prop.perms != st.perms || prop.defined != st.defined):
			c.Live = prop.version
		default:
			c.retryPart = changedMapKey(prop.value, st.reads)
			if c.retryPart == nil && tx.projectionsValid(st, prop) {
				continue
			}
			c.Live = prop.version
		}
		if tx.diag != nil {
			tx.diagnoseMapKeyConflictLocked(&c, rkey, st, prop, ok)
		}
		tx.noteConflict(first, errCode, c)
	}
}

func mapEntriesUnchanged(live types.Value, reads []mapKeyRead) bool {
	return changedMapKey(live, reads) == nil
}

func changedMapKey(live types.Value, reads []mapKeyRead) *types.Value {
	for i := range reads {
		r := &reads[i]
		if !r.present && isolationprobe.Fault("map-key-presence") {
			continue
		}
		if r.presenceOnly {
			if _, present := live.GetWithCase(r.key, r.caseSensitive); present != r.present {
				return &r.key
			}
			continue
		}
		v, present := live.MapGet(r.key)
		if present != r.present || (present && !v.Identical(r.value)) {
			return &r.key
		}
	}
	return nil
}

// rebaseMapKeyWritesLocked runs after a successful validation and before
// publication. For each slot written only through keyed assignments, the staged
// value becomes the live map with this transaction's entries set on it, so
// entries other commits changed since the snapshot survive. Validation has
// already established that the live slot is still a map with the same owner and
// perms. A map that would break the size limit its writes were checked against
// loses validation: run again, the assignment raises E_QUOTA where a serial
// execution would.
func (tx *StoreTxn) rebaseMapKeyWritesLocked(writes *writeSet) types.ErrorCode {
	if isolationprobe.Fault("map-key-rebase") {
		return types.E_NONE
	}
	for rkey, st := range tx.mapKeys {
		if len(st.written) == 0 && !st.hasDelta {
			continue
		}
		if _, whole := tx.propertyReads.get(rkey); whole {
			continue
		}
		wkey := propertyWriteKey(rkey)
		w, staged := tx.propertyWrites[wkey]
		if !staged {
			continue
		}
		live := tx.store.liveObjectLocked(rkey.objID)
		_, prop, ok := live.properties.find(rkey.name)
		if !ok || prop.value.Type() != st.baseline.Type() {
			continue // unreachable after validation; publish as staged
		}
		if prop.version == st.version {
			continue // nothing else committed to the slot: the staged map is current
		}
		if st.hasDelta {
			if st.faultSkipReplay() {
				continue
			}
			next, valid := st.replay(prop.value)
			if !valid {
				return types.E_INVARG
			}
			w.prop.value = next
			// Another commit may have added the very same set member.
			// Keep the live slot and its version in the published image.
			if next.Identical(prop.value) {
				obj := writes.get(rkey.objID)
				i := slices.Index(obj.props, wkey)
				obj.props = slices.Delete(obj.props, i, i+1)
				tx.store.propertyWriteElisions.Add(1)
			}
			if tx.diag != nil {
				c := &tx.store.conflicts
				c.mu.Lock()
				c.projection.Rebased++
				c.mu.Unlock()
			}
			continue
		}
		next := prop.value
		for _, k := range st.written {
			if v, present := w.prop.value.MapGet(k); present {
				next = next.MapSet(k, v)
			}
		}
		// The merged map can contain WAIFs from a later snapshot. Retry for
		// a size check in the VM's coherent view instead of combining their
		// latest sizes with this attempt's private property writes here.
		if st.sizeLimit > 0 && (next.MayHoldFinalizable() || types.ValueBytes(next) >= st.sizeLimit) {
			errCode := types.E_NONE
			tx.noteConflict(&errCode, types.E_INVARG, ReadConflict{Kind: ConflictMapKey, ObjID: rkey.objID, Name: rkey.name, Read: st.version, Live: prop.version})
			return errCode
		}
		w.prop.value = next
	}
	return types.E_NONE
}
