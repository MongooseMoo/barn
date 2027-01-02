package store

import (
	"container/heap"
	"maps"
	"slices"
	"strings"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

type waifTxnImage struct {
	// fields records each observed override, including misses. True means
	// the field is also being replaced. Structural operations use whole.
	fields          map[string]bool
	projection      map[string]*mapKeyState
	whole           bool
	readAll         bool // observe every field without publishing a structural replacement
	readRefs        bool // observe the values that can hold another WAIF
	hasQuotaCeiling bool
	quotaCeiling    int
	quotaOverflow   []string
	value           types.Value
	base            *types.WaifImage
	prepared        *types.WaifImage
	staged          map[string]types.Value
	// layout lists the class definitions the overrides here were last
	// reconciled with. checkedClass is the same layout once this view of the
	// class has been checked.
	layout       *types.WaifLayout
	checkedClass *types.WaifLayout
	invalidClass bool
	// listedBy is the last measurement that listed this image in its waifs.
	listedBy *quotaCollectionEntry
}

type waifReadMemo struct {
	image      *waifTxnImage
	classID    types.ObjID
	name       string
	view       PropertyView
	generation uint64
}

func (memo *waifReadMemo) property(readOverride bool) PropertyView {
	view := memo.view
	if readOverride {
		if value, held := memo.image.property(memo.name[1:]); held {
			view.Value = value
		}
	}
	return view
}

func (image *waifTxnImage) stage() {
	if image.staged == nil {
		image.staged = image.base.Properties()
	}
}

func (image *waifTxnImage) class() types.ObjID {
	if image.invalidClass || image.base.InvalidClass() {
		return types.ObjNothing
	}
	return image.value.Class()
}

// WaifClass reports the class in the caller's WAIF image.
func (tx *StoreTxn) WaifClass(value types.Value) (types.ObjID, types.ErrorCode) {
	image, ec := tx.waifImage(value)
	if ec != types.E_NONE {
		return types.ObjNothing, ec
	}
	return image.class(), types.E_NONE
}

// SyncWaifProperties lazily discards overrides whose class slots have gone.
// Observing a dead class also invalidates this WAIF image permanently.
func (tx *StoreTxn) SyncWaifProperties(value types.Value) (types.ObjID, types.ErrorCode) {
	_, classID, _, ec := tx.syncWaifProperties(value)
	return classID, ec
}

// FindWaifClassProperty reconciles the WAIF and resolves the class property
// against the class image already fetched for the existence check. A read can
// take its override from the same private image, using name without its initial
// class-property colon. The first error is for reconciliation, the second
// for class lookup.
func (tx *StoreTxn) FindWaifClassProperty(value types.Value, name string, readOverride bool) (types.ObjID, PropertyView, types.ErrorCode, types.ErrorCode) {
	waifSlot := len(name) != 0 && name[0] == ':'
	cacheable := waifSlot && tx != nil && !tx.live()
	if cacheable && tx.propResolve != nil {
		cache := tx.propResolve
		memo := &cache.waifRead
		if memo.image != nil && memo.name == name && memo.generation == cache.ownedGeneration {
			if memo.image.value == value {
				return memo.classID, memo.property(readOverride), types.E_NONE, types.E_NONE
			}
			if image := tx.cachedWaifImage(value); image != nil && !image.invalidClass &&
				image.checkedClass == memo.image.checkedClass {
				memo.image = image
				return memo.classID, memo.property(readOverride), types.E_NONE, types.E_NONE
			}
		}
	}
	image, classID, class, ec := tx.syncWaifProperties(value)
	if ec != types.E_NONE || classID == types.ObjNothing {
		return classID, PropertyView{}, ec, types.E_INVIND
	}
	if tx.direct {
		prop, ec := tx.FindLiveProperty(classID, name)
		return classID, prop, types.E_NONE, ec
	}
	// Keep repeated class reads in the transaction resolver, even when it
	// owns the class. The resolver records and invalidates the same dependencies
	// as it does for other property reads.
	prop, actualName, ec := tx.resolvePropertyFrom(classID, class, name, true)
	if ec != types.E_NONE {
		return classID, PropertyView{}, types.E_NONE, ec
	}
	// Cache only the class view. A read overlays the current instance value
	// on a copy, while a write leaves the field untouched until assignment.
	memo := waifReadMemo{image: image, classID: classID, name: name, view: prop.View(actualName)}
	if cache := tx.propResolve; cacheable && cache != nil {
		entry, _ := cache.find(propResolveKey{objID: classID, name: name})
		if entry != nil && entry.ownedGeneration == cache.ownedGeneration &&
			(entry.ownedGeneration != 0 || len(tx.owned) == 0) {
			memo.generation = entry.ownedGeneration
			cache.waifRead = memo
		}
	}
	return classID, memo.property(waifSlot && readOverride), types.E_NONE, types.E_NONE
}

func (tx *StoreTxn) syncWaifProperties(value types.Value) (*waifTxnImage, types.ObjID, *Object, types.ErrorCode) {
	if tx == nil || tx.store == nil {
		return nil, types.ObjNothing, nil, types.E_INVARG
	}
	var image *waifTxnImage
	var ec types.ErrorCode
	if tx.direct {
		tx.store.mu.Lock()
		defer tx.store.mu.Unlock()
		image, ec = tx.waifImageLocked(value)
	} else {
		image, ec = tx.waifImage(value)
	}
	if ec != types.E_NONE {
		return nil, types.ObjNothing, nil, ec
	}
	classID := image.class()
	if classID == types.ObjNothing {
		return image, classID, nil, types.E_NONE
	}
	var class *Object
	if tx.direct {
		class = tx.store.liveObjectLocked(classID)
	} else {
		class = tx.object(classID)
	}
	exists := validLiveObject(class)
	tx.markExistenceRead(classID, class, exists)
	if !exists {
		if tx.diag != nil {
			tx.diag.access(waifResource(value, ""), true)
		}
		image.whole = true
		image.invalidClass = true
		image.staged = make(map[string]types.Value)
		image.layout = nil
		tx.invalidateWaifSizes()
		classID = types.ObjNothing
	} else {
		tx.reconcileWaif(image, class, tx.resolveWaifClass(class))
	}
	if tx.direct && image.staged != nil {
		tx.store.publishWaifLocked(image, tx.store.bumpClockLocked())
	}
	return image, classID, class, types.E_NONE
}

// reconcileWaif discards the overrides that do not outlast the change from the
// layout image was last reconciled with to current, the one class has now.
func (tx *StoreTxn) reconcileWaif(image *waifTxnImage, class *Object, current *types.WaifLayout) {
	if image.checkedClass == current {
		return
	}
	old := image.layout
	image.checkedClass, image.layout = current, current
	if old == current {
		return
	}
	drop := func(name string) {
		if _, held := image.currentProperty(name); !held {
			return
		}
		if tx.diag != nil {
			tx.diag.access(waifResource(image.value, ""), true)
		}
		image.whole = true
		image.stage()
		delete(image.staged, name)
		tx.invalidateWaifSizes()
	}
	old.VisitDropped(current, drop)
	dropUnlisted := func(name string) {
		if old.Definition(name) == "" && current.Definition(name) == "" && !class.hasWaifSlot(name) {
			drop(name)
		}
	}
	if image.staged != nil {
		for name := range image.staged {
			dropUnlisted(name)
		}
	} else {
		image.base.VisitPropertyNames(dropUnlisted)
	}
}

// hasWaifSlot reports whether class has a slot for the WAIF property key name.
// A directly supplied slot need not have a name in property order.
func (class *Object) hasWaifSlot(name string) bool {
	_, exists := class.properties.lookup(":" + name)
	return exists
}

func (tx *StoreTxn) resolveWaifClass(class *Object) *types.WaifLayout {
	var classes *map[types.ObjID]*types.WaifLayout
	if tx.direct {
		state := &tx.store.waifs
		version := tx.store.props.shapeChangeTS.Load()
		if state.directClassVersion != version {
			clear(state.directClasses)
			state.directClassVersion = version
		}
		classes = &state.directClasses
	} else {
		classes = &tx.ensureMeta().waifClasses
	}
	if cached := (*classes)[class.id]; cached != nil {
		return cached
	}
	var inline [32]string
	names := appendWaifDefinitions(inline[:0], class.id, func(id types.ObjID) *Object {
		obj := class
		if id != class.id {
			if tx.direct {
				obj = tx.store.liveObjectLocked(id)
			} else {
				obj = tx.object(id)
			}
		}
		if !validLiveObject(obj) {
			return nil
		}
		tx.markObjectParentsRead(id, obj)
		tx.markPropertyShapeScan(id, obj)
		return obj
	})
	resolved := tx.store.sharedWaifLayout(class.id, names)
	lazySet(classes, class.id, resolved)
	return resolved
}

func (tx *StoreTxn) invalidateWaifClasses() {
	if cache := tx.propResolve; cache != nil {
		cache.waifRead = waifReadMemo{}
	}
	if tx.meta != nil {
		clear(tx.meta.waifClasses)
		tx.invalidateWaifSizes()
	}
}

// appendWaifDefinitions appends the names of class's WAIF property definitions
// in Toast's slot order. It keeps the original strings, because Toast tells
// definitions apart by them: a literal reused by the program can retain an
// override while a freshly constructed equal name replaces it.
// object returns the valid object an id names, or nil.
func appendWaifDefinitions(names []string, class types.ObjID, object func(types.ObjID) *Object) []string {
	visited := make(map[types.ObjID]bool)
	stack := []types.ObjID{class}
	for len(stack) != 0 {
		last := len(stack) - 1
		id := stack[last]
		stack = stack[:last]
		if visited[id] {
			continue
		}
		visited[id] = true
		obj := object(id)
		if obj == nil {
			continue
		}
		for _, name := range obj.propOrder {
			if strings.HasPrefix(name, ":") {
				names = append(names, name)
			}
		}
		// Toast lays out WAIF slots in depth-first ancestor order.
		for _, parent := range slices.Backward(obj.parents) {
			stack = append(stack, parent)
		}
	}
	return names
}

// cachedWaifImage is the image a non-direct tx already holds for value, or
// nil. It reads only tx.waifs, which is this transaction's own, and the image's
// base is an immutable published image, so a hit needs no store lock.
func (tx *StoreTxn) cachedWaifImage(value types.Value) *waifTxnImage {
	if tx.direct || value.Type() != types.TYPE_WAIF {
		return nil
	}
	return tx.waifs[value.WaifIdentity()]
}

// waifImage is waifImageLocked for a caller holding no store lock: a cached
// image needs none, and a first read takes store.mu.RLock.
func (tx *StoreTxn) waifImage(value types.Value) (*waifTxnImage, types.ErrorCode) {
	if tx == nil || tx.store == nil {
		return nil, types.E_INVARG
	}
	if image := tx.cachedWaifImage(value); image != nil {
		return image, types.E_NONE
	}
	if tx.locked {
		return tx.waifImageLocked(value)
	}
	shard := ptrShard(tx)
	tx.store.mu.RLockShard(shard)
	defer tx.store.mu.RUnlockShard(shard)
	return tx.waifImageLocked(value)
}

func (tx *StoreTxn) waifImageLocked(value types.Value) (*waifTxnImage, types.ErrorCode) {
	if tx == nil || tx.store == nil || value.Type() != types.TYPE_WAIF {
		return nil, types.E_INVARG
	}
	if !tx.direct {
		if image := tx.waifs[value.WaifIdentity()]; image != nil {
			return image, types.E_NONE
		}
	}
	ts := tx.readTS
	if tx.direct {
		ts = tx.store.readTimestamp()
	}
	base, ok := value.WaifImageAt(tx.store.waifs.domain, ts)
	if !ok {
		return nil, types.E_INVARG
	}
	image := &waifTxnImage{value: value, base: base, layout: base.Layout()}
	if tx.diag != nil {
		tx.diag.access(waifResource(value, ""), false)
	}
	if !tx.direct {
		lazySet(&tx.waifs, value.WaifIdentity(), image)
	}
	return image, types.E_NONE
}

// WaifProperty reads the task's private image, including absence dependencies.
func (tx *StoreTxn) WaifProperty(value types.Value, name string) (types.Value, bool, types.ErrorCode) {
	if tx == nil || tx.store == nil {
		return types.Value{}, false, types.E_INVARG
	}
	image, ec := tx.waifImage(value)
	if ec != types.E_NONE {
		return types.Value{}, false, ec
	}
	if tx.diag != nil {
		tx.diag.access(waifResource(value, name), false)
	}
	v, ok := image.property(name)
	return v, ok, types.E_NONE
}

func (image *waifTxnImage) property(name string) (types.Value, bool) {
	image.observe(name)
	return image.currentProperty(name)
}

func (image *waifTxnImage) currentProperty(name string) (types.Value, bool) {
	if image.staged != nil {
		v, ok := image.staged[name]
		return v, ok
	}
	return image.base.Property(name)
}

func (image *waifTxnImage) observe(name string) {
	// A regular read or replacement consumes the complete override,
	// including a value assembled by a projected update.
	delete(image.projection, name)
	if !image.whole && !image.fields[name] {
		lazySet(&image.fields, name, false)
	}
}

// VisitWaifReferences visits the values of a WAIF that can hold another WAIF,
// until visit returns false. The task then depends on those references alone:
// an update that leaves every one of them in place does not make it stale.
func (tx *StoreTxn) VisitWaifReferences(value types.Value, visit func(types.Value) bool) types.ErrorCode {
	if tx == nil || tx.store == nil {
		return types.E_INVARG
	}
	image, ec := tx.waifImage(value)
	if ec != types.E_NONE {
		return ec
	}
	image.readRefs = true
	if image.staged == nil {
		image.base.VisitReferences(visit)
		return types.E_NONE
	}
	for _, held := range image.staged {
		if held.MayHoldFinalizable() && !visit(held) {
			break
		}
	}
	return types.E_NONE
}

type quotaCollectionEntry struct {
	size      int
	totalRefs int
	cyclic    bool
	// minShare covers the whole collection: -1 means no bound yet, -2 readAll.
	minShare int
	waifs    []*waifTxnImage
	// Share the preceding reference blocks across immutable inserts. After
	// removing a WAIF, only the inherited bound remains valid. Rebuild the
	// exact membership if a later check needs a tighter bound.
	previous *quotaCollectionEntry
	partial  bool
}

func (tx *StoreTxn) invalidateWaifSizes() {
	if tx.meta != nil {
		clear(tx.meta.quotaSizes)
	}
}

func (image *waifTxnImage) waifShallowBytes() (int, []string, bool) {
	overflow := image.checkedClass.OverflowSlots()
	if image.staged != nil {
		size, ok := types.WaifShallowBytes(image.staged, overflow)
		return size, overflow, ok
	}
	size, ok := image.base.ShallowBytes(overflow)
	return size, overflow, ok
}

// ValueBytes measures mutable WAIF slots in this transaction's view. Any
// collection sizes that depend on the view disappear with this transaction.
func (tx *StoreTxn) ValueBytes(value types.Value) int {
	if tx == nil || !value.MayHoldFinalizable() {
		return types.ValueBytes(value)
	}
	if tx.direct {
		var sizer types.ValueSizer
		return sizer.BytesWithWaifSizer(value, tx.valueSizeWaifShallow, tx.valueSizeWaifProperties)
	}
	return tx.ensureMeta().valueSizes.BytesWithWaifSizer(value, tx.valueSizeWaifShallow, tx.valueSizeWaifProperties)
}

func (tx *StoreTxn) valueSizeWaifShallow(value types.Value) (int, bool) {
	image, class, _, errCode := tx.syncWaifProperties(value)
	if errCode != types.E_NONE || class == types.ObjNothing {
		return 0, false
	}
	image.readAll = true
	size, _, ok := image.waifShallowBytes()
	return size, ok
}

func (tx *StoreTxn) valueSizeWaifProperties(value types.Value) map[string]types.Value {
	image, class, _, errCode := tx.syncWaifProperties(value)
	if errCode != types.E_NONE || class == types.ObjNothing {
		return nil
	}
	image.readAll = true
	return waifSizeProperties(image)
}

func waifSizeProperties(image *waifTxnImage) map[string]types.Value {
	var properties map[string]types.Value
	if image.staged != nil {
		properties = maps.Clone(image.staged)
	} else {
		properties = image.base.Properties()
	}
	for _, name := range image.checkedClass.OverflowSlots() {
		if _, assigned := properties[name]; !assigned {
			lazySet(&properties, name, types.None)
		}
	}
	return properties
}

// ValueBytesWithin reports whether value's byte size in this transaction's
// snapshot is at most limit. When the check passes, each WAIF records a byte
// ceiling, and one that holds other WAIFs also its references, instead of a
// whole-image dependency, so unrelated field mutations that remain within the
// quota do not cause false conflicts. WAIFs in a cycle keep the whole image.
func (tx *StoreTxn) ValueBytesWithin(value types.Value, limit int) bool {
	if limit <= 0 {
		return true
	}
	if tx == nil || !value.MayHoldFinalizable() {
		return types.ValueBytes(value) <= limit
	}
	if tx.direct {
		return tx.ValueBytes(value) <= limit
	}
	var one [1]types.Value
	one[0] = value
	return tx.checkQuotaValues(one[:], 0, limit)
}

// publishedBytesWithin reports whether value, merged from the live slot and this
// transaction's own update, is at most limit bytes once this transaction is
// published. Only a commit calls it, under its publication locks. A commit that
// writes a slot holding WAIFs excludes every other one (claimValues), so no WAIF
// changes between this and the publication. It refuses what it cannot measure,
// and the task then runs again and measures the list in its own view.
func (tx *StoreTxn) publishedBytesWithin(value types.Value, limit int) bool {
	known := true
	unknown := func() (int, bool) {
		known = false
		return 0, true
	}
	var sizer types.ValueSizer
	size := sizer.BytesOnce(value, func(w types.Value) (int, bool) {
		if !known {
			return 0, true
		}
		live, ok := w.WaifImageAt(tx.store.waifs.domain, tx.store.readTimestamp())
		if !ok || live.InvalidClass() {
			return unknown()
		}
		// This transaction depends on the layouts it has used. A class it did
		// not use may have changed since the WAIF was last reconciled.
		layout := tx.usedWaifLayout(w.Class())
		if layout == nil {
			return unknown()
		}
		image := tx.waifs[w.WaifIdentity()]
		var bytes int
		switch {
		case image == nil || image.staged == nil:
			if live.Layout() != layout {
				return unknown()
			}
			bytes, ok = live.ShallowBytes(layout.OverflowSlots())
		case image.checkedClass != layout || len(image.projection) != 0 || live.Timestamp() != image.base.Timestamp():
			return unknown() // the published image merges two updates
		default:
			bytes, ok = types.WaifShallowBytes(image.staged, layout.OverflowSlots())
		}
		if !ok {
			return unknown() // it holds another WAIF
		}
		return bytes, true
	}, nil)
	return known && size <= limit
}

// usedWaifLayout returns the layout this transaction reconciled class's WAIFs
// with, or nil.
func (tx *StoreTxn) usedWaifLayout(class types.ObjID) *types.WaifLayout {
	for _, image := range tx.waifs {
		if image.checkedClass != nil && image.class() == class {
			return image.checkedClass
		}
	}
	return nil
}

// EditedValueBytesWithin checks a list insertion, list replacement or MapSet.
// index is None for insertion and the original subscript for replacement.
func (tx *StoreTxn) EditedValueBytesWithin(base, result, index, added types.Value, limit int) bool {
	if limit <= 0 || tx == nil || tx.direct || tx.meta == nil || len(tx.meta.quotaSizes) == 0 || !result.MayHoldFinalizable() {
		return tx.ValueBytesWithin(result, limit)
	}
	cache := tx.meta.quotaSizes
	key, _ := types.CollectionKey(base)
	parent := cache[key]
	if parent == nil || parent.cyclic {
		return tx.ValueBytesWithin(result, limit)
	}

	entry := &quotaCollectionEntry{
		size: parent.size, totalRefs: parent.totalRefs, minShare: -1,
		previous: parent, partial: parent.partial,
	}
	if base.Type() == types.TYPE_MAP {
		if !result.MapStorageMatchesTree() || !base.MapStorageMatchesTree() {
			return tx.ValueBytesWithin(result, limit)
		}
		if result.Len() > base.Len() {
			entry.size += types.MapEntryOverhead
			tx.adjustQuotaEntry(entry, index, 1)
		} else {
			// Equal map keys have the same size and WAIF identity.
			removed, _ := base.MapGet(index)
			tx.adjustQuotaEntry(entry, removed, -1)
		}
	} else if index != types.None {
		tx.adjustQuotaEntry(entry, base.Get(int(index.Int())), -1)
	}
	tx.adjustQuotaEntry(entry, added, 1)
	// Synchronizing a changed WAIF can itself invalidate the parent.
	if entry.cyclic || cache[key] != parent {
		return tx.ValueBytesWithin(result, limit)
	}
	if entry.partial {
		entry.previous = nil
	}
	if entry.size <= limit && entry.totalRefs > 0 {
		share := (limit - entry.size) / entry.totalRefs
		if parent.covers(share) {
			// The existing ceilings still cover every retained occurrence.
			// Only new references need a ceiling. Keep the looser of the
			// two bounds for the next edit, including edits of this branch.
			applied := quotaShare(share)
			for _, image := range entry.waifs {
				applyQuotaCeiling(image, applied)
			}
			entry.minShare = max(parent.minShare, applied)
		}
	}
	resultKey, _ := types.CollectionKey(result)
	cache[resultKey] = entry
	if entry.minShare >= 0 {
		return true
	}
	return tx.ValueBytesWithin(result, limit)
}

func (tx *StoreTxn) adjustQuotaEntry(entry *quotaCollectionEntry, value types.Value, sign int) {
	if !value.MayHoldFinalizable() {
		entry.size += sign * types.ValueBytes(value)
		return
	}
	part := tx.measureQuotaValue(value)
	entry.size += sign * part.size
	entry.totalRefs += sign * part.totalRefs
	entry.cyclic = entry.cyclic || part.cyclic
	if sign > 0 {
		entry.waifs = append(entry.waifs, part.waifs...)
	} else if part.totalRefs != 0 {
		entry.partial = true
	}
}

// ListBytesWithin reports whether an unspliced argument list's byte size is at
// most limit, recording quota-ceiling predicates on any WAIFs within it.
func (tx *StoreTxn) ListBytesWithin(args []types.Value, limit int) bool {
	if limit <= 0 {
		return true
	}
	hasFinalizable := false
	for i := range args {
		if args[i].MayHoldFinalizable() {
			hasFinalizable = true
			break
		}
	}
	if tx == nil || !hasFinalizable {
		return types.ListBytes(args) <= limit
	}
	if tx.direct {
		return types.ListBytesFor(args, tx.ValueBytes) <= limit
	}
	return tx.checkQuotaValues(args, types.ListVarOverhead, limit)
}

func (tx *StoreTxn) checkQuotaValues(values []types.Value, baseOverhead int, limit int) bool {
	totalSize := baseOverhead
	totalRefs := 0
	cyclic := false

	type quotaHit struct {
		entry *quotaCollectionEntry
		value types.Value
	}
	var hitBuf [4]quotaHit
	hitEntries := hitBuf[:0]
	var directBuf [4]*waifTxnImage
	directWaifs := directBuf[:0]

	var quotaCache map[types.CollectionSizeKey]*quotaCollectionEntry
	if tx.meta != nil {
		quotaCache = tx.meta.quotaSizes
	}

	for i := range values {
		v := values[i]
		if !v.MayHoldFinalizable() {
			totalSize += types.ValueBytes(v)
			continue
		}
		if v.Type() == types.TYPE_WAIF {
			image, class, _, errCode := tx.syncWaifProperties(v)
			if errCode != types.E_NONE || class == types.ObjNothing {
				totalSize += types.ValueBytes(v)
				continue
			}
			if sz, _, ok := image.waifShallowBytes(); ok {
				totalSize += sz
				totalRefs++
				directWaifs = append(directWaifs, image)
				continue
			}
			entry := tx.measureQuotaValue(v)
			totalSize += entry.size
			totalRefs += entry.totalRefs
			cyclic = cyclic || entry.cyclic
			directWaifs = append(directWaifs, entry.waifs...)
			continue
		}
		key, ok := types.CollectionKey(v)
		if !ok {
			totalSize += types.ValueBytes(v)
			continue
		}
		entry := quotaCache[key]
		if entry == nil {
			entry = tx.measureQuotaValue(v)
			if quotaCache == nil {
				meta := tx.ensureMeta()
				if meta.quotaSizes == nil {
					meta.quotaSizes = make(map[types.CollectionSizeKey]*quotaCollectionEntry)
				}
				quotaCache = meta.quotaSizes
			}
			quotaCache[key] = entry
		}
		totalSize += entry.size
		totalRefs += entry.totalRefs
		cyclic = cyclic || entry.cyclic
		hitEntries = append(hitEntries, quotaHit{entry, v})
	}

	if totalSize > limit || cyclic {
		for _, image := range directWaifs {
			image.readAll = true
		}
		for _, hit := range hitEntries {
			tx.applyQuotaEntry(hit.entry, hit.value, -2, -2)
		}
		return totalSize <= limit
	}
	if totalRefs == 0 {
		return true
	}
	share := (limit - totalSize) / totalRefs
	for _, hit := range hitEntries {
		tx.applyQuotaEntry(hit.entry, hit.value, share, quotaShare(share))
	}
	for _, image := range directWaifs {
		applyQuotaCeiling(image, share)
	}
	return true
}

func quotaShare(share int) int {
	if share >= 256 {
		// Reserve 25% of headroom so minor size variations in a loop
		// stay above minShare without re-walking every WAIF.
		return share - share/4
	}
	return share
}

func (entry *quotaCollectionEntry) covers(share int) bool {
	return entry.minShare == -2 || (entry.minShare >= 0 && share >= entry.minShare)
}

func (tx *StoreTxn) applyQuotaEntry(entry *quotaCollectionEntry, value types.Value, share, applied int) {
	if entry.covers(share) {
		return
	}
	if entry.partial {
		*entry = *tx.measureQuotaValue(value)
	}
	for block := entry; block != nil; block = block.previous {
		if block.covers(applied) {
			break
		}
		for _, image := range block.waifs {
			if applied == -2 {
				image.readAll = true
			} else {
				applyQuotaCeiling(image, applied)
			}
		}
		block.minShare = applied
	}
}

func (tx *StoreTxn) measureQuotaValue(v types.Value) *quotaCollectionEntry {
	var sizer types.ValueSizer
	entry := &quotaCollectionEntry{minShare: -1}
	record := func(image *waifTxnImage) {
		if image.listedBy != entry {
			image.listedBy = entry
			entry.waifs = append(entry.waifs, image)
		}
	}
	waifSize := func(w types.Value) (int, bool) {
		image, class, _, errCode := tx.syncWaifProperties(w)
		if errCode != types.E_NONE || class == types.ObjNothing {
			return 0, false
		}
		record(image)
		sz, _, ok := image.waifShallowBytes()
		return sz, ok
	}
	props := func(w types.Value) map[string]types.Value {
		image, class, _, errCode := tx.syncWaifProperties(w)
		if errCode != types.E_NONE || class == types.ObjNothing {
			return nil
		}
		record(image)
		return waifSizeProperties(image)
	}
	entry.size = sizer.BytesOnce(v, waifSize, props)
	entry.totalRefs, entry.cyclic = sizer.WaifRefs(), sizer.Cyclic()
	return entry
}

func applyQuotaCeiling(image *waifTxnImage, share int) {
	if image.readAll || image.whole {
		return
	}
	size, overflow, ok := image.waifShallowBytes()
	if !ok {
		// A WAIF that holds others is bounded in its own flat bytes. The WAIFs
		// it holds carry their own bounds, so with the same references the
		// measured total still fits.
		image.readRefs = true
		if image.staged != nil {
			size = types.WaifFlatBytes(image.staged, overflow)
		} else {
			size = image.base.FlatBytes(overflow)
		}
	}
	ceiling := size + share
	if !image.hasQuotaCeiling || ceiling < image.quotaCeiling {
		image.hasQuotaCeiling = true
		image.quotaCeiling = ceiling
		image.quotaOverflow = overflow
	}
}

func (tx *StoreTxn) SetWaifProperty(value types.Value, name string, next types.Value) types.ErrorCode {
	_, _, ec := tx.SwapWaifProperty(value, name, next)
	return ec
}

// SwapWaifProperty sets the override and returns its previous value and
// presence. A class default is never an override owned by the instance.
func (tx *StoreTxn) SwapWaifProperty(value types.Value, name string, next types.Value) (types.Value, bool, types.ErrorCode) {
	return tx.setWaifProperty(value, name, next, false)
}

// ReplaceWaifProperty writes name only when the WAIF already holds a value
// for it, and reports whether it did.
func (tx *StoreTxn) ReplaceWaifProperty(value types.Value, name string, next types.Value) (bool, types.ErrorCode) {
	_, held, ec := tx.setWaifProperty(value, name, next, true)
	return held, ec
}

func (tx *StoreTxn) setWaifProperty(value types.Value, name string, next types.Value, onlyHeld bool) (types.Value, bool, types.ErrorCode) {
	if tx == nil || tx.store == nil {
		return types.Value{}, false, types.E_INVARG
	}
	// Any task that holds the WAIF can read its properties, so the value
	// escapes as soon as it is written, whether or not this write commits.
	tx.store.MarkFinalizersEscaped(next)
	var image *waifTxnImage
	var ec types.ErrorCode
	if tx.direct {
		tx.store.mu.Lock()
		defer tx.store.mu.Unlock()
		image, ec = tx.waifImageLocked(value)
	} else {
		image, ec = tx.waifImage(value)
	}
	if ec != types.E_NONE {
		return types.Value{}, false, ec
	}
	if tx.live() {
		// A live caller need not have checked the class first.
		var class *Object
		if tx.direct {
			class = tx.store.liveObjectLocked(image.class())
		} else {
			class = tx.object(image.class())
		}
		if validLiveObject(class) {
			tx.reconcileWaif(image, class, tx.resolveWaifClass(class))
		}
	}
	current, held := image.currentProperty(name)
	if tx.diag != nil {
		tx.diag.access(waifResource(value, name), false)
	}
	if (!held && onlyHeld) || (held && current.Identical(next)) {
		// An elided write still depends on the value or absence it saw.
		image.observe(name)
		if tx.direct && image.staged != nil {
			tx.store.publishWaifLocked(image, tx.store.bumpClockLocked())
		}
		return current, held, types.E_NONE
	}
	if tx.diag != nil {
		tx.diag.access(waifResource(value, name), true)
	}
	// Replacing the full field supersedes any projected update.
	delete(image.projection, name)
	image.stage()
	image.staged[name] = next
	if !image.whole {
		lazySet(&image.fields, name, true)
	}
	tx.invalidateWaifSizes()
	if tx.direct {
		tx.store.publishWaifLocked(image, tx.store.bumpClockLocked())
	}
	return current, held, types.E_NONE
}

// waifMove is what a rename or delete of a class property does to WAIF
// values, which are keyed by the property name without its ":". to is empty
// when the value goes away: the property is deleted, or renamed to a name
// WAIFs do not have.
type waifMove struct{ from, to, name string }

// newWaifMove is false when from is not a WAIF property or the key stays.
func newWaifMove(from, to string) (waifMove, bool) {
	if !strings.HasPrefix(from, ":") {
		return waifMove{}, false
	}
	move := waifMove{from: propertyNameKey(from[1:])}
	if strings.HasPrefix(to, ":") {
		move.to = propertyNameKey(to[1:])
		move.name = to
	}
	return move, move.to != "" || move.from != move.to
}

// moveWaifProperties applies moves to image, whose staged properties the caller
// owns, as one substitution, so the moves of a swap of two names swap the
// values. The definitions keep their slots, so a value the WAIF has under
// another name stands too. renamed shares each layout's result between WAIFs.
func moveWaifProperties(image *waifTxnImage, moves []waifMove, renamed map[*types.WaifLayout]*types.WaifLayout) {
	image.whole = true
	values := make([]types.Value, len(moves))
	held := make([]bool, len(moves))
	for i, move := range moves {
		values[i], held[i] = image.staged[move.from]
		delete(image.staged, move.from)
	}
	for i, move := range moves {
		if held[i] && move.to != "" {
			image.staged[move.to] = values[i]
		}
	}
	layout, ok := renamed[image.layout]
	if !ok {
		names := make(map[string]string, len(moves))
		for _, move := range moves {
			names[move.from] = move.name
		}
		layout = image.layout.Renamed(names)
		renamed[image.layout] = layout
	}
	image.layout, image.checkedClass = layout, nil
}

// reconcileClassWaifs reconciles every live WAIF of objID and its descendant
// classes with its class, before a rename changes the definitions.
func (tx *StoreTxn) reconcileClassWaifs(objID types.ObjID) {
	classes, ec := tx.Descendants(objID, true)
	if ec != types.E_NONE {
		return
	}
	for _, id := range classes {
		class := tx.object(id)
		if !validLiveObject(class) {
			continue
		}
		layout := tx.resolveWaifClass(class)
		tx.visitClassWaifImages(id, func(image *waifTxnImage) {
			if !image.invalidClass && !image.base.InvalidClass() {
				tx.reconcileWaif(image, class, layout)
			}
		})
	}
}

func (tx *StoreTxn) visitClassWaifImages(class types.ObjID, visit func(*waifTxnImage)) {
	if !tx.locked {
		tx.store.mu.RLock()
		defer tx.store.mu.RUnlock()
	}
	tx.store.visitClassWaifs(class, func(_ types.WaifIdentity, value types.Value) {
		if image, ec := tx.waifImageLocked(value); ec == types.E_NONE {
			visit(image)
		}
	})
}

// moveWaifValues stages a rename of objID's
// property from on every live WAIF of objID and its descendant classes, so
// the value follows the name (Toast renames the WAIF propdefs in place,
// rename_waif_prop_recursively, db_properties.cc:233-249).
func (tx *StoreTxn) moveWaifValues(objID types.ObjID, from, to string) {
	move, ok := newWaifMove(from, to)
	if !ok {
		return
	}
	classes, ec := tx.Descendants(objID, true)
	if ec != types.E_NONE {
		return
	}
	renamed := make(map[*types.WaifLayout]*types.WaifLayout)
	for _, class := range classes {
		tx.visitClassWaifImages(class, func(image *waifTxnImage) {
			image.whole = true
			if image.staged == nil {
				if !image.base.HasProperties() {
					return
				}
				image.stage()
			}
			moveWaifProperties(image, []waifMove{move}, renamed)
		})
	}
}

// moveUnstagedWaifValuesLocked publishes this txn's renames of
// WAIF class properties, at ts, on the WAIFs it did not read: one another
// task published after this txn walked the class. The definitions are already
// published, so the live subtrees are this commit's.
func (tx *StoreTxn) moveUnstagedWaifValuesLocked(change *Change, ts uint64) {
	if tx.staged == nil || len(tx.staged.propertyRenames) == 0 {
		return
	}
	s := tx.store
	var moves map[types.ObjID][]waifMove
	add := func(definer types.ObjID, from, to string) {
		move, ok := newWaifMove(from, to)
		if !ok {
			return
		}
		classes := []types.ObjID{definer}
		seen := map[types.ObjID]bool{definer: true}
		for i := 0; i < len(classes); i++ {
			if obj := s.liveObjectLocked(classes[i]); obj != nil {
				for _, child := range obj.children.ids() {
					if !seen[child] {
						seen[child] = true
						classes = append(classes, child)
					}
				}
			}
		}
		for _, class := range classes {
			lazySet(&moves, class, append(moves[class], move))
		}
	}
	for key, rename := range tx.staged.propertyRenames {
		add(key.objID, rename.from, rename.to)
	}
	if len(moves) == 0 {
		return
	}
	renamed := make(map[*types.WaifLayout]*types.WaifLayout)
	for class, classMoves := range moves {
		clear(renamed)
		s.visitClassWaifs(class, func(identity types.WaifIdentity, value types.Value) {
			if _, read := tx.waifs[identity]; read {
				return
			}
			live, ok := value.WaifImageAt(s.waifs.domain, s.readTimestamp())
			if !ok {
				return
			}
			if live.HasProperties() {
				image := &waifTxnImage{value: value, base: live, layout: live.Layout()}
				image.stage()
				moveWaifProperties(image, classMoves, renamed)
				s.recordWaifPublication(image, ts)
				change.recordWaif(image)
			}
		})
	}
}

func (tx *StoreTxn) hasWaifWrites() bool {
	for _, image := range tx.waifs {
		if image.staged != nil {
			return true
		}
	}
	return false
}

func (tx *StoreTxn) validateWaifsLocked(first *types.ErrorCode) {
	for identity, image := range tx.waifs {
		live, ok := image.value.WaifImageAt(tx.store.waifs.domain, tx.store.readTimestamp())
		var field, reason string
		if ok {
			if live.Timestamp() == image.base.Timestamp() {
				continue
			}
			field, reason = image.fieldConflict(live, !tx.liveMutated)
			if reason == "" {
				continue
			}
		}
		c := ReadConflict{Kind: ConflictWaif, ObjID: types.ObjNothing, Name: identity.String(), Read: image.base.Timestamp(), Missing: !ok}
		if field != "" {
			name := types.NewStr(field)
			c.retryPart = &name
		}
		if ok {
			c.Live = live.Timestamp()
		}
		if tx.diag != nil {
			c.diag.detail = image.describeConflict(live, field, reason)
		}
		tx.noteConflict(first, types.E_INVARG, c)
	}
}

// waifHistoryEntry tracks one WAIF that still holds superseded images. due is
// the timestamp of the oldest image that supersedes another: a reader floor
// below it drops nothing, and one at or above it drops at least one image.
type waifHistoryEntry struct {
	identity types.WaifIdentity
	weak     types.WeakWaif
	due      uint64
}

// waifHistoryQueue is a container/heap ordered by due, so a floor advance
// visits only the histories it can prune.
type waifHistoryQueue []*waifHistoryEntry

func (q waifHistoryQueue) Len() int           { return len(q) }
func (q waifHistoryQueue) Less(i, j int) bool { return q[i].due < q[j].due }
func (q waifHistoryQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
}
func (q *waifHistoryQueue) Push(x any) {
	*q = append(*q, x.(*waifHistoryEntry))
}
func (q *waifHistoryQueue) Pop() any {
	old := *q
	n := len(old)
	entry := old[n-1]
	old[n-1] = nil
	*q = old[:n-1]
	return entry
}

// fieldConflict returns the first failed check. There may be other stale fields.
func (image *waifTxnImage) fieldConflict(live *types.WaifImage, allowReplay bool) (string, string) {
	if !image.base.SameStructure(live) {
		return "", "structure-changed"
	}
	if image.whole || image.readAll {
		return "", "whole-image"
	}
	if image.readRefs && !image.base.SameReferences(live) {
		return "", "references-changed"
	}
	if image.hasQuotaCeiling {
		liveBytes, ok := live.ShallowBytes(image.quotaOverflow)
		if !ok {
			if !image.readRefs {
				return "", "quota-nested-waif"
			}
			liveBytes = live.FlatBytes(image.quotaOverflow)
		}
		if liveBytes > image.quotaCeiling {
			return "", "quota-ceiling"
		}
	}
	for name := range image.fields {
		if image.projection[name] != nil {
			continue // the projected write is checked below
		}
		if image.base.FieldVersion(name) != live.FieldVersion(name) {
			return name, "field-version"
		}
	}
	// A projected read by itself has no entry in fields. Always check
	// that override independently of the other field dependencies.
	for name, st := range image.projection {
		if image.base.FieldVersion(name) == live.FieldVersion(name) {
			continue
		}
		if !allowReplay {
			return name, "replay-disabled"
		}
		if _, ok := image.projectedValue(live, st); !ok {
			return name, "projection-rejected"
		}
	}
	return "", ""
}

func (s *Store) publishWaifLocked(image *waifTxnImage, ts uint64) {
	s.recordWaifPublication(image, ts)
	if s.held != nil {
		s.held.waifs = append(s.held.waifs, ChangedWaif{Value: image.value, Image: image.base})
	}
	s.waifs.mu.Lock()
	defer s.waifs.mu.Unlock()
	floor := s.historyFloor()
	isolationprobe.Pause("waif/floor-sampled")
	s.pruneWaifHistoryLocked(floor)
}

func (image *waifTxnImage) writtenFields() map[string]bool {
	if image.whole {
		return nil
	}
	return image.fields
}

func (s *Store) recordWaifPublication(image *waifTxnImage, ts uint64) {
	// The identity claim (or exclusive publisher) serializes this image,
	// and the payload lock protects its history against concurrent pruning.
	// Do not hold the shared heap lock while cloning and merging fields.
	if image.prepared != nil {
		image.value.FinishWaifPublication()
		image.prepared = nil
	} else {
		image.value.PublishWaifFields(s.waifs.domain, ts, image.staged, image.layout, image.invalidClass || image.base.InvalidClass(), image.writtenFields())
	}
	// A boundary can carry reads of other projected fields past this commit.
	for name := range image.projection {
		image.observe(name)
	}
	for name := range image.fields {
		image.fields[name] = false
	}
	image.base, _ = image.value.WaifImageAt(s.waifs.domain, ts)
	image.projection = nil
	image.staged = nil
	// Advertise history before sampling the reader floor. A last reader that
	// deregisters after its shard was sampled must see pending work and prune
	// after this publication releases the history mutex, rather than miss cleanup.
	// An untracked WAIF held one image, so this publication is what it is due at.
	identity := image.value.WaifIdentity()
	s.waifs.mu.Lock()
	defer s.waifs.mu.Unlock()
	entry := s.waifs.history[identity]
	if entry == nil {
		entry = &waifHistoryEntry{identity: identity, due: ts}
		lazySet(&s.waifs.history, identity, entry)
		heap.Push(&s.waifs.queue, entry)
	}
	entry.weak = image.value.WeakWaif()
	s.advertiseWaifHistoryLocked()
}

func (s *Store) advertiseWaifHistoryLocked() {
	due := uint64(0)
	if len(s.waifs.queue) != 0 {
		due = s.waifs.queue[0].due
	}
	s.waifs.due.Store(due)
	s.waifs.pending.Store(due != 0)
}

// pruneWaifHistory avoids the history mutex when the reader floor is below
// every tracked history's due timestamp, so there is no image it could drop.
// Most releases leave an older reader live; seeing one below due proves the
// floor has not reached it, without the floor scan's exclusive lock.
func (s *Store) pruneWaifHistory() {
	due := s.waifs.due.Load()
	if due == 0 || s.clock.Load() < due {
		return
	}
	if oldest, live := s.oldestLiveReadTS(); live && oldest < due {
		return
	}
	s.waifs.mu.Lock()
	defer s.waifs.mu.Unlock()
	if due := s.waifs.due.Load(); due != 0 && s.clock.Load() >= due {
		s.pruneWaifHistoryLocked(s.historyFloor())
	}
}

// pruneWaifHistoryLocked visits the histories due at the current floor and no
// others. A history that keeps superseded images is due again above the floor.
func (s *Store) pruneWaifHistoryLocked(floor uint64) {
	for len(s.waifs.queue) != 0 && s.waifs.queue[0].due <= floor {
		entry := s.waifs.queue[0]
		s.waifs.pruneVisits++
		due, retained := uint64(0), false
		if value, alive := entry.weak.Value(); alive {
			due, retained = value.PruneWaifImages(s.waifs.domain, floor)
		}
		if retained {
			entry.due = due
			heap.Fix(&s.waifs.queue, 0)
		} else {
			heap.Pop(&s.waifs.queue)
			delete(s.waifs.history, entry.identity)
		}
	}
	s.advertiseWaifHistoryLocked()
}

// VisitWaifValues includes private and historical values in task root capture.
func (tx *StoreTxn) VisitWaifValues(visit func(types.Value)) {
	if tx == nil || tx.direct || tx.released.Load() {
		return
	}
	for _, image := range tx.waifs {
		visit(image.value)
		image.base.VisitValues(visit)
		for _, value := range image.staged {
			visit(value)
		}
	}
}

// VisitPrivatePropertyValues visits every property value only this
// transaction holds: the writes it has staged and not yet published, on
// numbered and anonymous objects alike, and its anonymous read images,
// which may outlive their retired identity. The owner
// goroutine must not be using the transaction meanwhile.
func (tx *StoreTxn) VisitPrivatePropertyValues(visit func(types.Value)) {
	if tx == nil || tx.direct || tx.released.Load() {
		return
	}
	for _, write := range tx.propertyWrites {
		visit(write.prop.value)
	}
	if tx.staged != nil {
		for _, define := range tx.staged.propertyDefines {
			visit(define.prop.value)
		}
		for id := range tx.staged.reseeded {
			visitFinalizableProperties(tx.objects.value(id), visit)
		}
	}
	for _, obj := range tx.objects.all {
		if obj != nil && obj.anonymous {
			visitFinalizableProperties(obj, visit)
		}
	}
}

// VisitSnapshotHistoryValues visits the superseded images served to this reader.
func (tx *StoreTxn) VisitSnapshotHistoryValues(visit func(types.Value)) {
	if tx != nil && tx.store != nil {
		tx.store.VisitSnapshotHistoryValues([]*StoreTxn{tx}, visit)
	}
}

// VisitSnapshotHistoryValues visits each revision served to parked readers
// once. A revision kept only for a different reader is not a finalization root.
func (s *Store) VisitSnapshotHistoryValues(txns []*StoreTxn, visit func(types.Value)) {
	times := make([]uint64, 0, len(txns))
	for _, tx := range txns {
		if tx != nil && tx.store == s && !tx.direct && !tx.released.Load() {
			times = append(times, tx.readTS)
		}
	}
	if len(times) == 0 {
		return
	}
	slices.Sort(times)
	times = slices.Compact(times)
	var served []*Object
	s.mu.RLock()
	for id, head := range s.history.heads {
		// Walk readers newest first, in the same order as the revisions.
		// Those at or above the current version see the live object.
		end := len(times)
		if live := s.loadImage(id); live != nil {
			end, _ = slices.BinarySearch(times, objectVersion(live))
		}
		for rev := head; rev != nil && end > 0; rev = rev.older.Load() {
			if rev.ts > times[end-1] {
				continue
			}
			if rev.obj != nil {
				served = append(served, rev.obj)
			}
			for end > 0 && times[end-1] >= rev.ts {
				end--
			}
		}
	}
	s.mu.RUnlock()
	// History images are immutable.
	for _, obj := range served {
		visitFinalizableProperties(obj, visit)
	}
}

// VisitFinalizablePropertyValues reads the references released by recycle.
// The object property version covers both changes to stored values and
// overrides of previously empty slots, including ones we skip entirely.
func (tx *StoreTxn) VisitFinalizablePropertyValues(objID types.ObjID, visit func(types.Value)) types.ErrorCode {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	tx.markPropertyScan(objID, obj)
	visitFinalizableProperties(obj, visit)
	return types.E_NONE
}

// VisitSubtreeFinalizableValues visits the committed property values of an
// object and its descendants that may hold a WAIF or an anonymous object. A
// change of parents can drop any of them with the property it belongs to.
func (s *Store) VisitSubtreeFinalizableValues(objID types.ObjID, visit func(types.Value)) {
	var images []*Object
	s.mu.RLock()
	subtree, _ := inheritanceSubtree(objID, s.liveObjectLocked)
	for _, id := range subtree {
		if obj := s.liveObjectLocked(id); obj != nil {
			images = append(images, obj)
		}
	}
	s.mu.RUnlock()
	// The images are immutable, and visit may take the engine's locks.
	for _, obj := range images {
		visitFinalizableProperties(obj, visit)
	}
}

func visitFinalizableProperties(obj *Object, visit func(types.Value)) {
	for _, prop := range obj.properties.stored() {
		if prop.value.MayHoldFinalizable() {
			visit(prop.value)
		}
	}
}
