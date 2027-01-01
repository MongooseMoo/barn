package store

import "github.com/MongooseMoo/barn/types"

// ObjectBuilder is the construction/relink API for the database loader in
// db/format. The loader reads a database into a graph of builders, performs
// multi-pass relinking (startup repair) and inherited-property-name resolution
// across that graph, and then ingests each finished object into a Store.
//
// A builder owns an in-progress *Object and exposes the get/set/append surface
// the loader needs without leaking Object's unexported fields. Because the
// loader's repair and resolution passes read relational state from neighbouring
// objects, the builder provides getters as well as setters. Build returns the
// finished *Object for ingestion; the builder must not be used afterwards.
//
// ObjectBuilder is NOT for runtime mutation. Live-object edits go through the
// Store's Set*/Add*/Define*/Move*/ChangeParents methods. The builder exists only
// for the privileged bulk load path.
type ObjectBuilder struct {
	obj *Object
	// named holds properties supplied by name until Build constructs their
	// chunks. Resolving positional slots sets obj.properties directly.
	named map[string]Property
	// loaded holds the object's property slots by position, as a database
	// stores them, from SetLoadedSlots until ResolveLoadedSlots names them.
	loaded      *LoadedSlots
	loadedCount int
}

// NewObjectBuilder creates a builder for an object with the given ID.
func NewObjectBuilder(id types.ObjID) *ObjectBuilder {
	return &ObjectBuilder{obj: &Object{
		id:       id,
		lastMove: types.NewEmptyMap(),
	}}
}

// --- scalar setters ---

func (b *ObjectBuilder) SetName(name string)         { b.obj.setName(name) }
func (b *ObjectBuilder) SetOwner(owner types.ObjID)  { b.obj.owner = owner }
func (b *ObjectBuilder) SetFlags(flags ObjectFlags)  { b.obj.flags = flags }
func (b *ObjectBuilder) SetLocation(loc types.ObjID) { b.obj.location = loc }

// SetPlayerOrder gives a player its place, from 1, in players().
func (b *ObjectBuilder) SetPlayerOrder(place int) { b.obj.playerSince = uint64(place) }
func (b *ObjectBuilder) SetLastMove(value types.Value) {
	b.obj.lastMove = value
}
func (b *ObjectBuilder) SetAnonymous(anonymous bool) { b.obj.anonymous = anonymous }

// SetLoadedAnonymousIdentity marks the object anonymous and moves it from the
// serialization id it was read under to its identity,
// LoadedAnonymousIdentity(id).
func (b *ObjectBuilder) SetLoadedAnonymousIdentity() {
	b.obj.anonymous = true
	b.obj.id = LoadedAnonymousIdentity(b.obj.id)
}
func (b *ObjectBuilder) SetPropDefsCount(count int)  { b.obj.propDefsCount = count }
func (b *ObjectBuilder) SetParents(p []types.ObjID)  { b.obj.parents = p }
func (b *ObjectBuilder) SetChildren(c []types.ObjID) { b.obj.children.flat = c }
func (b *ObjectBuilder) SetContents(c []types.ObjID) { b.obj.contents.flat = c }
func (b *ObjectBuilder) SetPropOrder(order []string) { b.obj.propOrder = order }

// --- scalar / aggregate getters (needed by cross-object repair + resolution) ---

func (b *ObjectBuilder) ID() types.ObjID         { return b.obj.id }
func (b *ObjectBuilder) Name() string            { return b.obj.name }
func (b *ObjectBuilder) Flags() ObjectFlags      { return b.obj.flags }
func (b *ObjectBuilder) Recycled() bool          { return b.obj.recycled }
func (b *ObjectBuilder) Location() types.ObjID   { return b.obj.location }
func (b *ObjectBuilder) Parents() []types.ObjID  { return b.obj.parents }
func (b *ObjectBuilder) Children() []types.ObjID { return b.obj.children.flat }
func (b *ObjectBuilder) Contents() []types.ObjID { return b.obj.contents.flat }
func (b *ObjectBuilder) PropDefsCount() int      { return b.obj.propDefsCount }
func (b *ObjectBuilder) PropOrder() []string     { return b.obj.propOrder }

// AppendParent/AppendChild/AppendContent append a single relation id.
func (b *ObjectBuilder) AppendParent(id types.ObjID) { b.obj.parents = append(b.obj.parents, id) }
func (b *ObjectBuilder) AppendChild(id types.ObjID) {
	b.obj.children.flat = append(b.obj.children.flat, id)
}
func (b *ObjectBuilder) AppendContent(id types.ObjID) {
	b.obj.contents.flat = append(b.obj.contents.flat, id)
}

// --- verbs ---

// AppendVerb appends a verb (by value) to the ordered verb list and gives it a
// fresh id. Returns the index of the appended verb.
func (b *ObjectBuilder) AppendVerb(v Verb) int {
	v.id = nextVerbID.Add(1)
	b.obj.verbList = append(b.obj.verbList, &v)
	b.obj.verbIdx = nil // rebuilt by Build; stale until then
	return len(b.obj.verbList) - 1
}

// VerbCount returns the number of verbs added so far.
func (b *ObjectBuilder) VerbCount() int { return len(b.obj.verbList) }

// VerbNamesAt returns the alias list of the verb at the given index, or nil if
// out of range.
func (b *ObjectBuilder) VerbNamesAt(index int) []string {
	if index < 0 || index >= len(b.obj.verbList) {
		return nil
	}
	return b.obj.verbList[index].names
}

// SetVerbCodeByIndex fills in the source for a previously appended verb. The
// loader reads verb metadata and verb source in separate passes.
func (b *ObjectBuilder) SetVerbCodeByIndex(index int, code []string) bool {
	if index < 0 || index >= len(b.obj.verbList) {
		return false
	}
	// setCodeOwned also refreshes the verb's content key and marks it as having a
	// verb-code entry in the database (even if its source is empty), so it must
	// be re-emitted on write. See Verb.hasProgram.
	b.obj.verbList[index].setCodeOwned(code)
	return true
}

// SetLoadedLanguageVersion records the language version of the database this
// object's verb code was loaded from.
func (b *ObjectBuilder) SetLoadedLanguageVersion(version int) {
	for _, verb := range b.obj.verbList {
		if verb.hasProgram {
			verb.install = types.NewLoadedCodeInstall(version)
		}
	}
}

// VerbCodeByIndex returns the source of a previously appended verb.
func (b *ObjectBuilder) VerbCodeByIndex(index int) ([]string, bool) {
	if index < 0 || index >= len(b.obj.verbList) {
		return nil, false
	}
	return b.obj.verbList[index].code, true
}

// --- properties ---

// SetProperty stores a property slot under the given name (overwriting any
// existing slot of that name). The loader uses placeholder names during the
// first pass and rewrites them once inherited names are resolved. The map is
// keyed canonically (lowercase); display case lives only in propOrder.
func (b *ObjectBuilder) SetProperty(name string, p Property) {
	key := propertyNameKey(name)
	if b.obj.properties.s != nil {
		b.obj.properties.put(key, p)
		return
	}
	if b.named == nil {
		b.named = make(map[string]Property)
	}
	b.named[key] = p
}

// Property returns a read-only view of a property slot and whether it exists.
func (b *ObjectBuilder) Property(name string) (PropertyView, bool) {
	key := propertyNameKey(name)
	p, ok := b.named[key]
	if b.obj.properties.s != nil {
		p, ok = b.obj.properties.lookup(key)
	}
	if !ok {
		return PropertyView{}, false
	}
	return p.View(name), true
}

// PropertyCount returns how many property slots the object has.
func (b *ObjectBuilder) PropertyCount() int {
	if b.obj.properties.s != nil {
		return b.obj.properties.count()
	}
	return len(b.named)
}

// SetLoadedSlots hands the builder the object's property slots in the order a
// database stores them: the object's own definitions, then each ancestor's.
// The slots are not readable through Property until ResolveLoadedSlots names
// them, which needs every object's definitions to have been read. The builder
// keeps its own copy, so the caller may reuse slots for the next object.
func (b *ObjectBuilder) SetLoadedSlots(slots *LoadedSlots) {
	b.loaded = slots.clone()
	b.loadedCount = slots.Len()
}

// LoadedSlotCount returns how many positional slots SetLoadedSlots was given.
func (b *ObjectBuilder) LoadedSlotCount() int { return b.loadedCount }

// ResolveLoadedSlots builds the object's property table from its positional
// slots and a layout that covers exactly that many slots. The table is shared
// through pool from the start; no per-object map of every slot is built.
func (b *ObjectBuilder) ResolveLoadedSlots(layout *SlotLayout, pool *PropSharePool) {
	b.obj.properties = pool.tableFromLayout(layout, b.loaded)
	b.loaded = nil
	b.named = nil
}

// ResetProperties replaces the entire property map and property order.
// Incoming maps are display-keyed; this is the canonicalization boundary. The
// builder takes ownership of the map and canonicalizes it in place before
// building the property slots.
func (b *ObjectBuilder) ResetProperties(props map[string]Property, order []string) {
	var rekey []string
	for name := range props {
		if propertyNameKey(name) != name {
			rekey = append(rekey, name)
		}
	}
	for _, name := range rekey {
		p := props[name]
		delete(props, name)
		props[propertyNameKey(name)] = p
	}
	b.obj.properties = propTable{}
	b.named = props
	b.obj.propOrder = order
}

// Build returns the finished object for ingestion into a Store. The builder
// must not be used after Build.
func (b *ObjectBuilder) Build() *Object {
	if b.obj.properties.s == nil {
		b.obj.properties = propTableFromMap(b.named)
		b.named = nil
	}
	b.obj.rebuildVerbIndex()
	if b.obj.parents == nil {
		b.obj.parents = []types.ObjID{}
	}
	if b.obj.children.flat == nil {
		b.obj.children.flat = []types.ObjID{}
	}
	if b.obj.contents.flat == nil {
		b.obj.contents.flat = []types.ObjID{}
	}
	if b.obj.chparentChildren == nil {
		b.obj.chparentChildren = make(map[types.ObjID]bool)
	}
	b.obj.propOrder = definedPropOrder(b.obj)
	return b.obj
}

// definedPropOrder returns obj's name order without the inherited names the
// loader appended to resolve positional slots. The store reads propOrder only
// for an object's own definitions: the leading propDefsCount entries, and any
// entry whose slot is defined. Inherited names are recovered from the ancestry
// when a dump needs them, so a finished object does not carry them.
func definedPropOrder(obj *Object) []string {
	keep := 0
	for i, name := range obj.propOrder {
		if i < obj.propDefsCount || definesProperty(obj, name) {
			keep++
		}
	}
	if keep == len(obj.propOrder) {
		return obj.propOrder
	}
	if keep == 0 {
		return nil
	}
	order := make([]string, 0, keep)
	for i, name := range obj.propOrder {
		if i < obj.propDefsCount || definesProperty(obj, name) {
			order = append(order, name)
		}
	}
	return order
}

func definesProperty(obj *Object, name string) bool {
	prop, ok := obj.properties.lookup(propertyNameKey(name))
	return ok && prop.defined
}
