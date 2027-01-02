package store

import (
	"slices"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/internal/publication"
	"github.com/MongooseMoo/barn/types"
)

// store_cow.go — the commit applier: copy-on-write publication of a
// transaction's staged writes.
//
// A published *Object is IMMUTABLE. Every commit and flush gathers its
// staged writes by object (writesByObject), takes ownership of a private image
// or clones the latest one, applies all of that object's writes in one fixed
// order (applyHeadWrites, then applyTailWrites) and publishes the clone
// (publishStagedLocked). Each object gets one image per commit timestamp, and
// history keeps the image it replaced. Anonymous objects have separate slots.
// The direct transaction's writes go through the same applier (writeNow). The
// coarse store operations that have no transaction form (recycle, renumber) republish a fresh clone and mutate that under
// store.mu.Lock — see republishForMutation.
//
// Coherence:
//   - A commit holds store.mu.RLock (shared) + commitMu, or store.mu.Lock
//     (exclusive) when its task mutated the live store (Commit).
//     RLock excludes Lock, so a shared-lock
//     publisher and ANY exclusive writer are mutually exclusive.
//   - Plain value commits lock the slots that can change, sharing read-only
//     dependencies. Other operations take the structural barrier exclusively.
//   - A commit's timestamp becomes the clock only after all its images are
//     published, so a snapshot sees all of a commit or none of it.
//   - Readers (raw Store.* and the txn clone path) hold store.mu.RLock and Load the
//     slot pointer once, then read FROZEN fields of an immutable image. A publisher
//     stores a NEW image and never touches the old one the reader is reading — no
//     race.

// objectWrites is one object's staged writes, gathered from the transaction's
// write maps so a commit applies all of them to one image of the object.
type objectWrites struct {
	id              types.ObjID
	created         *Object // creation-time base, when this txn created the object
	scalar          objectScalarWrite
	hasScalar       bool
	relationship    objectRelationshipWrite
	hasRelationship bool
	defDeletes      []string
	defines         []propertyDefine   // in the object's property order
	props           []propertyWriteKey // read at apply time: the map-key rebase rewrites values
	propDeletes     []string
	verbs           []verbIDWrite
	verbEdits       []verbListEdit // in staged order
	recycle         bool
	reseeded        bool // publish the property table of the txn's view
	// propShape is set by applyTailWrites when a value write changes where a
	// property walk stops on this object: it adds a slot or flips one's clear
	// flag, which moves the property memo's shape clock (publishStagedLocked).
	propShape bool
	refsDirty bool // this object's direct references may have changed

	// img is the image the commit builds and publishes; old is the published
	// image it replaces (nil for a created object).
	img, old    *Object
	publication *publication.Record
}

type verbIDWrite struct {
	id uint64
	verbWrite
}

// writeSet holds one objectWrites per object a commit publishes an image for.
// The entries are values in one slice, found by a linear scan until there are
// more than objIDSetLinearMax of them and by an index map after that. A pointer
// from get or at is valid until the next at adds an entry.
type writeSet struct {
	entries []objectWrites
	index   map[types.ObjID]int
	// joined holds the image of each object a store-side walk changed that has
	// no staged write of its own (commitImages.own). Its ids are disjoint from
	// the entries'.
	joined map[types.ObjID]joinedImage
	// change is what publishStagedLocked published, for its caller to deliver
	// (recordPublished). It is nil without a recorder.
	change *Change
}

type joinedImage struct {
	img       *Object
	refsDirty bool
}

func (ws *writeSet) find(id types.ObjID) int {
	if ws.index != nil {
		if i, ok := ws.index[id]; ok {
			return i
		}
		return -1
	}
	for i := range ws.entries {
		if ws.entries[i].id == id {
			return i
		}
	}
	return -1
}

// get returns id's entry, or nil.
func (ws *writeSet) get(id types.ObjID) *objectWrites {
	if i := ws.find(id); i >= 0 {
		return &ws.entries[i]
	}
	return nil
}

// at returns id's entry, adding an empty one if there is none.
func (ws *writeSet) at(id types.ObjID) *objectWrites {
	if i := ws.find(id); i >= 0 {
		return &ws.entries[i]
	}
	ws.entries = append(ws.entries, objectWrites{id: id})
	n := len(ws.entries)
	switch {
	case ws.index != nil:
		ws.index[id] = n - 1
	case n > objIDSetLinearMax:
		ws.index = make(map[types.ObjID]int, 2*n)
		for i := range ws.entries {
			ws.index[ws.entries[i].id] = i
		}
	}
	return &ws.entries[n-1]
}

func (ws *writeSet) len() int { return len(ws.entries) }

// stagedEntries counts the entries in the staged write maps, an upper bound on
// the objects a commit publishes.
func (tx *StoreTxn) stagedEntries() int {
	n := len(tx.propertyWrites)
	if tx.staged != nil {
		n += tx.staged.stagedEntries()
	}
	return n
}

// writesByObject gathers the staged writes by the object they change: one entry
// for every object the commit publishes an image for. The entries are reserved
// once: no more than the staged entries, and past objIDSetLinearMax no more than
// the objects the txn viewed, so many writes to one object reserve few entries.
func (tx *StoreTxn) writesByObject() writeSet {
	reserve := min(tx.stagedEntries(), max(objIDSetLinearMax, tx.objects.len()))
	writes := writeSet{entries: make([]objectWrites, 0, reserve)}
	at := writes.at
	if st := tx.staged; st != nil {
		for id, base := range st.createdObjects {
			at(id).created = base
		}
		for id, write := range st.scalarWrites {
			w := at(id)
			w.scalar, w.hasScalar = write, true
		}
		for id, write := range st.relationshipWrites {
			w := at(id)
			w.relationship, w.hasRelationship = write, true
		}
		for key, actualName := range st.propertyDefinitionDeletes {
			w := at(key.objID)
			w.defDeletes = append(w.defDeletes, actualName)
		}
		// The renames stay in tx.staged.propertyRenames (renamesOf): a field here would
		// grow every entry of every commit.
		for key := range st.propertyRenames {
			at(key.objID)
		}
		for id, defs := range tx.propertyDefinesByObject() {
			at(id).defines = defs
		}
		for key, actualName := range st.propertyDeletes {
			w := at(key.objID)
			w.propDeletes = append(w.propDeletes, actualName)
		}
		for key, write := range st.verbWrites {
			if write.added && !write.hasCode && write.info == nil && write.args == nil {
				continue // its verbEdits entry adds it as it is
			}
			w := at(key.objID)
			w.verbs = append(w.verbs, verbIDWrite{key.id, write})
		}
		for _, edit := range st.verbEdits {
			w := at(edit.objID)
			w.verbEdits = append(w.verbEdits, edit)
		}
		for id, recycle := range st.recycleWrites {
			at(id).recycle = recycle
		}
		for id := range st.reseeded {
			at(id).reseeded = true
		}
	}
	for key := range tx.propertyWrites {
		w := at(key.objID)
		w.props = append(w.props, key)
	}
	return writes
}

// onlyReseeded reports whether w changes nothing but inherited slots.
func (w *objectWrites) onlyReseeded() bool {
	return w.reseeded && w.created == nil && !w.hasScalar && !w.hasRelationship && !w.recycle &&
		len(w.defDeletes)+len(w.defines)+len(w.props)+len(w.propDeletes)+len(w.verbs)+len(w.verbEdits) == 0
}

// Take over the transaction's existing COW image for a plain property
// update, or for an object whose inherited slots alone changed. A later update to any facet requires a fresh merge against live.
// A changed clear flag or a replaced reference needs the original slot in
// applyTailWrites, so leave those, map rebases and structural edits to it.
func (tx *StoreTxn) takePropertyImage(w *objectWrites) bool {
	if tx.staged != nil && (!w.onlyReseeded() || len(tx.renamesOf(w.id)) != 0) || len(tx.mapKeys) != 0 || !tx.singleSnapshot() ||
		tx.owned[w.id] != facetObject|facetProperties {
		return false
	}
	live := tx.store.liveObjectLocked(w.id)
	if objectVersion(live) > tx.readTS {
		return false
	}
	for _, key := range w.props {
		pw := tx.propertyWrites[key]
		if !pw.hasOrig || pw.orig.clear != pw.prop.clear || pw.orig.value.MayHoldFinalizable() {
			return false
		}
	}
	w.old, w.img = live, tx.objects.value(w.id)
	// Subsequent writes on this transaction must copy again. The cached
	// write pointers are discarded by clearStagedWrites before returning.
	delete(tx.owned, w.id)
	return true
}

// ownImage gives w an image of id that this commit may change: the detached
// created base with every version at ts, or a clone of the published
// image, which w.old keeps for history. Images
// detach only collections the commit can edit in place. Relationship deltas
// build replacement lists, and a recycle replaces the discarded collections.
func (s *Store) ownImage(id types.ObjID, w *objectWrites, ts uint64, renames []propertyRename, walkProperties bool) {
	if w.created != nil {
		// Publication starts after all fallible checks and consumes the staged
		// writes. The transaction's read-your-writes image is a separate object.
		w.img = w.created
		stampObjectAll(w.img, ts)
		return
	}
	live := s.liveObjectLocked(id)
	w.old = live
	img := *live
	if walkProperties || len(w.props)+len(w.defines)+len(w.defDeletes)+len(w.propDeletes)+len(renames) > 0 {
		img.properties = live.properties.clone()
	}
	if len(w.defines)+len(renames) > 0 {
		img.propOrder = slices.Clone(live.propOrder)
	}
	if len(w.verbs)+len(w.verbEdits) > 0 {
		img.verbList = sharedVerbList(live.verbList)
	}
	w.img = &img
}

// applyPropertyDeletes removes from img the published inherited slots whose
// definition the transaction deleted or renamed. The caller applies it before
// anything the transaction then put under those names: a definition, a renamed
// slot or a new inherited slot.
func applyPropertyDeletes(img *Object, w *objectWrites, ts uint64) {
	for _, actualName := range w.propDeletes {
		if key, prop, ok := img.properties.find(actualName); ok && !prop.defined {
			w.refsDirty = w.refsDirty || prop.value.MayHoldFinalizable()
			img.properties.remove(key)
		}
		stampObjectProperties(img, ts)
	}
}

// applyHeadWrites applies w's scalar, relationship and property-definition
// writes, and renames (the property renames staged on w's object), to img,
// which the caller owns. Inherited slots leave first, so a definition can take
// the name of one. Definition deletes go next, so a delete-then-redefine
// of one name replaces the definition and keeps its order; renames go before
// defines, so a name a rename gives up can be defined again.
func applyHeadWrites(img *Object, w *objectWrites, renames []propertyRename, ts uint64) {
	if w.hasScalar {
		if w.scalar.nameSet {
			img.setName(w.scalar.name)
		}
		if w.scalar.ownerSet {
			img.owner = w.scalar.owner
		}
		if w.scalar.flagsSet {
			if img.flags.Has(FlagInvalid) != w.scalar.flags.Has(FlagInvalid) {
				w.refsDirty = true
			}
			img.flags, img.playerSince = w.scalar.flags, w.scalar.playerSince
		}
		img.scalarVersion = ts
	}
	if w.hasRelationship {
		rel := w.relationship
		if rel.locationSet {
			img.location = rel.location
		}
		if rel.lastMoveSet {
			if img.lastMove.MayHoldFinalizable() || rel.lastMove.MayHoldFinalizable() {
				w.refsDirty = true
			}
			img.lastMove = rel.lastMove
		}
		// The deltas apply to the image being replaced, not to the snapshot the
		// task read, so two moves into one room each keep the other's edit.
		if len(rel.contentsDeltas) > 0 {
			img.contents = rel.applyContents(img.contents)
		}
		if len(rel.childrenDeltas) > 0 {
			img.children = img.children.apply(rel.childrenDeltas)
			img.childrenVersion = ts
		}
		for _, d := range rel.anonymousDeltas {
			img.anonymousChildren.edit(d)
		}
		if rel.parentsSet {
			img.parents = rel.parents
			// A verb or property walk that scanned img went on to its parents;
			// its scan mark is what fails the walker's commit.
			stampObjectParents(img, ts)
			stampObjectVerbs(img, ts)
			stampObjectProperties(img, ts)
		}
		img.relationshipVersion = ts
	}
	applyPropertyDeletes(img, w, ts)
	for _, actualName := range w.defDeletes {
		if key, _, ok := img.properties.find(actualName); ok {
			img.properties.remove(key)
		}
		// propOrder keeps display case, so its entry goes case-insensitively.
		img.propOrder = removeStringFold(img.propOrder, actualName)
		if img.propDefsCount > 0 {
			img.propDefsCount--
		}
		stampObjectProperties(img, ts)
	}
	if len(renames) > 0 {
		renameSlots(img, renames, false, ts)
		stampObjectProperties(img, ts)
	}
	for _, def := range w.defines {
		prop := def.prop
		prop.defined = true
		prop.clear = false
		prop.version = ts
		img.properties.put(propertyNameKey(def.name), prop)
		pos := min(img.propDefsCount, len(img.propOrder))
		img.propOrder = append(img.propOrder, "")
		copy(img.propOrder[pos+1:], img.propOrder[pos:])
		img.propOrder[pos] = def.name
		img.propDefsCount++
		stampObjectProperties(img, ts)
	}
}

// applyTailWrites applies w's property values, verb edits and recycle to img,
// which the caller owns. A replaced value matters as much as the new one when
// deciding whether to refresh this object's direct references.
func (tx *StoreTxn) applyTailWrites(img *Object, w *objectWrites, ts uint64, refsDirty bool) bool {
	if w.reseeded {
		refsDirty = tx.publishReseededSlots(img, w, ts) || refsDirty
	}
	for _, writeKey := range w.props {
		write := tx.propertyWrites[writeKey]
		key, prop, ok := img.properties.find(write.name)
		refsDirty = refsDirty || write.prop.value.MayHoldFinalizable() || (ok && prop.value.MayHoldFinalizable())
		if ok {
			if prop.clear != write.prop.clear {
				// An override onto a clear inherited slot, or clear_property: a
				// walk through this object now stops elsewhere.
				w.propShape = true
			}
			if prop.defined != write.prop.defined {
				img.propertyShapeVersion = ts
				w.propShape = true
			}
			prop.value = write.prop.value
			prop.owner = write.prop.owner
			prop.perms = write.prop.perms
			prop.clear = write.prop.clear
			prop.defined = write.prop.defined
			prop.version = ts
			img.properties.put(key, prop)
		} else {
			// A new slot keeps the staged clear flag: an override stages
			// clear=false, while the inherited slot a define stages for each
			// descendant is clear, so reads fall through to the definition.
			prop := write.prop
			prop.version = ts
			img.properties.put(propertyNameKey(write.name), prop)
			// A new slot changes which ancestry walks fall through this object.
			img.propertyShapeVersion = ts
			w.propShape = true
		}
		img.propertyVersion = ts
	}
	for _, edit := range w.verbEdits {
		if edit.added != nil {
			edit.added.version = ts
		}
		edit.apply(img)
		img.verbVersion = ts
	}
	reindex := len(w.verbEdits) > 0
	for i := range w.verbs {
		// A commit's preflight found the verb; a renumber replay
		// (ApplyStagedObjectWrites) can meet a live image without it.
		write := &w.verbs[i]
		if index := img.verbPosition(write.id); index >= 0 {
			verb := ownVerbAt(img, index)
			write.apply(verb)
			verb.version = ts
			img.verbVersion = ts
			reindex = reindex || write.info != nil
		}
	}
	if reindex {
		// The transaction's view has the same verbs under the same names: each
		// edit marked the list it read, and the commit validated that.
		if view := tx.objects.value(w.id); view != nil && view != img && view.verbIdx != nil && view.verbIdx.n == len(img.verbList) {
			img.verbIdx = view.verbIdx
		} else {
			img.rebuildVerbIndex()
		}
	}
	if w.recycle {
		// The tombstone goes last and overrides the object's own writes; its
		// edges on other objects were staged as their relationship deltas.
		img.contents = objectContents{}
		img.location = types.ObjNothing
		img.properties = newPropTable()
		img.recycled = true
		img.flags = img.flags.Set(FlagRecycled | FlagInvalid)
		stampObjectAll(img, ts)
	}
	return refsDirty
}

// publishReseededSlots gives img, which already has w's definition changes, the
// property table of the transaction's view. Validation found the object's
// properties as the transaction read them, so the view holds every slot; those
// the transaction changed get version ts. It reports whether a value that may
// hold a reference came or went.
func (tx *StoreTxn) publishReseededSlots(img *Object, w *objectWrites, ts uint64) bool {
	view := tx.objects.value(w.id)
	old, slots := img.properties, view.properties
	if img == view { // takePropertyImage
		old = w.old.properties
	}
	// The view gives its table away. A later write of the transaction copies it.
	delete(tx.owned, w.id)
	refs := false
	for _, prop := range old.stored() {
		refs = refs || prop.value.MayHoldFinalizable()
	}
	version := func(key string, prop Property) uint64 {
		refs = refs || prop.value.MayHoldFinalizable()
		if prop.version != slotRewritten {
			if before, ok := old.lookup(key); ok && prop.version == before.version {
				return prop.version
			}
		}
		return ts
	}
	if slots.sharesBase(old) {
		slots.restamp(version)
	} else {
		for key, prop := range slots.all() {
			if v := version(key, prop); v != prop.version {
				prop.version = v
				slots.put(key, prop)
			}
		}
	}
	img.properties = slots
	stampObjectProperties(img, ts)
	w.propShape = true
	return refs
}

// commitImages serves the store-side walk a commit holding store.mu.Lock runs:
// the walk reads the images the commit is building, and an object the commit
// does not write yet joins it in writes.joined, so it too is published once.
type commitImages struct {
	s        *Store
	writes   *writeSet
	ts       uint64
	joinHint int // sizes writes.joined when the walk first joins an object
}

func (c commitImages) view(id types.ObjID) *Object {
	if w := c.writes.get(id); w != nil {
		return w.img
	}
	if joined, ok := c.writes.joined[id]; ok {
		return joined.img
	}
	return c.s.liveObjectLocked(id)
}

// creates reports whether the commit creates id. The inheritance walks leave
// such an object's slots alone: it was created with the slots its transaction
// saw, which staged every later change to them.
func (c commitImages) creates(id types.ObjID) bool {
	w := c.writes.get(id)
	return w != nil && w.created != nil
}

// Live inheritance adds clear slots and moves existing values. Only
// removing or replacing an override can drop a direct reference.
func (c commitImages) own(obj *Object, dropsRef bool) *Object {
	if w := c.writes.get(obj.id); w != nil {
		w.refsDirty = w.refsDirty || dropsRef
		return w.img
	}
	if joined, ok := c.writes.joined[obj.id]; ok {
		if dropsRef && !joined.refsDirty {
			joined.refsDirty = true
			c.writes.joined[obj.id] = joined
		}
		return joined.img
	}
	var w objectWrites
	c.s.ownImage(obj.id, &w, c.ts, nil, true)
	if c.writes.joined == nil {
		c.writes.joined = make(map[types.ObjID]joinedImage, c.joinHint)
	}
	c.writes.joined[obj.id] = joinedImage{img: w.img, refsDirty: dropsRef}
	return w.img
}

// publishStagedLocked publishes one image per written object, and the staged
// WAIF images, at ts. It advances the visible cut past earlier complete
// publications and invalidates the memos the commit changed. The caller holds
// store.mu.Lock, or store.mu.RLock and commitMu, and has validated and
// preflighted writes, and then delivers the change left in writes
// (recordPublished).
//
// A define, definition delete or rename changes the definer's image. A snapshot
// txn staged each inheriting descendant's slot as its own write when it walked
// the definer's children; the writeNow writer stages the definer's write only. With
// walkLive, which only a caller holding store.mu.Lock may pass, the store walks
// the children as they are now and gives each descendant its slot, or takes it
// away: an unvalidated flush can meet a child that joined after staging, and the
// writer staged no descendant. A descendant with no staged write joins
// writes.joined. That walk runs before the property writes, so a staged write to
// a descendant's slot still lands last.
func (tx *StoreTxn) publishStagedLocked(writes *writeSet, ts uint64, walkLive bool, parallel []slotClaim) bool {
	s := tx.store
	st := tx.staged
	dirtyHolders := 0
	verbShapeDirty := st != nil && (len(st.verbWrites) > 0 || len(st.verbEdits) > 0)
	// A definition change, or a slot deleted, moves where some property walk
	// stops; so do the per-object events found below.
	propShapeDirty := st != nil && len(st.propertyDefines)+len(st.propertyDefinitionDeletes)+len(st.propertyRenames)+len(st.propertyDeletes) > 0
	// The live inheritance walk may touch a staged descendant even when its
	// own writes leave its properties alone.
	walkProperties := walkLive && st != nil && len(st.propertyDefines)+len(st.propertyDefinitionDeletes)+len(st.propertyRenames) > 0
	for i := range writes.entries {
		w := &writes.entries[i]
		if !walkLive && tx.takePropertyImage(w) {
			continue
		}
		renames := tx.renamesOf(w.id)
		s.ownImage(w.id, w, ts, renames, walkProperties)
		applyHeadWrites(w.img, w, renames, ts)
	}
	if walkProperties {
		images := commitImages{s: s, writes: writes, ts: ts}
		// Each definer's own children are the least the walk can join.
		for key := range st.propertyDefinitionDeletes {
			if definer := images.view(key.objID); definer != nil {
				images.joinHint += definer.children.len()
			}
		}
		for key := range st.propertyDefines {
			if definer := images.view(key.objID); definer != nil {
				images.joinHint += definer.children.len()
			}
		}
		for key := range st.propertyRenames {
			if definer := images.view(key.objID); definer != nil {
				images.joinHint += definer.children.len()
			}
		}
		changes := definitionChanges{images: images, changed: make(map[propertyWriteKey]bool)}
		for key, actualName := range st.propertyDefinitionDeletes {
			s.removeInheritedPropertyLocked(changes, key.objID, actualName, ts)
			changes.set(key.objID, key.name, false)
		}
		for i := range writes.entries {
			id := writes.entries[i].id
			if renames := tx.renamesOf(id); len(renames) > 0 {
				s.renameInheritedPropertiesLocked(changes, id, renames, ts)
				changes.setRenamed(id, renames, true)
			}
		}
		for key, def := range st.propertyDefines {
			s.propagatePropertyToDescendantsLocked(changes, key.objID, def.name, def.prop, ts)
			changes.set(key.objID, key.name, true)
		}
	}
	for i := range writes.entries {
		w := &writes.entries[i]
		id := w.id
		w.refsDirty = tx.applyTailWrites(w.img, w, ts, w.refsDirty || w.recycle || len(w.defines)+len(w.defDeletes) > 0)
		if w.refsDirty {
			dirtyHolders++
		}
		// A slot added or its clear flag flipped, a numbered object recycled
		// (walks through it now skip it) or created (a walk may name it as a
		// parent it skipped while the id held nothing).
		numberedCreation := w.created != nil && !w.created.anonymous
		validityChanged := w.old != nil && validLiveObject(w.old) != validLiveObject(w.img)
		if w.propShape || validityChanged || numberedCreation {
			propShapeDirty = true
		}
		if numberedCreation || validityChanged || w.relationship.parentsSet {
			verbShapeDirty = true
		}
		if w.created != nil {
			// A reset may have rewound highWater since this transaction
			// allocated the ID. Reserve the published number again.
			casMaxID(&s.ids.highWater, id)
			casMaxID(&s.ids.max, id)
			w.old = s.load(id)
		}
	}
	if parallel != nil {
		ts = tx.publishValues(writes, ts, parallel)
	}
	trimNumberedHistory := s.publishObjectImages(writes, ts)
	if s.recording() {
		writes.change = &Change{Clock: ts, Steps: 1}
		s.recordObjects(writes.change, writes)
	}
	if tx.diag != nil {
		tx.notePublishedObjects(writes, ts)
	}
	// Each WAIF guards its own images with its own mutex. The store's WAIF history
	// mutex serializes publication bookkeeping with pruning. A
	// publication that changes a WAIF's references advances types.WaifGraphEpoch
	// itself; it leaves the WAIFs that object properties hold, which
	// waifRoots.epoch tracks, alone.
	tx.moveUnstagedWaifValuesLocked(writes.change, ts)
	for _, image := range tx.waifs {
		if image.staged != nil {
			if tx.diag != nil {
				tx.notePublishedWAIF(image, ts)
			}
			s.recordWaifPublication(image, ts)
			writes.change.recordWaif(image)
		}
	}
	tx.visitCreatedWaifs(func(w types.Value) { s.RegisterWaif(w.Class(), w) })
	// Stamp both resolution memos before making these images visible to new
	// snapshots. Otherwise a snapshot could use a memo entry from the previous
	// images to resolve against the new images. A snapshot just below ts that
	// already used an entry answered correctly for itself and fails validation
	// if it commits.
	if propShapeDirty {
		s.props.shapeChangeTS.Store(ts)
	}
	if verbShapeDirty {
		s.dispatch.shapeChangeTS.Store(ts)
	}
	if parallel == nil {
		if isolationprobe.Fault("commit-exclusion") {
			s.clock.Prepare().Publish(ts)
		} else {
			s.lastGap.Store(ts)
			s.clock.Store(ts)
		}
	}
	if !walkLive && verbShapeDirty {
		isolationprobe.Pause("commit/verb-shape-visible")
	}

	for _, joined := range writes.joined {
		if joined.refsDirty {
			dirtyHolders++
		}
	}
	if dirtyHolders > 0 {
		// The index first, then the epoch, after the publishes, so a scan that
		// read the old epoch before they landed can never memoize a root set
		// missing these values.
		// A publication made under this transaction's exclusive grant is
		// tentative for the finalizer tags it reaches (FinalizerTag.NotePublished),
		// unless the inheritance walk copied values into descendants the index
		// does not track: then every publication here is a plain escape.
		grantSeq := uint64(0)
		if tx.gateExempt && len(writes.joined) == 0 && tx.meta != nil {
			grantSeq = tx.meta.grantSeq
		}
		// The index tracks numbered holders only. Whatever an anonymous object
		// written here holds is readable by every task that holds it.
		var inline [4]directRefHolder
		holders := slices.Grow(inline[:0], dirtyHolders)
		prepare := func(img *Object) {
			if img.anonymous {
				for _, prop := range img.properties.all() {
					s.MarkFinalizersEscaped(prop.value)
				}
			}
			holders = append(holders, s.directRefHolder(img.id))
		}
		for i := range writes.entries {
			if w := &writes.entries[i]; w.refsDirty {
				prepare(w.img)
				isolationprobe.Pause("commit/direct-ref-holder-prepared")
			}
		}
		for _, joined := range writes.joined {
			if joined.refsDirty {
				prepare(joined.img)
			}
		}
		s.publishDirectRefs(holders, grantSeq)
		s.noteWaifRootsChanged()
	}
	if tx.diag != nil {
		tx.registerWritersLocked()
	}
	tx.clearStagedWrites()
	// Direct writes and live flushes have no shared commit mutex.
	if walkLive {
		tx.pruneAfterPublication(writes, trimNumberedHistory)
	}
	return trimNumberedHistory
}

// Install every candidate before competing for a timestamp. The clock CAS
// publishes all of them together. Until it succeeds, readers cannot inspect
// the proposed versions, so a lost race only requires restamping the writes.
// Claims protect the validation result and the old images throughout.
func (tx *StoreTxn) publishValues(writes *writeSet, ts uint64, claims []slotClaim) uint64 {
	s := tx.store
	record := s.clock.Prepare()
	for i := range writes.entries {
		w := &writes.entries[i]
		w.publication = record
		s.dir.slot(w.id).pending.Store(w)
		if i == 0 {
			isolationprobe.Pause("commit/first-image")
		}
	}
	for _, image := range tx.waifs {
		if image.staged != nil {
			image.prepared = image.value.PrepareWaifFields(s.waifs.domain, ts, image.staged, image.layout, image.invalidClass || image.base.InvalidClass(), image.writtenFields(), record)
		}
	}
	isolationprobe.Pause("commit/before-visible")
	for !record.Publish(ts) {
		ts = s.clock.Load() + 1
		for i := range writes.entries {
			w := &writes.entries[i]
			w.img.propertyVersion = ts
			for _, key := range w.props {
				prop, _ := w.img.properties.lookup(key.name)
				prop.version = ts
				w.img.properties.put(key.name, prop)
			}
		}
		for _, image := range tx.waifs {
			if image.prepared != nil {
				image.prepared.Restamp(ts, image.writtenFields())
			}
		}
	}
	isolationprobe.Pause("commit/after-visible")
	// Earlier serialization needs the exclusive store lock. Install leases
	// before dropping our shared lock, even if another writer advanced the clock.
	for _, c := range claims {
		if c.write {
			c.slot.readThrough.Store(ts)
		} else if !isolationprobe.Fault("value-read-lease") {
			extendReadThrough(&c.slot.readThrough, ts)
		}
	}
	return ts
}

// Link the predecessor before replacing ptr. Keep a published candidate
// available to new readers until ptr can serve them directly.
func (s *Store) publishObjectImages(writes *writeSet, ts uint64) bool {
	if len(writes.entries) == 0 && len(writes.joined) == 0 {
		return false
	}
	for i := range writes.entries {
		w := &writes.entries[i]
		if playerSince(w.old) != playerSince(w.img) {
			s.playersMu.Lock()
			defer s.playersMu.Unlock()
			break
		}
	}
	// Only a second version at or below the floor makes the first one
	// expendable. A reader census can also discard intermediate versions
	// above the floor, so always run that pass when due.
	trimAt := ts
	census := false
	record := func(old *Object) {
		if n, second := s.recordNumberedHistory(old, ts); n > 1 {
			trimAt = min(trimAt, second)
			census = census || readerPruneDue(n)
		}
	}
	for i := range writes.entries {
		w := &writes.entries[i]
		if w.old != nil || w.created != nil {
			record(w.old)
			s.installImage(w.id, w.img)
			if w.publication != nil {
				s.dir.slot(w.id).pending.Store(nil)
			}
		}
	}
	for id, joined := range writes.joined {
		record(s.liveObjectLocked(id))
		s.installImage(id, joined.img)
	}
	if census {
		return true
	}
	if trimAt == ts {
		return false
	}
	// An observed old reader can only defer work. Never use this unlocked
	// sample to discard an image: prunePublishedHistory takes the exact floor.
	oldest, live := s.oldestLiveReadTS()
	return !live || oldest >= trimAt
}
