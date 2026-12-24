package store

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"weak"

	"github.com/MongooseMoo/barn/internal/parallel"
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
	// image is the published image this copy was made from, or nil once the
	// copy has been changed.
	image *Object
}

// ObjectState identifies the state of a live numbered object together with its
// ordered property names, which come from its ancestors. While two snapshots
// of one store give equal states for an object, they hold the same object,
// except that a WAIF in it may have changed and an anonymous object it refers
// to may have another serialization id. It does not keep the image alive.
type ObjectState struct {
	image weak.Pointer[Object]
	names [16]byte
}

// ObjectState returns the state of object id in a snapshot made for
// serialization.
func (s Snapshot) ObjectState(id types.ObjID) (ObjectState, bool) {
	obj := s.Objects[id]
	if s.nameDigests == nil || obj == nil || obj.image == nil || !validLiveObject(obj.image) || obj.Anonymous {
		return ObjectState{}, false
	}
	state := ObjectState{image: weak.Make(obj.image)}
	if names := s.serializedNames[id]; len(names) > 0 {
		digest, ok := s.nameDigests[&names[0]]
		if !ok {
			return ObjectState{}, false
		}
		state.names = digest
	}
	return state, true
}

// Waif returns the snapshot's copy of a WAIF that a captured object holds.
func (s Snapshot) Waif(identity types.WaifIdentity) (types.Value, bool) {
	waif, ok := s.waifs[identity]
	return waif, ok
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
	o.image = nil
	o.putProperty(name, prop)
}

func (o *SnapshotObject) putProperty(name string, prop Property) {
	if o.properties.s == nil {
		o.properties = newPropTable()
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
	// nameDigests holds a digest of each different list in serializedNames, by
	// its first element.
	nameDigests map[*string][16]byte
	waifs       map[types.WaifIdentity]types.Value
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
	p := newAnonSerializationPlan()
	capture := s.captureCheckpoint(roots, p)
	defer capture.Close()
	return capture.buildSnapshot(p, false), SnapshotValueRewriter{plan: p}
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
	// captured holds the images an ordinary snapshot froze at its cut. images
	// holds each WAIF's image reconciled with its class.
	captured map[types.WaifIdentity]*types.WaifImage
	images   map[types.WaifIdentity]*types.WaifImage
	// object returns the valid object an id named at the cut, or nil. WAIFs
	// are reconciled with their classes through it; classes memoizes those.
	object  func(types.ObjID) *Object
	classes map[types.ObjID]*waifClassDefinitions
	domain  *types.WaifDomain
	readTS  uint64
	sealed  bool
	err     error
}

func newAnonSerializationPlan() *anonSerializationPlan {
	return &anonSerializationPlan{
		rewrite:     make(map[types.ObjID]types.ObjID),
		waifRewrite: make(map[types.WaifIdentity]types.Value),
		captured:    make(map[types.WaifIdentity]*types.WaifImage),
	}
}

// Ordinary snapshots accept detached and foreign WAIFs. Neither can be
// resolved later on this store's clock. Freeze their graphs at the cut,
// using the direct reference index instead of walking numbered properties.
func (p *anonSerializationPlan) captureWaifs(s *Store, c *CheckpointCapture) {
	for _, root := range c.roots {
		p.captureWaifValue(root)
	}
	for _, pending := range c.pending {
		p.captureWaifValue(pending)
	}
	for _, obj := range c.anonymous {
		p.captureWaifValue(obj.lastMove)
		for _, prop := range obj.properties.stored() {
			p.captureWaifValue(prop.value)
		}
	}
	s.directRefs.mu.Lock()
	defer s.directRefs.mu.Unlock()
	for _, holder := range s.directRefs.entries {
		for _, ref := range holder.refs {
			p.captureWaif(ref)
		}
		for _, ref := range holder.lastMoveRefs {
			p.captureWaif(ref)
		}
	}
}

func (p *anonSerializationPlan) captureWaifValue(v types.Value) {
	v.VisitDirectFinalizationRefs(p.captureWaif)
}

func (p *anonSerializationPlan) captureWaif(v types.Value) {
	if v.Type() != types.TYPE_WAIF || p.captured[v.WaifIdentity()] != nil {
		return
	}
	image := v.LatestWaifImage()
	p.captured[v.WaifIdentity()] = image
	image.VisitValues(p.captureWaifValue)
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
	for name, prop := range so.properties.stored() {
		if rewritten, changed := p.rewriteValue(prop.value); changed {
			prop.value = rewritten
			so.putProperty(name, prop)
		}
	}
}

// rewriteValue returns a copy of v with anonymous object references remapped per
// the plan, and whether anything changed.
func (p *anonSerializationPlan) rewriteValue(v types.Value) (types.Value, bool) {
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
		image := p.image(v)
		if image == nil {
			// Materialize reports the missing image through p.err.
			return v, false
		}
		classID := v.Class()
		if image.InvalidClass() {
			classID = types.ObjNothing
		}
		rewritten := image.Detached(classID, v.Owner(), identity)
		p.waifRewrite[identity] = rewritten
		image.VisitFinalizable(func(name string, property types.Value) {
			next, _ := p.rewriteValue(property)
			rewritten.SetProperty(name, next)
		})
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

// mayHoldFinalizable reports whether a value stored on obj may refer to an
// anonymous object or a WAIF.
func mayHoldFinalizable(obj *Object) bool {
	if obj.lastMove.MayHoldFinalizable() {
		return true
	}
	for _, prop := range obj.properties.stored() {
		if prop.value.MayHoldFinalizable() {
			return true
		}
	}
	return false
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
		Children:      obj.children.copyIDs(),
		Contents:      obj.contents.copyIDs(),
		PropDefsCount: obj.propDefsCount,
		VerbList:      make([]VerbView, len(obj.verbList)),
		properties:    obj.properties.clone(),
		image:         obj,
	}
	for i, verb := range obj.verbList {
		if verb != nil {
			so.VerbList[i] = verb.View()
		}
	}
	return so
}

const slotPrefix = "_inherited_"

// shadowedSlotPlaceholder is the name db/format's reader gives positional slot
// i when its ancestry name repeats an earlier slot's (inheritedSlotPlaceholder).
func shadowedSlotPlaceholder(i int) string {
	return slotPrefix + strconv.Itoa(i)
}

// Surplus slots have no names in the file. Write them by position before
// any other map-only properties, which retain their lexical order.
func compareExtraSlots(a, b string) int {
	position := func(name string) int {
		if suffix, ok := strings.CutPrefix(name, slotPrefix); ok {
			if n, err := strconv.Atoi(suffix); err == nil && n >= 0 && strconv.Itoa(n) == suffix {
				return n
			}
		}
		return -1
	}
	i, j := position(a), position(b)
	switch {
	case i == j:
		return strings.Compare(a, b)
	case i == -1:
		return 1
	case j == -1:
		return -1
	default:
		return i - j
	}
}

// snapshotPropertyNames returns the writer's ordered name list in the
// LOADER's canonical order: this object's own propdefs, then each ancestor's,
// depth-first self-first — exactly db/format's propertyNamesSelfFirst. The
// dump stores propvals positionally against that ancestry order, so a
// runtime-added inherited slot (present in the map, absent from propOrder)
// must be emitted at its ancestry position, not appended at the end — the
// old propOrder+extras order silently shifted such values on reload
// (conformance dump_persistence::inherited_override_survives_dump_and_restart).
// Map-only names with no ancestry position are still appended (sorted) as a
// no-value-loss backstop; the reader keeps placeholder names for them.
func snapshotPropertyNames(obj *Object, scratch *propertyNameScratch, parent func(types.ObjID) *Object) []string {
	if key, inherits := inheritedNamesOf(obj); inherits {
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

// inheritedNamesOf returns the key that every object with obj's name list
// shares, if obj has only the names its one parent gives it.
func inheritedNamesOf(obj *Object) (inheritedPropertyNames, bool) {
	slots := obj.properties.s
	if obj.propDefsCount == 0 && len(obj.parents) == 1 && slots != nil && slots.base != nil &&
		slots.overCount == 0 && slots.gone == 0 {
		return inheritedPropertyNames{parent: obj.parents[0], shape: slots.base.shape}, true
	}
	return inheritedPropertyNames{}, false
}

// snapshotNamesOf stores snapshotPropertyNames of every live image in names,
// making the different lists on several processors. The scratch it returns
// knows the shared lists.
// digests, if not nil, receives the digest of every different list.
func snapshotNamesOf(images []*Object, shareNames bool, parent func(types.ObjID) *Object, names map[types.ObjID][]string, digests map[*string][16]byte) *propertyNameScratch {
	var own, firsts []*Object
	inherited := make(map[inheritedPropertyNames][]string)
	for _, obj := range images {
		if !validLiveObject(obj) {
			continue
		}
		key, inherits := inheritedNamesOf(obj)
		if !inherits {
			own = append(own, obj)
		} else if _, found := inherited[key]; !found {
			inherited[key] = nil
			firsts = append(firsts, obj)
		}
	}
	distinct := slices.Concat(own, firsts)
	lists := make([][]string, len(distinct))
	sums := make([][16]byte, len(distinct))
	parallel.Each(len(distinct), func() func(int) {
		var scratch propertyNameScratch
		return func(i int) {
			lists[i] = collectSnapshotPropertyNames(distinct[i], &scratch, parent)
			if digests != nil {
				sums[i] = nameListDigest(lists[i])
			}
		}
	})
	if digests != nil {
		for i, list := range lists {
			if len(list) > 0 {
				digests[&list[0]] = sums[i]
			}
		}
	}
	for i, obj := range distinct {
		names[obj.id] = lists[i]
		if key, inherits := inheritedNamesOf(obj); inherits {
			inherited[key] = lists[i]
		}
	}
	shared := &propertyNameScratch{shareNames: shareNames, inherited: inherited}
	for _, obj := range images {
		if _, named := names[obj.id]; !named && validLiveObject(obj) {
			names[obj.id] = snapshotPropertyNames(obj, shared, parent)
		}
	}
	return shared
}

func nameListDigest(names []string) (digest [16]byte) {
	h := sha256.New()
	var length [8]byte
	for _, name := range names {
		binary.LittleEndian.PutUint64(length[:], uint64(len(name)))
		h.Write(length[:])
		h.Write([]byte(name))
	}
	copy(digest[:], h.Sum(nil))
	return digest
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
	slices.SortFunc(extra, compareExtraSlots)
	names = append(names, extra...)
	clear(extra)
	scratch.extra = extra[:0]

	// propOrder entries whose slot AND ancestry position are both gone (e.g.
	// a cleared override of a since-deleted definition) are intentionally NOT
	// emitted: with no backing definition the reader has no slot for them.
	return names
}

// propertyNameScratch is reused across the objects of one snapshot by
// snapshotPropertyNames. An entry belongs to the current object only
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
