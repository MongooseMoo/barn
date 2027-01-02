package store

import (
	"cmp"
	"encoding/binary"
	"hash/maphash"
	"iter"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/MongooseMoo/barn/types"
)

// propTable holds one object's property slots, keyed by canonical
// (propertyNameKey) name. Every access goes through its methods.
//
// A table has two parts. The private part stores slots specific to this
// table. The shared part, when present, is an immutable base that
// many tables point at: the slot names of a class of objects and, for each
// name, the owner and perms of a slot nobody has written. A slot that is in
// the base and not in the private part reads as a clear slot with the base's
// owner and perms. Writing any slot puts it in the private part; the base is
// never modified.
//
// Most slots of most objects are clear and identical to their siblings', so
// after ShareLoadedPropertySlots a loaded object keeps privately only the
// slots it sets.
//
// Copying a propTable value aliases the same slots, exactly as copying a map
// would. Use clone for an independent copy.
type propTable struct {
	s *propState
}

type propState struct {
	base *propBase
	edit *propEdit
	// set holds overrides and removals of base slots, keyed by base index.
	set *propChunk[int32]
	// over holds every slot whose name is not in the base. Without a base
	// that is every slot.
	over                      *propChunk[string]
	setCount, overCount, gone int
	// shadowed is set once over has held a shadowed slot (shadowed_slots.go).
	shadowed bool
}

type setSlot = propSlot[int32]

func (s *propState) freeze() {
	if edit := s.edit; edit != nil && !edit.frozen.Load() {
		edit.frozen.Store(true)
	}
}

func (s *propState) editor() *propEdit {
	if s.edit == nil || s.edit.frozen.Load() {
		s.edit = new(propEdit)
	}
	s.edit.revision++
	return s.edit
}

// propShape is the ordered set of slot names shared by a class of objects.
type propShape struct {
	keys  []string
	index map[string]int32
	// hash is the hash of keys under the seed of the pool that made the shape.
	hash uint64
	// shadowed reports whether keys holds a shadowed slot's key.
	shadowed bool
	// One immutable shape whose keys are all present in this one.
	includes atomic.Pointer[propShape]
}

// covers checks immutable names only. Remember one successful comparison
// per shape so a chain of distinct classes does not keep rescanning every
// ancestor's inherited names on each create.
func (s *propShape) covers(other *propShape) bool {
	if s == other || s.includes.Load() == other {
		return true
	}
	if len(s.keys) <= len(other.keys) {
		return false
	}
	for _, name := range other.keys {
		if _, ok := s.index[name]; !ok {
			return false
		}
	}
	s.includes.Store(other)
	return true
}

// propBase is a shape plus the owner and perms of each unwritten slot.
type propBase struct {
	shape  *propShape
	owners []types.ObjID
	perms  []PropertyPerms
}

// slot returns the placeholder for base slot i: clear, never written.
func (b *propBase) slot(i int32) Property {
	return Property{value: types.None, owner: b.owners[i], perms: b.perms[i], clear: true}
}

// isBasePlaceholder reports whether prop is what a base slot reads as, apart
// from owner and perms, so that it need not be stored privately.
func isBasePlaceholder(prop Property) bool {
	return prop.clear && !prop.defined && prop.version == 0 && prop.value.IsNone()
}

// newPropTable returns an empty table.
func newPropTable() propTable {
	return propTable{s: &propState{}}
}

// propTableFromMap builds the named slot table in sorted blocks.
func propTableFromMap(m map[string]Property) propTable {
	slots := make([]propSlot[string], 0, len(m))
	for name, prop := range m {
		slots = append(slots, propSlot[string]{idx: name, prop: prop})
	}
	slices.SortFunc(slots, func(a, b propSlot[string]) int { return strings.Compare(a.idx, b.idx) })
	return propTable{s: &propState{
		over: propChunksFromSorted(slots), overCount: len(slots),
		shadowed: slices.ContainsFunc(slots, func(slot propSlot[string]) bool { return isShadowedKey(slot.idx) }),
	}}
}

func (s *propState) baseIndex(key string) (int32, bool) {
	if s.base == nil {
		return 0, false
	}
	i, ok := s.base.shape.index[key]
	return i, ok
}

// lookup returns the slot stored under the exact canonical key.
func (t propTable) lookup(key string) (Property, bool) {
	s := t.s
	if s == nil {
		return Property{}, false
	}
	if i, ok := s.baseIndex(key); ok {
		return s.lookupBase(i)
	}
	slot, ok := s.over.lookup(key)
	return slot.prop, ok
}

// slotHint is where a name sits in a shape. Objects rarely change shape, so a
// memoized walk can reach a slot of the same object again without hashing the
// name. The zero slotHint matches no table.
type slotHint struct {
	shape *propShape
	index int32
}

func (t propTable) hint(key string) slotHint {
	if t.s != nil {
		if i, ok := t.s.baseIndex(key); ok {
			return slotHint{shape: t.s.base.shape, index: i}
		}
	}
	return slotHint{}
}

// lookupHinted is lookup given an earlier hint for the same key.
func (t propTable) lookupHinted(key string, hint slotHint) (Property, bool) {
	if hint.shape != nil && t.s != nil && t.s.base != nil && t.s.base.shape == hint.shape {
		return t.s.lookupBase(hint.index)
	}
	return t.lookup(key)
}

func (s *propState) lookupBase(i int32) (Property, bool) {
	if slot, found := s.set.lookup(i); found {
		return slot.prop, !slot.removed
	}
	return s.base.slot(i), true
}

// find resolves a property slot by case-insensitive name. The table is
// keyed canonically (propertyNameKey), so this is at most two lookups: one
// with the name as given (the common all-lowercase case — propertyNameKey
// returns its input unchanged, so key == name and the second is skipped)
// and one with the lowered form. The returned string is the CANONICAL key;
// display case lives only in propOrder (see the note on Object.properties).
func (t propTable) find(name string) (string, Property, bool) {
	if prop, ok := t.lookup(name); ok {
		return name, prop, true
	}
	if key := propertyNameKey(name); key != name {
		if prop, ok := t.lookup(key); ok {
			return key, prop, true
		}
	}
	return "", Property{}, false
}

// A private leaf address lasts until a put or remove can move its slot,
// or a clone freezes the edit. Never write through an old address.
type privateSlot struct {
	edit     *propEdit
	revision uint64
	prop     *Property
}

func (t propTable) privateSlot(key string) privateSlot {
	s := t.s
	if edit := s.edit; edit != nil && !edit.frozen.Load() {
		if i, ok := s.baseIndex(key); ok {
			return privateSlot{edit, edit.revision, s.set.privateSlot(edit, i)}
		}
		return privateSlot{edit, edit.revision, s.over.privateSlot(edit, key)}
	}
	return privateSlot{}
}

// put stores prop under key. It panics on the zero propTable.
func (t propTable) put(key string, prop Property) {
	s := t.s
	edit := s.editor()
	if i, inBase := s.baseIndex(key); inBase {
		var found, removed bool
		s.set, found, removed = s.set.put(edit, setSlot{idx: i, prop: prop})
		if removed {
			s.gone--
		}
		if !found || removed {
			s.setCount++
		}
		return
	}
	var found bool
	s.over, found, _ = s.over.put(edit, propSlot[string]{idx: key, prop: prop})
	if !found {
		s.overCount++
		s.shadowed = s.shadowed || isShadowedKey(key)
	}
}

// remove deletes the slot stored under key, if any.
func (t propTable) remove(key string) {
	s := t.s
	if s == nil {
		return
	}
	if i, inBase := s.baseIndex(key); inBase {
		var found, removed bool
		s.set, found, removed = s.set.put(s.editor(), setSlot{idx: i, removed: true})
		if !removed {
			s.gone++
		}
		if found && !removed {
			s.setCount--
		}
		return
	}
	var found bool
	s.over, found = s.over.remove(s.editor(), key)
	if found {
		s.overCount--
	}
}

// count returns the number of slots.
func (t propTable) count() int {
	s := t.s
	if s == nil {
		return 0
	}
	n := s.overCount
	if s.base != nil {
		n += len(s.base.shape.keys) - s.gone
	}
	return n
}

// privateCount returns how many slots this table stores itself, as opposed to
// reading them from a shared base.
func (t propTable) privateCount() int {
	s := t.s
	if s == nil {
		return 0
	}
	return s.setCount + s.overCount
}

// all ranges the slots in unspecified order. As with a map, the body may put
// or remove the slot it is visiting; each slot present throughout is visited
// once.
func (t propTable) all() iter.Seq2[string, Property] {
	return t.slots(true)
}

func (t propTable) slots(includeBase bool) iter.Seq2[string, Property] {
	return func(yield func(string, Property) bool) {
		s := t.s
		if s == nil {
			return
		}
		if base := s.base; includeBase && base != nil {
			for i, key := range base.shape.keys {
				if prop, found := s.lookupBase(int32(i)); found && !yield(key, prop) {
					return
				}
			}
		}
		s.walkOverflow(yield)
	}
}

// stored visits only slots with stored values or metadata. Base placeholders
// and removed names have no values to scan during checkpoint capture.
func (t propTable) stored() iter.Seq2[string, Property] {
	return func(yield func(string, Property) bool) {
		s := t.s
		if s == nil {
			return
		}
		root := s.set
		if s.setCount != 0 {
			s.freeze()
			if !root.walk(func(slot setSlot) bool {
				if root != s.set {
					var found bool
					slot, found = s.set.lookup(slot.idx)
					if !found {
						return true
					}
				}
				return slot.removed || yield(s.base.shape.keys[slot.idx], slot.prop)
			}) {
				return
			}
		}
		s.walkOverflow(yield)
	}
}

// An iterator keeps its original keys even if its body changes the table.
// Read a visited key from the current root when the body has edited it.
func (s *propState) walkOverflow(yield func(string, Property) bool) {
	root := s.over
	if root == nil {
		return
	}
	s.freeze()
	root.walk(func(slot propSlot[string]) bool {
		if root != s.over {
			var found bool
			slot, found = s.over.lookup(slot.idx)
			if !found {
				return true
			}
		}
		return yield(slot.idx, slot.prop)
	})
}

// inheritedBase keeps an unchanged shape even if ownership or permissions
// differ. Values, definitions and versions do not pass to the child.
func (t propTable) inheritedBase(owner types.ObjID, pool *lockedPropPool) *propBase {
	s := t.s
	if s == nil || s.base == nil || s.overCount != 0 || s.gone != 0 {
		return nil
	}
	base := s.base
	for i, perms := range base.perms {
		if perms.Has(PropChown) && base.owners[i] != owner {
			return s.deriveBase(owner, pool)
		}
	}
	if !s.set.walk(func(slot setSlot) bool {
		prop := inheritedSlot(slot.prop, owner)
		return prop.owner == base.owners[slot.idx] && prop.perms == base.perms[slot.idx]
	}) {
		return s.deriveBase(owner, pool)
	}
	return base
}

// Reuse the pool's scratch slices and intern just the changed metadata.
// Overrides can add or remove PropChown, so apply them after the base.
func (s *propState) deriveBase(owner types.ObjID, pool *lockedPropPool) *propBase {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	p := pool.pool
	p.owners = append(p.owners[:0], s.base.owners...)
	p.perms = append(p.perms[:0], s.base.perms...)
	for i, perms := range p.perms {
		if perms.Has(PropChown) {
			p.owners[i] = owner
		}
	}
	s.set.walk(func(slot setSlot) bool {
		prop := inheritedSlot(slot.prop, owner)
		p.owners[slot.idx], p.perms[slot.idx] = prop.owner, prop.perms
		return true
	})
	return p.base(s.base.shape, p.owners, p.perms)
}

// sharesBase reports whether t and other read the same base, so that a slot
// neither stores itself is the same in both.
func (t propTable) sharesBase(other propTable) bool {
	return t.s != nil && other.s != nil && t.s.base == other.s.base
}

// restamp gives each slot t stores itself the version that version returns.
func (t propTable) restamp(version func(key string, prop Property) uint64) {
	s := t.s
	edit := s.editor()
	s.set = s.set.restamp(edit, func(i int32, prop Property) uint64 { return version(s.base.shape.keys[i], prop) })
	s.over = s.over.restamp(edit, version)
}

// clone returns an independent table sharing the immutable base and chunks.
func (t propTable) clone() propTable {
	s := t.s
	if s == nil {
		return newPropTable()
	}
	s.freeze()
	next := *s
	next.edit = nil
	return propTable{s: &next}
}

// propSharePool interns shapes and bases while a set of tables is shared. One
// goroutine at a time may use a pool; Fork makes another that shares its
// shapes and bases.
type propSharePool struct {
	*internedProps
	// supplies is scratch for setFromSlots.
	supplies []int32
	// Shape and base lookups borrow these buffers. New interned entries own
	// copies so the next lookup can overwrite the scratch space.
	keys   []string
	owners []types.ObjID
	perms  []PropertyPerms
}

// internedProps holds one shape per set of names and one base per shape,
// owners and perms.
type internedProps struct {
	seed   maphash.Seed
	mu     sync.Mutex // guards shapes and bases
	shapes map[uint64][]*propShape
	bases  map[uint64][]*propBase
}

func newPropSharePool() *propSharePool {
	return &propSharePool{internedProps: &internedProps{
		seed:   maphash.MakeSeed(),
		shapes: make(map[uint64][]*propShape),
		bases:  make(map[uint64][]*propBase),
	}}
}

// Fork returns a pool with the same shapes and bases, including those either
// pool makes later, for use by another goroutine.
func (p *propSharePool) Fork() *PropSharePool {
	return &propSharePool{internedProps: p.internedProps}
}

// shape returns the shared shape for keys, which must be sorted.
func (p *propSharePool) shape(keys []string) *propShape {
	var h maphash.Hash
	h.SetSeed(p.seed)
	for _, key := range keys {
		h.WriteString(key)
		h.WriteByte(0)
	}
	sum := h.Sum64()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, candidate := range p.shapes[sum] {
		if slices.Equal(candidate.keys, keys) {
			return candidate
		}
	}
	shape := &propShape{keys: slices.Clone(keys), index: make(map[string]int32, len(keys)), hash: sum}
	for i, key := range keys {
		shape.index[key] = int32(i)
		shape.shadowed = shape.shadowed || isShadowedKey(key)
	}
	p.shapes[sum] = append(p.shapes[sum], shape)
	return shape
}

func (p *propSharePool) shapeFromScratch(keys []string) *propShape {
	shape := p.shape(keys)
	clear(keys)
	p.keys = keys[:0]
	return shape
}

// base returns the shared base for a shape and its per-slot owners and
// perms.
func (p *propSharePool) base(shape *propShape, owners []types.ObjID, perms []PropertyPerms) *propBase {
	var h maphash.Hash
	h.SetSeed(p.seed)
	var word [8]byte
	binary.LittleEndian.PutUint64(word[:], shape.hash)
	h.Write(word[:])
	for i, owner := range owners {
		binary.LittleEndian.PutUint64(word[:], uint64(owner))
		h.Write(word[:])
		h.WriteByte(byte(perms[i]))
	}
	sum := h.Sum64()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, candidate := range p.bases[sum] {
		if candidate.shape == shape && slices.Equal(candidate.owners, owners) && slices.Equal(candidate.perms, perms) {
			return candidate
		}
	}
	base := &propBase{shape: shape, owners: slices.Clone(owners), perms: slices.Clone(perms)}
	p.bases[sum] = append(p.bases[sum], base)
	return base
}

// PropSharePool interns the shapes and bases of the tables built through it.
// The loader keeps one for a whole load.
type PropSharePool = propSharePool

// NewPropSharePool returns an empty pool.
func NewPropSharePool() *PropSharePool { return newPropSharePool() }

// SlotLayout says where each positional slot of a loaded object goes in a
// shared shape. A database stores an object's slots by position; objects with
// the same slot names in the same order use one layout.
type SlotLayout struct {
	shape *propShape
	// from[i] is the position of the slot that supplies shape key i. When
	// several positions carry one name, the first of them supplies it: Toast's
	// db_find_property takes the first slot whose name matches, and a
	// checkpoint (snapshotPropertyNames) writes each name once, at
	// its first position.
	from []int32
	// slots is the number of positions the layout was made for.
	slots int
}

// Slots returns the number of positional slots the layout covers.
func (l *SlotLayout) Slots() int { return l.slots }

// Layout returns the layout for slots named names[0], names[1], and so on.
// Names are folded to canonical keys here.
func (p *propSharePool) Layout(names []string) *SlotLayout {
	type keyed struct {
		key string
		at  int32
	}
	order := make([]keyed, len(names))
	for i, name := range names {
		order[i] = keyed{key: propertyNameKey(name), at: int32(i)}
	}
	slices.SortFunc(order, func(a, b keyed) int {
		if c := strings.Compare(a.key, b.key); c != 0 {
			return c
		}
		return int(a.at - b.at)
	})
	keys := slices.Grow(p.keys[:0], len(order))
	from := make([]int32, 0, len(order))
	for i, entry := range order {
		if i > 0 && order[i-1].key == entry.key {
			continue
		}
		keys = append(keys, entry.key)
		from = append(from, entry.at)
	}
	return &SlotLayout{shape: p.shapeFromScratch(keys), from: from, slots: len(names)}
}

// tableFromLayout builds the shared table of an object whose positional slots
// are slots, which must be as many as the layout covers. It reads the same as
// a table that was filled slot by slot under the layout's names and then
// shared. The table takes over the storage of slots, which must not be used
// again.
func (p *propSharePool) tableFromLayout(layout *SlotLayout, slots *LoadedSlots) propTable {
	if len(layout.from) == 0 {
		return newPropTable()
	}
	base := p.baseForSlots(layout, slots)
	set := p.setFromSlots(layout, slots)
	return propTable{s: &propState{base: base, set: propChunksFromSorted(set), setCount: len(set)}}
}

// setFromSlots returns the set of a table built from slots under layout: the
// slots that are not placeholders, at the positions that supply a name. It
// reuses the storage those slots are already in.
func (p *propSharePool) setFromSlots(layout *SlotLayout, slots *LoadedSlots) []setSlot {
	stored := slots.stored
	if len(stored) == 0 {
		return nil
	}
	// supplies[j] is the base index stored[j] supplies, or -1 when an earlier
	// slot of the same name supplies it instead.
	supplies := slices.Grow(p.supplies[:0], len(stored))[:len(stored)]
	p.supplies = supplies
	for j := range supplies {
		supplies[j] = -1
	}
	for i, at := range layout.from {
		if j, ok := slots.find(at); ok {
			supplies[j] = int32(i)
		}
	}
	slots.stored = nil

	kept := 0
	for j, idx := range supplies {
		if idx >= 0 {
			stored[kept] = setSlot{idx: idx, prop: stored[j].prop}
			kept++
		}
	}
	clear(stored[kept:])
	if kept == 0 {
		return nil
	}
	set := stored[:kept]
	slices.SortFunc(set, func(a, b setSlot) int { return cmp.Compare(a.idx, b.idx) })
	return set
}

// baseForSlots returns the shared base for a layout's shape and the owner and
// perms of each slot. It finds the same base that base would for the same
// owners and perms, and allocates only when the base is new.
func (p *propSharePool) baseForSlots(layout *SlotLayout, slots *LoadedSlots) *propBase {
	shape := layout.shape
	var h maphash.Hash
	h.SetSeed(p.seed)
	var word [8]byte
	binary.LittleEndian.PutUint64(word[:], shape.hash)
	h.Write(word[:])
	for _, at := range layout.from {
		binary.LittleEndian.PutUint64(word[:], uint64(slots.owners[at]))
		h.Write(word[:])
		h.WriteByte(byte(slots.perms[at]))
	}
	sum := h.Sum64()
	p.mu.Lock()
	defer p.mu.Unlock()
candidates:
	for _, candidate := range p.bases[sum] {
		if candidate.shape != shape {
			continue
		}
		for i, at := range layout.from {
			if candidate.owners[i] != slots.owners[at] || candidate.perms[i] != slots.perms[at] {
				continue candidates
			}
		}
		return candidate
	}
	owners := make([]types.ObjID, len(layout.from))
	perms := make([]PropertyPerms, len(layout.from))
	for i, at := range layout.from {
		owners[i] = slots.owners[at]
		perms[i] = slots.perms[at]
	}
	base := &propBase{shape: shape, owners: owners, perms: perms}
	p.bases[sum] = append(p.bases[sum], base)
	return base
}

func (t propTable) needsSharing() bool {
	return t.s != nil && t.s.base == nil && t.s.overCount != 0
}

// share moves this table onto a shared base from pool: its slot names and
// each slot's owner and perms go to the base, and only the slots that are
// not plain placeholders stay private. What the table reads as is unchanged.
// A table that already has a base, or has no slots, is left alone.
//
// It rewrites the table in place, so every alias sees the result. It must not
// run while another goroutine can read the table.
func (t propTable) share(pool *propSharePool) {
	s := t.s
	if !t.needsSharing() {
		return
	}
	keys := slices.Grow(pool.keys[:0], s.overCount)
	s.over.walk(func(slot propSlot[string]) bool {
		keys = append(keys, slot.idx)
		return true
	})
	shape := pool.shapeFromScratch(keys)

	pool.owners = slices.Grow(pool.owners[:0], len(shape.keys))[:len(shape.keys)]
	pool.perms = slices.Grow(pool.perms[:0], len(shape.keys))[:len(shape.keys)]
	private := 0
	i := 0
	s.over.walk(func(slot propSlot[string]) bool {
		prop := slot.prop
		pool.owners[i] = prop.owner
		pool.perms[i] = prop.perms
		if !isBasePlaceholder(prop) {
			private++
		}
		i++
		return true
	})
	base := pool.base(shape, pool.owners, pool.perms)

	var set []setSlot
	if private > 0 {
		set = make([]setSlot, 0, private)
		i = 0
		s.over.walk(func(slot propSlot[string]) bool {
			if prop := slot.prop; !isBasePlaceholder(prop) {
				set = append(set, setSlot{idx: int32(i), prop: prop})
			}
			i++
			return true
		})
	}
	*s = propState{base: base, set: propChunksFromSorted(set), setCount: len(set)}
}
