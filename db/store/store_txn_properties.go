package store

import (
	"slices"
	"strings"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

type propertyReadKey struct {
	objID types.ObjID
	name  string
}

type propertyWriteKey struct {
	objID types.ObjID
	name  string
}

type propertyWrite struct {
	// name is the original-case property name. The Property value no longer
	// carries its own name (it is stored keyed by name in the object's map),
	// and the propertyWriteKey carries only the lowercased match key, so the
	// original-case name is threaded here for storage/propOrder insertion.
	name string
	prop Property
	// orig is the slot as this txn first saw it before staging any write to
	// it (hasOrig=false when the slot did not exist on this object, i.e. the
	// write creates an override of an inherited property). A later write
	// that restores its value, clear state and metadata is dropped again:
	// e.g. `x = setadd(x, "The"); x = setremove(x, "the")` nets to no change
	// and must not publish a version bump (see SetPropertyValue).
	orig    Property
	hasOrig bool
	// An earlier serialization can only publish a value already staged
	// before the first intervening commit became visible.
	stagedAtSnapshot bool
}

// propertyDefine is a staged property DEFINITION carrying the original-case name
// alongside the property value. Like propertyWrite, it exists because Property no
// longer embeds its own name and the write key is lowercased.
type propertyDefine struct {
	name string
	prop Property
}

// propertyRename is a staged rename of a property its object defines, keyed by
// the new name: from is the name in the published image, to the new name in
// display case.
type propertyRename struct {
	from, to string
}

// propertyDefinesByObject groups staged defines by object in each object's
// property order, so several defines on one object apply in insertion order.
// Only objects that carry a define are walked. A define missing from the view's
// order (renumber replaced the view with the live image) follows the others.
func (tx *StoreTxn) propertyDefinesByObject() map[types.ObjID][]propertyDefine {
	if tx.staged == nil || len(tx.staged.propertyDefines) == 0 {
		return nil
	}
	defines := tx.staged.propertyDefines
	grouped := make(map[types.ObjID][]propertyDefine)
	ordered := 0
	for key := range defines {
		if _, seen := grouped[key.objID]; seen {
			continue
		}
		grouped[key.objID] = nil
		if obj := tx.objects.value(key.objID); obj != nil {
			for _, name := range obj.propOrder {
				// A name can appear in the order more than once (a defined slot
				// removed without its order entry); its define applies once.
				lower := propertyNameKey(name)
				if slices.ContainsFunc(grouped[key.objID], func(d propertyDefine) bool { return propertyNameKey(d.name) == lower }) {
					continue
				}
				if def, ok := defines[propertyWriteKey{objID: key.objID, name: lower}]; ok {
					grouped[key.objID] = append(grouped[key.objID], *def)
					ordered++
				}
			}
		}
	}
	if ordered < len(defines) {
		for key, def := range defines {
			if !slices.ContainsFunc(grouped[key.objID], func(d propertyDefine) bool { return propertyNameKey(d.name) == key.name }) {
				grouped[key.objID] = append(grouped[key.objID], *def)
			}
		}
	}
	return grouped
}

// stagePropertyValue stages value for objID.name. before is the slot as it was
// on the txn's object view immediately before this write (hasBefore=false when
// the write creates a new override slot). The first staging of a key remembers
// before as the write's orig; if the staged value is Identical to a non-clear
// orig the net effect of the txn on that slot is nil and the write is dropped.
func (tx *StoreTxn) stagePropertyValueKey(objID types.ObjID, name, canonicalKey string, prop Property, value types.Value, before Property, hasBefore bool) *propertyWrite {
	prop.value = value
	prop.clear = false
	return tx.stagePropertySlot(propertyWriteKey{objID: objID, name: canonicalKey}, name, prop, before, hasBefore)
}

func samePropertySlot(a, b Property) bool {
	return equalSlot(&a, &b)
}

func equalSlot(a, b *Property) bool {
	return a.owner == b.owner && a.perms == b.perms && a.defined == b.defined &&
		a.clear == b.clear && sameValue(a.value, b.value)
}

func sameValue(a, b types.Value) bool {
	if b.IsInt() {
		return a.IsInt() && a.Int() == b.Int()
	}
	return a.Identical(b)
}

func (tx *StoreTxn) stagePropertySlot(key propertyWriteKey, name string, prop, before Property, hasBefore bool) *propertyWrite {
	if st := tx.staged; st != nil {
		if def, stagedDefine := st.propertyDefines[key]; stagedDefine {
			def.prop = prop
			return nil
		}
	}
	if existing := tx.propertyWrites[key]; existing != nil {
		if existing.hasOrig && samePropertySlot(existing.orig, prop) {
			// Net no-op for this slot: nothing to publish, and the result now
			// depends on orig.
			tx.markRestored(key, existing.orig)
			delete(tx.propertyWrites, key)
			tx.clearLastPropWrite()
			if tx.store != nil {
				tx.store.propertyWriteElisions.Add(1)
			}
			return nil
		}
		existing.name = name
		existing.prop = prop
		existing.stagedAtSnapshot = tx.store != nil && tx.store.clock.Load() == tx.readTS
		if tx.diag != nil {
			tx.diag.noteWrite(key)
		}
		return existing
	}
	if hasBefore && samePropertySlot(before, prop) {
		if tx.store != nil {
			tx.store.propertyWriteElisions.Add(1)
		}
		return nil
	}
	pw := &propertyWrite{
		name:             name,
		prop:             prop,
		orig:             before,
		hasOrig:          hasBefore,
		stagedAtSnapshot: tx.store != nil && tx.store.clock.Load() == tx.readTS,
	}
	lazySet(&tx.propertyWrites, key, pw)
	if tx.diag != nil {
		tx.diag.noteWrite(key)
	}
	return pw
}

func (tx *StoreTxn) FindProperty(objID types.ObjID, name string) (PropertyView, types.ErrorCode) {
	prop, actualName, errCode := tx.findProperty(objID, name)
	if errCode != types.E_NONE {
		return PropertyView{}, errCode
	}
	return prop.View(actualName), types.E_NONE
}

// CanReusePropertyRead permits a VM to reuse a successful whole-property
// read until its next potentially mutating instruction. The first lookup
// recorded the dependency. The VM ends the interval before any setter
// or callback, including for a property created by this transaction.
func (tx *StoreTxn) CanReusePropertyRead() bool {
	return tx != nil && !tx.live() && tx.diag == nil &&
		(tx.meta == nil || tx.meta.replayReads == nil)
}

// FindLiveProperty is ObjectExists(objID) and then, when objID exists,
// FindProperty(objID, name), with one fetch of objID for both. A missing or
// recycled objID returns ObjectExists's code; a property it lacks, E_PROPNF.
func (tx *StoreTxn) FindLiveProperty(objID types.ObjID, name string) (PropertyView, types.ErrorCode) {
	if view, ec, ok := tx.liveProperty(objID, name); ok {
		return view, ec
	}
	obj, ec := tx.existingObject(objID)
	if ec != types.E_NONE {
		return PropertyView{}, ec
	}
	prop, actualName, ec := tx.resolvePropertyFrom(objID, obj, name, false)
	if ec != types.E_NONE {
		return PropertyView{}, ec
	}
	return prop.View(actualName), types.E_NONE
}

// FindLivePropertyWithClearState resolves the property's owner and permissions
// and the clear state of the receiver's slot in one object image. It depends on
// those, not on the property's value, so the view it returns holds none.
func (tx *StoreTxn) FindLivePropertyWithClearState(objID types.ObjID, name string) (PropertyView, bool, types.ErrorCode) {
	query := propResolveKey{objID: objID, name: name, kind: resolveMetadata}
	if entry := tx.accessRecord(query); entry != nil {
		return clearStateView(entry.key, entry.prop, entry.ec)
	}
	obj, ec := tx.existingObject(objID)
	if ec != types.E_NONE {
		return PropertyView{}, false, ec
	}
	if obj.anonymous {
		prop, key, ec := tx.findPropertyFrom(objID, obj, name)
		prop.clear = slotIsClear(obj, key)
		return clearStateView(key, prop, ec)
	}
	// Each inherited definition installs its own slot on the receiver.
	// Clearing changes where the value comes from, not whose access bits
	// apply. A clear slot still needs its version mark: markPropertyAccess
	// validates only non-clear slots.
	key, prop, found := obj.properties.find(name)
	var steps []propWalkStep
	if found && (!prop.clear || tx.inheritedMetadataKnown(obj, key, prop)) {
		if prop.clear || !tx.markPropertyAccess(objID, key, prop) {
			tx.markPropertyReadKey(objID, key, prop)
		}
		steps = []propWalkStep{{id: objID, obj: obj, version: prop.version, valid: true, found: true}}
	} else {
		// A sparse checkpoint may omit a slot or contain a surplus clear
		// placeholder without any definition. Preserve the walk's errors.
		key = propertyNameKey(name)
		local := propertySlotLookup{prop: prop, found: found}
		prop, _, ec, steps = tx.walkPropertyFromSlot(objID, obj, key, &local, true)
		prop.clear = !found || !local.prop.defined && local.prop.clear
	}
	prop.value = types.None
	if !tx.live() {
		tx.storePropResolve(query, key, steps, nil, prop, ec)
	}
	return clearStateView(key, prop, ec)
}

// Trace the same provider path when capturing and replaying partial worlds.
// A surplus positional slot can have a synthetic name even on a child.
func (tx *StoreTxn) inheritedMetadataKnown(obj *Object, key string, prop Property) bool {
	return !prop.defined && len(obj.parents) != 0 && !strings.HasPrefix(key, slotPrefix) &&
		(tx.meta == nil || tx.meta.replayReads == nil) && !tx.store.verifyInheritedSlots.Load()
}

func clearStateView(key string, prop Property, ec types.ErrorCode) (PropertyView, bool, types.ErrorCode) {
	if ec != types.E_NONE {
		return PropertyView{}, false, ec
	}
	return PropertyView{Name: key, Value: types.None, Owner: prop.owner, Perms: prop.perms, Defined: prop.defined}, prop.clear, types.E_NONE
}

// slotIsClear reports whether obj takes the property from an ancestor.
// Resolution has already marked obj's slot or the missing shape.
func slotIsClear(obj *Object, key string) bool {
	local, exists := obj.properties.lookup(key)
	return !exists || (!local.defined && local.clear)
}

// A discarded read still returns the resolved view to ProjectProperty.
func (tx *StoreTxn) resolveDiscardedProperty(objID types.ObjID, obj *Object, name string) (Property, string, types.ErrorCode) {
	key, first, found := obj.properties.find(name)
	if !found {
		key = propertyNameKey(name)
	}
	// Follow single parents to the slot that holds the value. Anything else is
	// left to the general walk, which makes the same marks again.
	var path [8]propWalkStep
	steps := path[:0]
	id, from, slot := objID, obj, first
	for ok := found; ok; slot, ok = from.properties.lookup(key) {
		steps = append(steps, propWalkStep{id: id, obj: from, version: slot.version, valid: true, found: true})
		if !slot.clear {
			if !tx.markPropertyAccess(id, key, slot) {
				tx.markPropertyReadKey(id, key, slot)
			}
			first.value, first.clear = slot.value, false
			tx.storeDiscard(objID, name, key, steps, first, types.E_NONE)
			return first, key, types.E_NONE
		}
		tx.markPropertyReadKey(id, key, slot)
		if len(from.parents) != 1 {
			break
		}
		id = from.parents[0]
		if from = tx.object(id); !validLiveObject(from) {
			break
		}
	}
	prop, _, ec, steps := tx.walkPropertyFromSlot(objID, obj, key, nil, true)
	tx.storeDiscard(objID, name, key, steps, prop, ec)
	return prop, key, ec
}

func (tx *StoreTxn) storeDiscard(objID types.ObjID, name, nameKey string, steps []propWalkStep, prop Property, ec types.ErrorCode) {
	if tx.live() || len(tx.owned) != 0 && tx.anyPropStepOwned(steps) {
		return
	}
	key := propResolveKey{objID: objID, name: name, kind: resolveDiscard}
	tx.storePropResolve(key, nameKey, steps, nil, prop, ec)
}

func (tx *StoreTxn) findProperty(objID types.ObjID, name string) (Property, string, types.ErrorCode) {
	return tx.findPropertyFrom(objID, nil, name)
}

// findPropertyFrom is findProperty given root, the transaction's view of objID
// as an existence check just fetched it, or nil to fetch it here.
func (tx *StoreTxn) findPropertyFrom(objID types.ObjID, root *Object, name string) (Property, string, types.ErrorCode) {
	return tx.resolvePropertyFrom(objID, root, name, false)
}

func (tx *StoreTxn) resolvePropertyFrom(objID types.ObjID, root *Object, name string, preferMemo bool) (Property, string, types.ErrorCode) {
	ownedRoot := len(tx.owned) != 0 && tx.owned[objID] != 0
	var local *propertySlotLookup
	// A direct read already has the current receiver from the existence
	// check. Resolve a non-clear slot there without borrowing walk scratch.
	// A clear or missing slot still follows the ordinary ancestry walk.
	if (tx.direct && root != nil) || (ownedRoot && (!preferMemo || tx.live())) {
		if root == nil {
			root = tx.object(objID)
		}
		if validLiveObject(root) {
			key, prop, ok := root.properties.find(name)
			if ok && !prop.clear {
				tx.markPropertyReadKey(objID, key, prop)
				return prop, key, types.E_NONE
			}
			local = &propertySlotLookup{prop: prop, found: ok}
		}
	}
	// A live transaction reads the store as it is now, which no memo describes.
	cacheable := !tx.live()
	cache := tx.propResolve
	if cacheable && ownedRoot && cache != nil && cache.ownedGeneration != 0 &&
		cache.ownedNames == 0 && !cache.hasOwnedRead {
		// A provider write followed by one read need not enter the memo.
		cache.hasOwnedRead = true
		cacheable = false
	}
	key := propResolveKey{objID: objID, name: name}
	if cacheable && cache != nil {
		// A record that is no longer current is replaced below.
		if entry, _ := cache.find(key); entry != nil && entry.current(tx, root) {
			// The marks this hit depends on are already recorded: the entry
			// was filed by the walk or replay that made them, and every path
			// that removes a property mark drops the memo first (ForgetObject,
			// ReseedInheritedProperties).
			entry.exists = entry.exists || root != nil
			if len(tx.owned) != 0 {
				isolationprobe.Note("property_writer_memo")
			}
			if entry.ec != types.E_NONE {
				return Property{}, "", entry.ec
			}
			return entry.prop, entry.key, types.E_NONE
		}
	}

	// Object.properties is keyed by the canonical lowercase name, so lower the
	// lookup once here rather than once per ancestor (an E_PROPNF walk on a
	// deep chain otherwise re-lowers the same name at every level).
	nameKey := propertyNameKey(name)
	memoActive := tx.propMemoActive()
	memoKey := propResolveKey{objID: objID, name: nameKey}
	if memoActive {
		if memo := tx.lookupPropMemo(memoKey); memo != nil {
			var prop Property
			var ec types.ErrorCode
			var hit bool
			// During an exclusive hold we need the actual path versions
			// to tell whether this reader saw a partial publication.
			if len(tx.owned) == 0 && !tx.overlapsHold {
				var record [3]propWalkStep
				var steps []propWalkStep
				prop, ec, steps, hit = tx.readPropMemo(memoKey, root, memo, &record)
				if hit {
					tx.storePropResolve(key, nameKey, steps, nil, prop, ec)
				}
			} else {
				prop, ec, hit = tx.replayPropMemo(key, nameKey, memo, cacheable)
			}
			if hit {
				if ec != types.E_NONE {
					return Property{}, "", ec
				}
				return prop, nameKey, types.E_NONE
			}
		}
	}
	prop, actualName, ec, steps := tx.walkPropertyFromSlot(objID, root, nameKey, local, false)
	if cacheable {
		tx.storePropResolve(key, nameKey, steps, nil, prop, ec)
	}
	if memoActive && !ownedRoot {
		tx.storePropMemo(memoKey, steps, ec)
	}
	return prop, actualName, ec
}

// walkProperty is the ancestry BFS behind findProperty. It returns the
// resolution plus the ordered record of every object it visited (which the memo
// stores so a later hit can reproduce the identical read set). The scratch it
// walks on is reused across calls; a (currently impossible) reentrant call
// falls back to a private scratch rather than corrupting the outer walk. The
// direct transaction, which goroutines share, walks on a pooled scratch. root,
// when not nil, is the transaction's view of objID, used instead of fetching
// it again. key is the canonical (propertyNameKey) name.
func (tx *StoreTxn) walkProperty(objID types.ObjID, root *Object, key string) (Property, string, types.ErrorCode, []propWalkStep) {
	return tx.walkPropertyFromSlot(objID, root, key, nil, false)
}

type propertySlotLookup struct {
	prop  Property
	found bool
}

// walkPropertyFromSlot can reuse a lookup already made on the root.
func (tx *StoreTxn) walkPropertyFromSlot(objID types.ObjID, root *Object, key string, local *propertySlotLookup, discard bool) (Property, string, types.ErrorCode, []propWalkStep) {
	var sc *propScratch
	if tx.direct {
		sc = directPropScratch.Get().(*propScratch)
		defer directPropScratch.Put(sc)
	} else {
		sc = &tx.walkScratch().prop
		if sc.inUse {
			sc = &propScratch{}
		}
	}
	sc.inUse = true
	sc.visited.reset()
	sc.steps = sc.steps[:0]
	queue := append(sc.queue[:0], objID)

	var targetProp Property
	var targetName string
	haveTarget := false

	resultProp := Property{}
	resultName := ""
	resultErr := types.E_PROPNF

	for head := 0; head < len(queue); head++ {
		currentID := queue[head]
		if !sc.visited.add(currentID) {
			continue
		}

		// The walk starts at objID, so root can only stand for the first step.
		current := root
		if head != 0 || current == nil {
			current = tx.object(currentID)
		}
		if !validLiveObject(current) {
			tx.markResolutionAbsence(currentID, current)
			sc.steps = append(sc.steps, propWalkStep{id: currentID, obj: current})
			continue
		}

		var slot propertySlotLookup
		if head == 0 && local != nil {
			slot = *local
		} else {
			slot.prop, slot.found = current.properties.lookup(key)
		}
		if slot.found {
			prop := slot.prop
			actualName := key
			sc.steps = append(sc.steps, propWalkStep{
				id: currentID, obj: current, valid: true,
				found: true, version: prop.version,
			})
			if !discard || prop.clear || !tx.markPropertyAccess(currentID, actualName, prop) {
				tx.markPropertyReadKey(currentID, actualName, prop)
			}
			firstFound := !haveTarget
			if !haveTarget {
				targetProp = prop
				targetName = actualName
				haveTarget = true
			}
			if !prop.clear {
				if !firstFound {
					result := targetProp
					result.value = prop.value
					result.clear = false
					resultProp, resultName, resultErr = result, targetName, types.E_NONE
				} else {
					resultProp, resultName, resultErr = prop, actualName, types.E_NONE
				}
				break
			}
			// A clear value is the first parent's that has the property (Toast
			// db_find_property), so nothing else already queued matters.
			queue = queue[:head+1]
		} else {
			sc.steps = append(sc.steps, propWalkStep{id: currentID, obj: current, valid: true})
			tx.markPropertyShapeScan(currentID, current)
		}
		queue = append(queue, current.parents...)
	}

	sc.queue = queue[:0]
	sc.inUse = false
	if tx.direct {
		return resultProp, resultName, resultErr, nil
	}
	return resultProp, resultName, resultErr, sc.steps
}

func (tx *StoreTxn) PropertyValue(objID types.ObjID, name string) (types.Value, types.ErrorCode) {
	prop, errCode := tx.FindProperty(objID, name)
	if errCode != types.E_NONE {
		return types.None, errCode
	}
	return prop.Value, types.E_NONE
}

// VisitPropertyValues reads every local slot and records the same dependencies
// as an ordinary value read, without materializing an intermediate slice.
func (tx *StoreTxn) VisitPropertyValues(objID types.ObjID, visit func(types.Value)) types.ErrorCode {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	tx.markPropertyScan(objID, obj)

	for pname, prop := range obj.properties.all() {
		tx.markPropertyRead(objID, pname, prop)
		visit(prop.value)
	}
	return types.E_NONE
}

func (tx *StoreTxn) LocalProperty(objID types.ObjID, name string) (PropertyView, bool, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return PropertyView{}, false, types.E_INVIND
	}
	actualName, prop, ok := obj.properties.find(name)
	if !ok {
		tx.markPropertyShapeScan(objID, obj)
		return PropertyView{}, false, types.E_NONE
	}
	tx.markPropertyRead(objID, actualName, prop)
	return prop.View(actualName), true, types.E_NONE
}

func (tx *StoreTxn) DefinedPropertyNames(objID types.ObjID) ([]string, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	tx.markPropertyShapeScan(objID, obj)

	names := make([]string, 0, len(obj.propOrder))
	for name := range obj.definedPropertyNames {
		names = append(names, name)
	}
	return names, types.E_NONE
}

// ReadableProperties returns the receiver's ordered own property names.
func (tx *StoreTxn) ReadableProperties(objID, programmer types.ObjID, wizard bool) (types.Value, types.ErrorCode) {
	obj, ec := tx.readableObject(objID, programmer, wizard)
	if ec != types.E_NONE {
		return types.None, ec
	}
	tx.markPropertyShapeScan(objID, obj)
	if len(obj.propOrder) == 0 {
		return types.NewEmptyList(), types.E_NONE
	}
	return tx.enumeration(obj, &tx.store.propertyList, propertyNameList), types.E_NONE
}

func propertyNameList(obj *Object) types.Value {
	values := make([]types.Value, 0, len(obj.propOrder))
	// definedPropertyNames, without the iterator's per-name call.
	for _, name := range obj.propOrder {
		if definesProperty(obj, name) {
			values = append(values, types.NewStr(name))
		}
	}
	return types.NewList(values)
}

func (obj *Object) definedPropertyNames(yield func(string) bool) {
	for _, name := range obj.propOrder {
		if definesProperty(obj, name) && !yield(name) {
			return
		}
	}
}

func (tx *StoreTxn) TruthyPropertiesWithPrefixInAncestry(objID types.ObjID, prefix string) (map[string]bool, types.ErrorCode) {
	if !validLiveObject(tx.object(objID)) {
		return nil, types.E_INVIND
	}

	result := make(map[string]bool)
	obj := tx.object(objID)
	tx.markPropertyShapeScan(objID, obj)
	lowerPrefix := propertyNameKey(prefix)
	for key := range obj.properties.all() {
		name, ok := strings.CutPrefix(key, lowerPrefix)
		if !ok || name == "" || isShadowedKey(key) {
			continue
		}
		if prop, ec := tx.FindProperty(objID, key); ec == types.E_NONE && !prop.Value.IsNone() && prop.Value.Truthy() {
			result[name] = true
		}
	}

	return result, types.E_NONE
}

func (tx *StoreTxn) PropertyClearState(objID types.ObjID, name string) (bool, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return false, types.E_INVIND
	}
	actualName, prop, exists := obj.properties.find(name)
	if !exists {
		tx.markPropertyShapeScan(objID, obj)
		return true, types.E_NONE
	}
	tx.markPropertyRead(objID, actualName, prop)
	if prop.defined {
		return false, types.E_NONE
	}
	return prop.clear, types.E_NONE
}

func (tx *StoreTxn) SetPropertyValue(objID types.ObjID, name string, value types.Value) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.SetPropertyValue(objID, name, value) })
	}
	tx.clearLastPropWrite()
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	if obj.anonymous {
		// Whatever an anonymous object holds may be read
		// by any task that holds it, so the value escapes now.
		tx.store.MarkFinalizersEscaped(value)
	}
	if actualName, prop, ok := obj.properties.find(name); ok {
		tx.markPropertyReadKey(objID, actualName, prop)
		tx.writeLocalSlot(objID, obj, actualName, prop, value)
		return types.E_NONE
	}
	obj = tx.mutableFacetsOf(objID, obj, facetProperties)

	inherited, inheritedName, err := tx.findProperty(objID, name)
	if err != types.E_NONE {
		return err
	}
	override := Property{
		value:   value,
		owner:   inherited.owner,
		perms:   inherited.perms,
		clear:   false,
		defined: false,
		version: inherited.version,
	}
	// The lookup above can file an owned-path resolution for the old view.
	tx.invalidateOwnedPropResolve()
	obj.properties.put(inheritedName, override)
	tx.stagePropertyValueKey(objID, inheritedName, inheritedName, override, value, Property{}, false)
	return types.E_NONE
}

// writeLocalSlot stages value into prop, the slot obj (tx's view of objID)
// holds under the canonical key actualName, whose read the caller has marked.
// The slot is found once: a private copy of obj made here holds the same slot.
// It returns the owned object view and the staged *propertyWrite (nil when
// elided or staged as a define).
func (tx *StoreTxn) writeLocalSlot(objID types.ObjID, obj *Object, actualName string, prop Property, value types.Value) (*Object, *propertyWrite) {
	if !prop.clear && prop.value.Identical(value) {
		// Same-value elision. The slot already holds this exact value and is
		// not clear, so the write changes nothing MOO code can observe (value,
		// clear state, owner and perms are all unchanged). Staging it anyway
		// would clone the object, bump the slot version at commit, and turn
		// every concurrent reader of the slot into a validation conflict —
		// Mongoose's #6:title rewrites `.aliases` on every call, so under
		// optimistic MVCC that turned `look`/`@who` into a retry storm. The
		// caller's read mark stays: the decision to elide depends on the
		// current value, so a concurrent change to the slot must still
		// invalidate this txn.
		if tx.store != nil {
			tx.store.propertyWriteElisions.Add(1)
		}
		return obj, nil
	}
	obj = tx.mutableFacetsOf(objID, obj, facetProperties)
	before := prop
	prop.clear = false
	prop.value = value
	// Properties are stored by value: write the mutated copy back so reads
	// within this txn (e.g. VisitPropertyValues) see the staged change.
	obj.properties.put(actualName, prop)
	pw := tx.stagePropertyValueKey(objID, actualName, actualName, prop, value, before, true)
	return obj, pw
}

// markOverwrite records what replacing prop's value with value depends on: that
// the slot is still there with the same owner, permissions and definition. The
// value replaced is not read, so two tasks that only set one slot both commit,
// in either order. It reports false when the write needs an ordinary read mark:
// an unchanged value is not written at all, so the result depends on it; a
// keyed read or edit of the slot relies on the mark; and a replaced reference
// to a WAIF or anonymous object has to be released by the task that saw it.
func (tx *StoreTxn) markOverwrite(objID types.ObjID, key string, prop Property, value types.Value) bool {
	if prop.clear || prop.value.MayHoldFinalizable() || value.MayHoldFinalizable() || prop.value.Identical(value) ||
		tx.mapKeys[propertyReadKey{objID: objID, name: key}] != nil {
		return false
	}
	return tx.markPropertyAccess(objID, key, prop)
}

// markRestored records a read of orig, the value this transaction's writes to
// key have put back: with no write left to publish, the slot must still hold it.
func (tx *StoreTxn) markRestored(key propertyWriteKey, orig Property) {
	rkey := propertyReadKey(key)
	if _, overwritten := tx.accessReads.get(rkey); !overwritten {
		return
	}
	if _, read := tx.propertyReads.get(rkey); !read {
		tx.propertyReads.set(rkey, orig.version)
	}
}

func (tx *StoreTxn) recordLastPropWrite(objID types.ObjID, queryName, canonicalKey string, obj *Object, pw *propertyWrite, previous Property) {
	if tx.live() || tx.diag != nil || tx.trackNewReads {
		return
	}
	if tx.mapKeys[propertyReadKey{objID: objID, name: canonicalKey}] != nil {
		return
	}
	if tx.staged != nil && len(tx.staged.propertyRenames) > 0 {
		return
	}
	lp := localPropWrite{objID: objID, queryName: queryName, key: canonicalKey, obj: obj, pw: pw}
	if pw != nil {
		lp.prop = &pw.prop
	} else {
		if tx.staged != nil {
			if def := tx.staged.propertyDefines[propertyWriteKey{objID: objID, name: canonicalKey}]; def != nil {
				lp.prop = &def.prop
			}
		}
		if lp.prop == nil {
			// Only immutable slots can reuse a same-value decision. Taking
			// ownership of the object clears the cache before any mutation.
			if tx.owned[objID] != 0 || obj.anonymous || tx.readOnlyMode || previous.clear {
				return
			}
			lp.prop, lp.unchanged = new(previous), true
		}
	}
	if !lp.unchanged {
		lp.slot = obj.properties.privateSlot(canonicalKey)
	}
	if tx.lastPropWrite == nil {
		tx.lastPropWrite = &lastPropWriteCache{}
	}
	cache := tx.lastPropWrite
	cache.slots[cache.next] = lp
	cache.next = 1 - cache.next
}

func (tx *StoreTxn) cachedLocalProperty(objID types.ObjID, name string) *localPropWrite {
	if tx.lastPropWrite == nil || tx.diag != nil || tx.trackNewReads {
		return nil
	}
	for i := range tx.lastPropWrite.slots {
		lp := &tx.lastPropWrite.slots[i]
		if lp.obj != nil && lp.objID == objID && lp.queryName == name {
			return lp
		}
	}
	return nil
}

// CachedProperty reads the current staged value, not a copy from an
// earlier instruction. The local write already established existence and
// marked the slot. A staged whole write cannot be a keyed projection.
func (tx *StoreTxn) CachedProperty(id types.ObjID, name string, programmer types.ObjID) (types.Value, bool) {
	lp := tx.cachedLocalProperty(id, name)
	if lp == nil || lp.obj.anonymous || lp.prop.clear ||
		!PropertyAllows(lp.prop.owner, lp.prop.perms, programmer, PropRead) && !tx.IsWizard(programmer) {
		return types.None, false
	}
	return lp.prop.value, true
}

// WriteCachedProperty performs one assignment to a previously resolved
// slot. A miss or a value requiring finalization stays with WriteLocalProperty.
func (tx *StoreTxn) WriteCachedProperty(id types.ObjID, name string, programmer types.ObjID, value types.Value) bool {
	lp := tx.cachedLocalProperty(id, name)
	if lp == nil || lp.obj.anonymous || lp.unchanged && lp.prop.value != value ||
		lp.prop.value.MayHoldFinalizable() || value.MayHoldFinalizable() ||
		!PropertyAllows(lp.prop.owner, lp.prop.perms, programmer, PropWrite) && !tx.IsWizard(programmer) {
		return false
	}
	tx.writeLocalPropertyFast(lp, value)
	return true
}

func (tx *StoreTxn) writeLocalPropertyFast(lp *localPropWrite, value types.Value) types.Value {
	prop := lp.prop
	pw := lp.pw
	prev := prop.value
	if lp.obj.anonymous {
		// As SetPropertyValue: a value written into an anonymous object escapes.
		tx.store.MarkFinalizersEscaped(value)
	}
	if !prop.clear && (prev == value || !value.IsInt() && prev.Identical(value)) {
		if tx.store != nil {
			tx.store.propertyWriteElisions.Add(1)
		}
		return prev
	}
	if cache := tx.propResolve; cache != nil && cache.ownedGeneration != 0 {
		cache.invalidateOwnedPropValue(lp.key)
	}
	tx.invalidateObjectBytes()
	prop.clear = false
	prop.value = value
	table := lp.obj.properties
	if s := lp.slot; s.prop != nil && s.edit == table.s.edit && !s.edit.frozen.Load() && s.revision == s.edit.revision {
		s.prop.value = value
		s.prop.clear = false
	} else {
		table.put(lp.key, *prop)
		lp.slot = table.privateSlot(lp.key)
	}
	if pw == nil {
		return prev
	}
	if pw.hasOrig && pw.orig.value.Type() == value.Type() && equalSlot(&pw.orig, prop) {
		key := propertyWriteKey{objID: lp.objID, name: lp.key}
		tx.markRestored(key, pw.orig)
		delete(tx.propertyWrites, key)
		tx.clearLastPropWrite()
		if tx.store != nil {
			tx.store.propertyWriteElisions.Add(1)
		}
	} else {
		pw.stagedAtSnapshot = tx.store != nil && tx.store.clock.Load() == tx.readTS
	}
	return prev
}

// LocalWriteOutcome says how far WriteLocalProperty got.
type LocalWriteOutcome uint8

const (
	// LocalWriteDone: the slot was there, check allowed the write, and it was
	// staged or elided.
	LocalWriteDone LocalWriteOutcome = iota
	// LocalWriteNoObject: ObjectExists(objID) failed with the returned code.
	LocalWriteNoObject
	// LocalWriteLookupFailed: LocalProperty failed with the returned code
	// after ObjectExists succeeded (only the direct transaction, which reads
	// the store as it is now, can see objID vanish between the two).
	LocalWriteLookupFailed
	// LocalWriteNotLocal: objID exists and holds no slot named name; the
	// caller resolves the inherited definition.
	LocalWriteNotLocal
	// LocalWriteRefused: check returned the returned error.
	LocalWriteRefused
	// LocalWriteFailed: SetPropertyValue failed with the returned code.
	LocalWriteFailed
)

// WriteLocalProperty is the assignment objID.name = value for a slot objID
// holds: ObjectExists(objID), then LocalProperty(objID, name), then, when the
// slot is there and check(slot) returns nil, SetPropertyValue(objID, name,
// value). check sees the slot's owner and permissions; it must not depend on
// the value. A task transaction fetches objID and finds the slot once for all
// three, and an overwrite records no read of the value it replaces
// (markOverwrite). prev is the value the slot held, on LocalWriteDone.
func (tx *StoreTxn) WriteLocalProperty(objID types.ObjID, name string, value types.Value, check func(PropertyView) error) (prev types.Value, outcome LocalWriteOutcome, ec types.ErrorCode, err error) {
	if tx.direct {
		if ec := tx.ObjectExists(objID); ec != types.E_NONE {
			return types.None, LocalWriteNoObject, ec, nil
		}
		view, ok, ec := tx.LocalProperty(objID, name)
		if ec != types.E_NONE {
			return types.None, LocalWriteLookupFailed, ec, nil
		}
		if !ok {
			return types.None, LocalWriteNotLocal, types.E_NONE, nil
		}
		if err := check(view); err != nil {
			return types.None, LocalWriteRefused, types.E_NONE, err
		}
		if ec := tx.SetPropertyValue(objID, name, value); ec != types.E_NONE {
			return types.None, LocalWriteFailed, ec, nil
		}
		return view.Value, LocalWriteDone, types.E_NONE, nil
	}
	if lp := tx.cachedLocalProperty(objID, name); lp != nil && (!lp.unchanged || lp.prop.value == value) {
		if err := check(lp.prop.View(lp.key)); err != nil {
			return types.None, LocalWriteRefused, types.E_NONE, err
		}
		return tx.writeLocalPropertyFast(lp, value), LocalWriteDone, types.E_NONE, nil
	}
	obj, ec := tx.existingObject(objID)
	if ec != types.E_NONE {
		return types.None, LocalWriteNoObject, ec, nil
	}
	actualName, prop, ok := obj.properties.find(name)
	if !ok {
		tx.markPropertyShapeScan(objID, obj)
		return types.None, LocalWriteNotLocal, types.E_NONE, nil
	}
	if obj.anonymous || !tx.markOverwrite(objID, actualName, prop, value) {
		tx.markPropertyReadKey(objID, actualName, prop)
	}
	if err := check(prop.View(actualName)); err != nil {
		return types.None, LocalWriteRefused, types.E_NONE, err
	}
	if obj.anonymous {
		// As SetPropertyValue: a value written into an anonymous object escapes.
		tx.store.MarkFinalizersEscaped(value)
	}
	obj, pw := tx.writeLocalSlot(objID, obj, actualName, prop, value)
	tx.recordLastPropWrite(objID, name, actualName, obj, pw, prop)
	return prop.value, LocalWriteDone, types.E_NONE, nil
}

func (tx *StoreTxn) SetPropertyInfo(objID types.ObjID, name string, owner *types.ObjID, perms *PropertyPerms) types.ErrorCode {
	return tx.SetPropertyInfoChecked(objID, name, owner, perms, nil)
}

// SetPropertyInfoChecked uses the same local slot for authority and mutation.
// The optional check reads through the supplied writer and view. A direct
// write already holds the live store lock.
func (tx *StoreTxn) SetPropertyInfoChecked(objID types.ObjID, name string, owner *types.ObjID, perms *PropertyPerms, allowed func(*StoreTxn, PropertyView) bool) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode {
			return w.SetPropertyInfoChecked(objID, name, owner, perms, allowed)
		})
	}
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	actualName, before, ok := obj.properties.find(name)
	if !ok {
		tx.markPropertyShapeScan(objID, obj)
		return types.E_PROPNF
	}
	tx.markPropertyReadKey(objID, actualName, before)
	if allowed != nil && !allowed(tx, before.View(actualName)) {
		return types.E_PERM
	}
	prop := before
	if owner != nil {
		tx.store.owners.note(*owner)
		prop.owner = *owner
	}
	if perms != nil {
		prop.perms = *perms
	}
	if before.owner == prop.owner && before.perms == prop.perms {
		return types.E_NONE
	}
	tx.clearLastPropWrite()
	obj = tx.mutableFacetsOf(objID, obj, facetProperties)
	obj.properties.put(actualName, prop)
	tx.stagePropertySlot(propertyWriteKey{objID: objID, name: actualName}, actualName, prop, before, true)
	tx.slotSources = true
	return types.E_NONE
}

func (tx *StoreTxn) DefineProperty(objID types.ObjID, name string, prop Property) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.DefineProperty(objID, name, prop) })
	}
	tx.clearLastPropWrite()
	obj := tx.mutableFacets(objID, facetProperties|facetPropOrder)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	if obj.anonymous {
		tx.store.MarkFinalizersEscaped(prop.value)
	}
	if existingName, existing, ok := obj.properties.find(name); ok {
		tx.markPropertyReadKey(objID, existingName, existing)
		return types.E_INVARG
	}
	tx.markPropertyShapeScan(objID, obj)
	// A descendant defining the name would be shadowed by its own definition
	// while propagation overwrote its children's inherited slots (Toast
	// db_add_propdef, db_properties.cc:215).
	if tx.HasDefinedPropertyInDescendants(objID, name) {
		return types.E_INVARG
	}

	prop.defined = true
	prop.clear = false
	if prop.perms.Has(PropChown) {
		prop.owner = obj.owner
	}
	tx.store.owners.note(prop.owner)

	canonical := propertyNameKey(name)
	key := propertyWriteKey{objID: objID, name: canonical}
	st := tx.ensureStage()
	lazySet(&st.propertyDefines, key, &propertyDefine{name: name, prop: prop})
	obj.properties.put(canonical, prop)

	pos := obj.propDefsCount
	if pos > len(obj.propOrder) {
		pos = len(obj.propOrder)
	}
	obj.propOrder = append(obj.propOrder, "")
	copy(obj.propOrder[pos+1:], obj.propOrder[pos:])
	obj.propOrder[pos] = name
	obj.propDefsCount++
	if strings.HasPrefix(name, ":") {
		tx.invalidateWaifClasses()
	}

	tx.propagateDefinedProperty(objID, name, prop)
	return types.E_NONE
}

// RenameProperty renames the property objID defines from `from` to `to`. The
// slot keeps its value, owner, perms and place in the definition order, and
// each descendant's slot moves to the new name (Toast db_rename_propdef,
// db_properties.cc:251-280). It is E_PROPNF unless objID defines from, and
// E_INVARG when objID has another slot named to; the caller refuses the other
// names Toast does (built-in, or defined by an ancestor or a descendant).
func (tx *StoreTxn) RenameProperty(objID types.ObjID, from, to string) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.RenameProperty(objID, from, to) })
	}
	tx.clearLastPropWrite()
	// Keyed map dependencies and writes are kept by slot name; they become
	// whole before the slot changes its name.
	tx.degradeMapKeysVia(DegradeRename)
	obj := tx.mutableFacets(objID, facetProperties|facetPropOrder)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	actualName, prop, ok := obj.properties.find(from)
	if !ok {
		tx.markPropertyShapeScan(objID, obj)
		return types.E_PROPNF
	}
	tx.markPropertyReadKey(objID, actualName, prop)
	if !prop.defined {
		return types.E_PROPNF
	}
	oldKey := propertyWriteKey{objID: objID, name: actualName}
	newKey := propertyWriteKey{objID: objID, name: propertyNameKey(to)}
	if newKey != oldKey {
		if existingName, existing, ok := obj.properties.find(to); ok {
			tx.markPropertyReadKey(objID, existingName, existing)
			return types.E_INVARG
		}
		tx.markPropertyShapeScan(objID, obj)
	}
	if strings.HasPrefix(actualName, ":") {
		tx.reconcileClassWaifs(objID)
	}
	renameSlots(obj, []propertyRename{{from: actualName, to: to}}, false, 0)
	if strings.HasPrefix(actualName, ":") || strings.HasPrefix(to, ":") {
		tx.invalidateWaifClasses()
	}

	st := tx.ensureStage()
	def, stagedDefine := st.propertyDefines[oldKey]
	if stagedDefine {
		// A property this txn defined is published under its new name.
		delete(st.propertyDefines, oldKey)
		def.name = to
		lazySet(&st.propertyDefines, newKey, def)
	} else {
		published := actualName
		if earlier, renamed := st.propertyRenames[oldKey]; renamed {
			delete(st.propertyRenames, oldKey)
			published = earlier.from
		}
		lazySet(&st.propertyRenames, newKey, propertyRename{from: published, to: to})
		if write := tx.propertyWrites[oldKey]; write != nil {
			delete(tx.propertyWrites, oldKey)
			write.name = to
			lazySet(&tx.propertyWrites, newKey, write)
		}
	}

	tx.uncoverOwnSlot(objID, obj, actualName)
	tx.renameInheritedProperty(objID, actualName, to, stagedDefine)
	tx.moveWaifValues(objID, actualName, to)
	return types.E_NONE
}

// renamesOf returns the renames staged on id.
func (tx *StoreTxn) renamesOf(id types.ObjID) []propertyRename {
	if tx.staged == nil || len(tx.staged.propertyRenames) == 0 {
		return nil
	}
	var renames []propertyRename
	for key, rename := range tx.staged.propertyRenames {
		if key.objID == id {
			renames = append(renames, rename)
		}
	}
	return renames
}

// renamedAway reports whether a staged rename moves the published slot key
// names to another name.
func (tx *StoreTxn) renamedAway(key propertyWriteKey) bool {
	if tx.staged == nil {
		return false
	}
	for newKey, rename := range tx.staged.propertyRenames {
		if newKey.objID == key.objID && newKey.name != key.name && propertyNameKey(rename.from) == key.name {
			return true
		}
	}
	return false
}

func (tx *StoreTxn) ClearPropertyOverride(objID types.ObjID, name string) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.ClearPropertyOverride(objID, name) })
	}
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	actualName, prop, ok := obj.properties.find(name)
	if !ok {
		tx.markPropertyShapeScan(objID, obj)
		return types.E_NONE
	}
	tx.markPropertyReadKey(objID, actualName, prop)
	if prop.defined {
		return types.E_INVARG
	}
	if prop.clear {
		return types.E_NONE
	}
	tx.stagePropertyClear(objID, obj, actualName, prop)
	return types.E_NONE
}

// ClearLivePropertyOverride checks authority against the resolved property and
// clears the receiver's slot. A missing receiver is reported as E_INVARG.
// release, when not nil, is given the cleared value if it may hold a WAIF or an
// anonymous object.
func (tx *StoreTxn) ClearLivePropertyOverride(objID types.ObjID, name string, programmer types.ObjID, release func(types.Value)) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode {
			return w.ClearLivePropertyOverride(objID, name, programmer, release)
		})
	}
	obj, ec := tx.existingObject(objID)
	if ec != types.E_NONE {
		return types.E_INVARG
	}
	prop, key, ec := tx.findPropertyFrom(objID, obj, name)
	if ec != types.E_NONE {
		return ec
	}
	if !tx.AllowsProperty(programmer, prop.View(key), PropWrite) {
		return types.E_PERM
	}
	local, exists := obj.properties.lookup(key)
	if exists && local.defined {
		return types.E_INVARG
	}
	if !exists {
		// Preserve the enumeration dependency recorded by LocalProperty and
		// ClearPropertyOverride when the receiver has no local slot.
		tx.markPropertyShapeScan(objID, obj)
		return types.E_NONE
	}
	if local.clear {
		return types.E_NONE
	}
	releaseSlot(release, local)
	tx.stagePropertyClear(objID, obj, key, local)
	return types.E_NONE
}

// releaseSlot gives release a dropped slot's value when it may hold a WAIF or
// an anonymous object.
func releaseSlot(release func(types.Value), slot Property) {
	if release != nil && slot.value.MayHoldFinalizable() {
		release(slot.value)
	}
}

// AllowsProperty checks live wizard authority only when the slot's owner or
// permission bits do not already authorize the programmer.
func (tx *StoreTxn) AllowsProperty(programmer types.ObjID, prop PropertyView, permission PropertyPerms) bool {
	if PropertyAllows(prop.Owner, prop.Perms, programmer, permission) {
		return true
	}
	return tx.IsWizard(programmer)
}

func (tx *StoreTxn) stagePropertyClear(objID types.ObjID, obj *Object, actualName string, prop Property) {
	// Clearing changes only the value's source. The inherited slot still owns
	// per-object permissions/ownership, which property_info and checkpoints need.
	tx.clearLastPropWrite()
	obj = tx.mutableFacetsOf(objID, obj, facetProperties)
	before := prop
	prop.value = types.None
	prop.clear = true
	obj.properties.put(actualName, prop)
	tx.stagePropertySlot(propertyWriteKey{objID: objID, name: actualName}, actualName, prop, before, true)
}
