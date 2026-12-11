package store

import (
	"context"
	"slices"
	"sort"
	"strconv"

	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/types"
)

// SnapshotObject is an owned copy of an object for the database writer.
// Its property table shares only the immutable base for clear slots.
type SnapshotObject struct {
	ID            types.ObjID
	Name          string
	Owner         types.ObjID
	Location      types.ObjID
	LastMove      types.Value
	Flags         ObjectFlags
	Recycled      bool
	Anonymous     bool
	Parents       []types.ObjID
	Children      []types.ObjID
	Contents      []types.ObjID
	PropDefsCount int
	VerbList      []VerbView
	properties    propTable
}

// Property returns the captured slot, including its clear state and metadata.
func (o *SnapshotObject) Property(name string) (PropertyView, bool) {
	key := propertyNameKey(name)
	p, ok := o.properties.lookup(key)
	if !ok {
		return PropertyView{}, false
	}
	return p.View(key), true
}

// SetProperty replaces a slot in this owned snapshot.
func (o *SnapshotObject) SetProperty(name string, prop Property) {
	if o.properties.s == nil {
		o.properties = newPropTable(0)
	}
	o.properties.put(propertyNameKey(name), prop)
}

type Snapshot struct {
	MaxObject            types.ObjID
	Players              []types.ObjID
	Objects              map[types.ObjID]*SnapshotObject
	AnonymousObjects     []*SnapshotObject
	AllObjects           []*SnapshotObject
	PropertyNames        map[types.ObjID][]string
	PendingFinalizations []types.Value
	serializedNames      map[types.ObjID][]string
}

// PropertyNameList is a read-only view of ordered snapshot names.
type PropertyNameList struct{ names []string }

func (n PropertyNameList) Len() int        { return len(n.names) }
func (n PropertyNameList) At(i int) string { return n.names[i] }

// OrderedPropertyNames works with both ordinary and serialization snapshots.
func (s Snapshot) OrderedPropertyNames(id types.ObjID) PropertyNameList {
	if s.serializedNames != nil {
		return PropertyNameList{names: s.serializedNames[id]}
	}
	return PropertyNameList{names: s.PropertyNames[id]}
}

// SnapshotValueRewriter applies the anonymous identity-to-serialization mapping
// chosen for one store snapshot to additional values written in the same
// checkpoint.
type SnapshotValueRewriter struct {
	plan *anonSerializationPlan
}

func (r SnapshotValueRewriter) Rewrite(value types.Value) types.Value {
	if r.plan == nil {
		return value
	}
	rewritten, changed := r.plan.rewriteValue(value)
	if !changed {
		return value
	}
	return rewritten
}

func (s *Store) Snapshot() Snapshot {
	snapshot, _ := s.SnapshotWithRoots(nil)
	return snapshot
}

// SnapshotWithRoots builds a store snapshot whose anonymous serialization plan
// is additionally seeded by values persisted outside the object store, and
// returns the same plan's value rewriter for those external surfaces.
func (s *Store) SnapshotWithRoots(roots []types.Value) (Snapshot, SnapshotValueRewriter) {
	// A decentralized commit publishes each object image separately while holding
	// commitGate for reading. Exclude commits for the complete snapshot walk so a
	// checkpoint can never combine images from opposite sides of one transaction.
	// Keep the established lock order (commitGate, then s.mu) used by Commit.
	grant, _ := s.commitGate.Acquire(context.Background(), commitgate.Exclusive)
	defer grant.Release()
	s.noteExclusiveGrant()

	s.mu.RLock()
	defer s.mu.RUnlock()

	snapshot := Snapshot{
		MaxObject:            s.maxObjectID(),
		Objects:              make(map[types.ObjID]*SnapshotObject, s.dir.len()),
		PropertyNames:        make(map[types.ObjID][]string, s.dir.len()),
		PendingFinalizations: s.pendingFinalizationsForSnapshotLocked(roots),
	}

	// Build the anonymous-object serialization plan. Anonymous objects live
	// out-of-band (s.anonObjects), keyed by their identity id, and never occupy a
	// regular numeric id. ToastStunt assigns them above-max serialization ids at
	// dump time and rewrites the _TYPE_ANON references that reach them to point at
	// those ids; the dump then emits the objects in batches after the regular
	// objects. We mirror that exactly:
	//   - find which anon objects are reference-reachable from live property values
	//   - assign each reachable anon object a serialization id starting at maxObj+1
	//   - rewrite every _TYPE_ANON reference: reachable -> serialization id,
	//     unreachable/missing -> NOTHING (-1), matching Toast's db_write_anonymous
	//     is_valid==false path (a dangling anon value serializes as #-1, allocating
	//     no slot and passing VALIDATE).
	plan := s.planAnonymousSerializationLocked(roots)
	// Capture external task roots while the publication barrier is still held.
	// The returned rewriter must never consult their later live WAIF state.
	for _, value := range roots {
		plan.rewriteValue(value)
	}
	for i, value := range snapshot.PendingFinalizations {
		if rewritten, changed := plan.rewriteValue(value); changed {
			snapshot.PendingFinalizations[i] = rewritten
		}
	}

	// propertyNames must be computed over the live objects so parent-chain walks
	// see the full graph; build them keyed by id.
	s.dir.forEach(func(id types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if obj == nil {
			return true
		}
		so := snapshotObjectValue(obj)
		plan.rewriteSnapshotObject(so)
		snapshot.Objects[id] = so
		return true
	})

	var names propertyNameScratch
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if obj == nil {
			return true
		}
		so := snapshot.Objects[obj.id]
		if !obj.recycled && obj.flags.Has(FlagUser) {
			snapshot.Players = append(snapshot.Players, obj.id)
		}
		if !obj.recycled {
			snapshot.AllObjects = append(snapshot.AllObjects, so)
		}
		if validLiveObject(obj) {
			snapshot.PropertyNames[obj.id] = s.snapshotPropertyNamesLocked(obj, &names)
		}
		return true
	})

	// Emit reachable anonymous objects with their assigned above-max
	// serialization ids, in serialization-id order so the dump is deterministic.
	for _, ser := range plan.order {
		obj := s.lookupAnonymousLocked(ser.identity)
		if obj == nil {
			continue
		}
		so := snapshotObjectValue(obj)
		so.ID = ser.serialID
		plan.rewriteSnapshotObject(so)
		snapshot.AnonymousObjects = append(snapshot.AnonymousObjects, so)
		snapshot.PropertyNames[ser.serialID] = s.snapshotPropertyNamesLocked(obj, &names)
	}

	return snapshot, SnapshotValueRewriter{plan: plan}
}

// anonSerialID pairs an anonymous object's identity id with the above-max
// serialization id assigned to it for this dump.
type anonSerialID struct {
	identity types.ObjID
	serialID types.ObjID
}

// anonSerializationPlan records, for one Snapshot, how _TYPE_ANON references are
// rewritten and which anonymous objects are emitted (in serialization order).
type anonSerializationPlan struct {
	// rewrite maps an anonymous object's identity id to the value it must be
	// rewritten to: a positive above-max serialization id (reachable) or NOTHING.
	rewrite     map[types.ObjID]types.ObjID
	order       []anonSerialID
	waifRewrite map[types.WaifIdentity]types.Value
	images      map[types.WaifIdentity]*types.WaifImage
	domain      *types.WaifDomain
	readTS      uint64
	sealed      bool
	err         error
}

// planAnonymousSerializationLocked computes reachability over the out-of-band
// anonymous objects and assigns above-max serialization ids. Callers hold s.mu.
func (s *Store) planAnonymousSerializationLocked(additionalRoots []types.Value) *anonSerializationPlan {
	plan := &anonSerializationPlan{
		rewrite:     make(map[types.ObjID]types.ObjID),
		waifRewrite: make(map[types.WaifIdentity]types.Value),
	}

	// Seed: every anon id referenced by a non-anonymous live object's properties
	// or by the pending-finalization queue. Pending roots are deliberately not
	// persistent properties, but their complete anonymous graphs must survive the
	// checkpoint so finalization can resume after restart.
	seen := make(map[types.ObjID]struct{})
	queue := make([]types.ObjID, 0)
	enqueue := func(id types.ObjID) {
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		queue = append(queue, id)
	}
	// One scratch set serves every object: most hold no anonymous reference
	// and leave it empty.
	refs := make(map[types.ObjID]struct{})
	drainRefs := func() {
		for id := range refs {
			enqueue(id)
		}
		clear(refs)
	}
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		// Seed from every numbered object the dump writes a body for. An
		// object flagged invalid but not recycled is still written in full
		// (the snapshot loop below rewrites it too), so its references need
		// plan entries like a valid object's.
		if obj == nil || obj.recycled || obj.anonymous {
			return true
		}
		// last_move is written with the object like a property value, so its
		// anonymous references need a plan entry too (dangling -> NOTHING).
		collectObjectAnonymousRefs(obj, refs, false)
		drainRefs()
		return true
	})
	for _, value := range s.pendingFinalizations {
		types.CollectAnonymousRefs(value, refs, false)
		drainRefs()
	}
	for _, value := range additionalRoots {
		types.CollectAnonymousRefs(value, refs, false)
		drainRefs()
	}

	// Transitively expand through anon objects that actually exist out-of-band,
	// collecting the reachable-and-present set. References to absent anon ids are
	// recorded too (so they can be rewritten to NOTHING) but cannot expand.
	reachablePresent := make(map[types.ObjID]struct{})
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		obj := s.lookupAnonymousLocked(id)
		if obj == nil {
			// Referenced but absent: a dangling anon reference. It will be
			// rewritten to NOTHING below.
			continue
		}
		reachablePresent[id] = struct{}{}
		collectObjectAnonymousRefs(obj, refs, false)
		drainRefs()
	}

	// Assign serialization ids above maxObj, in identity-id order for determinism.
	presentIDs := make([]types.ObjID, 0, len(reachablePresent))
	for id := range reachablePresent {
		presentIDs = append(presentIDs, id)
	}
	sort.Slice(presentIDs, func(i, j int) bool { return presentIDs[i] < presentIDs[j] })
	next := s.maxObjectID() + 1
	for _, id := range presentIDs {
		plan.rewrite[id] = next
		plan.order = append(plan.order, anonSerialID{identity: id, serialID: next})
		next++
	}
	// Every seen-but-absent anon ref rewrites to NOTHING.
	for id := range seen {
		if _, ok := plan.rewrite[id]; !ok {
			plan.rewrite[id] = types.ObjNothing
		}
	}

	return plan
}

// rewriteSnapshotObject rewrites every _TYPE_ANON reference in a snapshot
// object's property values according to the plan.
func (p *anonSerializationPlan) rewriteSnapshotObject(so *SnapshotObject) {
	if so == nil {
		return
	}
	if rewritten, changed := p.rewriteValue(so.LastMove); changed {
		so.LastMove = rewritten
	}
	// Only stored slots can hold references. The shared base has clear slots
	// with no values and remains immutable.
	slots := so.properties.s
	for _, slot := range slots.set {
		if rewritten, changed := p.rewriteValue(slot.prop.value); changed {
			slot.prop.value = rewritten
			so.SetProperty(slots.base.shape.keys[slot.idx], slot.prop)
		}
	}
	for name, prop := range slots.over {
		if rewritten, changed := p.rewriteValue(prop.value); changed {
			prop.value = rewritten
			so.SetProperty(name, prop)
		}
	}
}

// rewriteValue returns a copy of v with anonymous object references remapped per
// the plan, and whether anything changed.
func (p *anonSerializationPlan) rewriteValue(v types.Value) (types.Value, bool) {
	// Only anonymous and WAIF references are rewritten (a WAIF is copied
	// under the publication barrier); a value holding neither is unchanged.
	if !v.MayHoldFinalizable() {
		return v, false
	}
	switch v.Type() {
	case types.TYPE_ANON:
		target, ok := p.rewrite[v.ID()]
		if !ok {
			// Reachable-but-not-seeded (shouldn't happen) — leave as-is.
			return v, false
		}
		if target == types.ObjNothing {
			return types.NewAnon(types.ObjNothing), true
		}
		return types.NewAnon(target), true
	case types.TYPE_WAIF:
		identity := v.WaifIdentity()
		if rewritten, ok := p.waifRewrite[identity]; ok {
			return rewritten, true
		}
		if p.sealed {
			panic("checkpoint rewriter received a WAIF absent from its captured roots")
		}
		classID := v.Class()
		var image *types.WaifImage
		if p.domain != nil {
			image = p.image(v)
			if image != nil && image.InvalidClass() {
				classID = types.ObjNothing
			}
		} else {
			classID = v.LatestWaifClass()
		}
		rewritten := types.NewWaifWithIdentity(classID, v.Owner(), identity)
		p.waifRewrite[identity] = rewritten
		if p.domain != nil {
			if image != nil {
				for name, property := range image.Properties() {
					next, _ := p.rewriteValue(property)
					rewritten.SetProperty(name, next)
				}
			}
			return rewritten, true
		}
		names := v.PropertyNames()
		sort.Strings(names)
		for _, name := range names {
			property, ok := v.GetProperty(name)
			if !ok {
				continue
			}
			if next, changed := p.rewriteValue(property); changed {
				rewritten.SetProperty(name, next)
			} else {
				rewritten.SetProperty(name, property)
			}
		}
		return rewritten, true
	case types.TYPE_LIST:
		elems := v.Elements()
		var out []types.Value
		changed := false
		for i, e := range elems {
			ne, ch := p.rewriteValue(e)
			if ch && out == nil {
				out = append([]types.Value(nil), elems...)
			}
			if out != nil {
				out[i] = ne
			}
			changed = changed || ch
		}
		if !changed {
			return v, false
		}
		return types.NewList(out), true
	case types.TYPE_MAP:
		// Rebuild in the source's insertion order; key order comes from the
		// rewritten keys themselves.
		pairs := v.PairsInInsertionOrder()
		var out [][2]types.Value
		for i, pr := range pairs {
			nk, ck := p.rewriteValue(pr[0])
			nv, cv := p.rewriteValue(pr[1])
			if (ck || cv) && out == nil {
				out = pairs
			}
			if out != nil {
				out[i] = [2]types.Value{nk, nv}
			}
		}
		if out == nil {
			return v, false
		}
		return types.NewMap(out), true
	default:
		return v, false
	}
}

func snapshotObjectValue(obj *Object) *SnapshotObject {
	so := &SnapshotObject{
		ID:            obj.id,
		Name:          obj.name,
		Owner:         obj.owner,
		Location:      obj.location,
		LastMove:      obj.lastMove,
		Flags:         obj.flags,
		Recycled:      obj.recycled,
		Anonymous:     obj.anonymous,
		Parents:       append([]types.ObjID(nil), obj.parents...),
		Children:      append([]types.ObjID(nil), obj.children...),
		Contents:      append([]types.ObjID(nil), obj.contents...),
		PropDefsCount: obj.propDefsCount,
		VerbList:      make([]VerbView, len(obj.verbList)),
		properties:    obj.properties.clone(),
	}
	for i, verb := range obj.verbList {
		if verb != nil {
			so.VerbList[i] = verb.View()
		}
	}
	return so
}

// shadowedSlotPlaceholder is the name db/format's reader gives positional slot
// i when its ancestry name repeats an earlier slot's (inheritedSlotPlaceholder).
func shadowedSlotPlaceholder(i int) string {
	return "_inherited_" + strconv.Itoa(i)
}

// snapshotPropertyNamesLocked returns the writer's ordered name list in the
// LOADER's canonical order: this object's own propdefs, then each ancestor's,
// depth-first self-first — exactly db/format's propertyNamesSelfFirst. The
// dump stores propvals positionally against that ancestry order, so a
// runtime-added inherited slot (present in the map, absent from propOrder)
// must be emitted at its ancestry position, not appended at the end — the
// old propOrder+extras order silently shifted such values on reload
// (conformance dump_persistence::inherited_override_survives_dump_and_restart).
// Map-only names with no ancestry position are still appended (sorted) as a
// no-value-loss backstop; the reader keeps placeholder names for them.
func (s *Store) snapshotPropertyNamesLocked(obj *Object, scratch *propertyNameScratch) []string {
	return snapshotPropertyNames(obj, scratch, s.parentObjectLocked)
}

func snapshotPropertyNames(obj *Object, scratch *propertyNameScratch, parent func(types.ObjID) *Object) []string {
	slots := obj.properties.s
	if obj.propDefsCount == 0 && len(obj.parents) == 1 && slots != nil && slots.base != nil &&
		len(slots.over) == 0 && len(slots.gone) == 0 {
		key := inheritedPropertyNames{parent: obj.parents[0], shape: slots.base.shape}
		if names, found := scratch.inherited[key]; found {
			if scratch.shareNames {
				return names
			}
			return slices.Clone(names)
		}
		names := collectSnapshotPropertyNames(obj, scratch, parent)
		if scratch.inherited == nil {
			scratch.inherited = make(map[inheritedPropertyNames][]string)
		}
		scratch.inherited[key] = names
		return names
	}
	return collectSnapshotPropertyNames(obj, scratch, parent)
}

func collectSnapshotPropertyNames(obj *Object, scratch *propertyNameScratch, parent func(types.ObjID) *Object) []string {
	if scratch.seen == nil {
		scratch.seen = make(map[string]uint32)
		scratch.visited = make(map[types.ObjID]uint32)
	}
	scratch.generation++
	names := appendAncestryPropertyNames(make([]string, 0, len(obj.propOrder)+obj.properties.count()), obj, scratch, parent)

	// Backstop: any map slot with no ancestry position still gets its value
	// emitted (the reader pairs it with a placeholder name).
	extra := scratch.extra[:0]
	for key := range obj.properties.all() {
		if !scratch.isSeen(key) {
			extra = append(extra, key)
			scratch.seen[key] = scratch.generation
		}
	}
	sort.Strings(extra)
	names = append(names, extra...)
	clear(extra)
	scratch.extra = extra[:0]

	// propOrder entries whose slot AND ancestry position are both gone (e.g.
	// a cleared override of a since-deleted definition) are intentionally NOT
	// emitted: with no backing definition the reader has no slot for them.
	return names
}

// propertyNameScratch is reused across the objects of one snapshot by
// snapshotPropertyNamesLocked. An entry belongs to the current object only
// when it holds the current generation, so nothing is cleared between
// objects (clearing a map costs its whole capacity, which the object with
// the most properties sets).
type propertyNameScratch struct {
	generation uint32
	seen       map[string]uint32
	visited    map[types.ObjID]uint32
	extra      []string
	inherited  map[inheritedPropertyNames][]string
	shareNames bool
}

type inheritedPropertyNames struct {
	parent types.ObjID
	shape  *propShape
}

func (p *propertyNameScratch) isSeen(key string) bool { return p.seen[key] == p.generation }

// appendAncestryPropertyNamesLocked appends o's own propdef names, then each
// ancestor's, depth-first self-first, skipping objects already visited.
func appendAncestryPropertyNames(names []string, o *Object, scratch *propertyNameScratch, parent func(types.ObjID) *Object) []string {
	if o == nil || scratch.visited[o.id] == scratch.generation {
		return names
	}
	scratch.visited[o.id] = scratch.generation
	localCount := o.propDefsCount
	if localCount > len(o.propOrder) {
		localCount = len(o.propOrder)
	}
	for i := 0; i < localCount; i++ {
		name := o.propOrder[i]
		key := propertyNameKey(name)
		if scratch.isSeen(key) {
			// A name an earlier slot already carries (a loaded database
			// defined it on this object and on an ancestor). The reader
			// names this position by placeholder (db/format
			// distinctSlotNames) and keeps its value there, so emit it
			// at its position under that name. Leaving it to the sorted
			// extras moved later values between slots on every reload.
			name = shadowedSlotPlaceholder(len(names))
			key = propertyNameKey(name)
		}
		names = append(names, name)
		scratch.seen[key] = scratch.generation
	}
	for _, parentID := range o.parents {
		names = appendAncestryPropertyNames(names, parent(parentID), scratch, parent)
	}
	return names
}
