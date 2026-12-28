package format

import (
	"bytes"
	"fmt"
	"time"
	"unsafe"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// A LogGroup is every change to saved state between two moments, each thing in
// it as it was at the later one.
type LogGroup struct {
	Clock uint64 // the store clock at that moment
	Time  time.Time
	// Whole says that Connections and Finalizations are everything there was,
	// not only what changed. The first group of a file is whole.
	Whole         bool
	Objects       []store.ChangedObject
	Waifs         []types.Value
	Tasks         []LogTask
	MaxObject     *types.ObjID
	Pending       *[]types.Value
	Finalizations []store.FinalizationChange
	Recycled      []types.Value // WAIFs that need no :recycle verb any more
	Connections   []store.ConnectionChange
}

// LogTask is a change to one task.
type LogTask struct {
	ID int64
	// State is the task as it was when it last stopped, or nil if only its row
	// changed. Order sorts tasks with equal start times.
	State *task.Snapshot
	Order int64
	// Gone says the task is over. Resumed gives a suspended task Wake.
	Gone, Resumed bool
	Wake          types.Value
}

// What a group says of an object or a task.
const (
	logGone = iota
	logWhole
	logChanged
	logQueued
	logSuspended
	logInterrupted
	logResumed
	logEnd = -1
)

// Bits of a property slot's record.
const (
	logSlotClear = 1 << iota
	logSlotDefined
	logSlotRemoved
)

// LogEncoder writes the groups of one log file. It names a WAIF, a shared set
// of property slots or a property name in full once and by number afterwards,
// and writes of an object it has written before only what changed, so groups
// have to be read back in order from the first.
type LogEncoder struct {
	w     *Writer
	text  bytes.Buffer
	pin   *store.LogPin
	err   error
	known map[types.ObjID]*store.Object
	waifs map[types.WaifIdentity]int
	// unwritten are the WAIFs named whose properties the group still lacks.
	unwritten   []types.Value
	keys        map[string]int
	bases       map[*store.SlotBase]int
	definitions map[definition]int
	saved       map[definition]store.DefinitionPlace
}

// definition is a property name as a WAIF tells definitions apart: by the
// string, not its text (types.WaifLayout).
type definition struct {
	text   *byte
	length int
}

func definitionOf(name string) definition {
	if name == "" {
		return definition{}
	}
	return definition{unsafe.StringData(name), len(name)}
}

// NewLogEncoder starts a log file at the moment pin holds. saved are the WAIF
// property definitions the checkpoint of that moment has.
func NewLogEncoder(saved []store.DefinitionPlace) *LogEncoder {
	e := &LogEncoder{
		known:       make(map[types.ObjID]*store.Object),
		waifs:       make(map[types.WaifIdentity]int),
		keys:        make(map[string]int),
		bases:       make(map[*store.SlotBase]int),
		definitions: make(map[definition]int),
		saved:       make(map[definition]store.DefinitionPlace, len(saved)),
	}
	for _, place := range saved {
		e.saved[definitionOf(place.Name)] = place
	}
	e.w = NewWriter(&e.text, store.Snapshot{})
	e.w.log = e
	return e
}

// Encode returns group as one record. pin holds the store at the group's
// moment. The result is valid until the next call. After an error the encoder
// cannot be used again.
func (e *LogEncoder) Encode(group *LogGroup, pin *store.LogPin) ([]byte, error) {
	e.text.Reset()
	e.pin = pin
	defer func() { e.pin = nil }()
	e.ints(int64(group.Clock), group.Time.UnixNano(), logBool(group.Whole))
	for _, change := range group.Objects {
		e.object(change)
	}
	e.ints(logEnd)
	if group.MaxObject != nil {
		e.ints(1, int64(*group.MaxObject))
	} else {
		e.ints(0)
	}
	for i := range group.Tasks {
		e.task(&group.Tasks[i])
	}
	e.ints(logEnd)
	e.ints(int64(len(group.Finalizations)))
	for _, f := range group.Finalizations {
		e.ints(int64(f.Batch), logBool(f.Settled), int64(f.AnonymousFrom))
		e.values(f.Waifs)
	}
	e.values(group.Recycled)
	if group.Pending != nil {
		e.ints(1)
		e.values(*group.Pending)
	} else {
		e.ints(0)
	}
	e.ints(int64(len(group.Connections)))
	for _, conn := range group.Connections {
		e.ints(conn.ID, int64(conn.Player), int64(conn.Listener), logBool(conn.Closed))
	}
	var unnamed []types.Value
	for _, waif := range group.Waifs {
		// The checkpoint can hold one this file has not named.
		if _, named := e.waifs[waif.WaifIdentity()]; named {
			e.unwritten = append(e.unwritten, waif)
		} else {
			unnamed = append(unnamed, waif)
		}
	}
	e.values(unnamed)
	written := make(map[types.WaifIdentity]struct{})
	// Writing a WAIF can name others.
	for len(e.unwritten) != 0 && e.err == nil {
		waif := e.unwritten[len(e.unwritten)-1]
		e.unwritten = e.unwritten[:len(e.unwritten)-1]
		if _, done := written[waif.WaifIdentity()]; !done {
			written[waif.WaifIdentity()] = struct{}{}
			e.waifProperties(waif)
		}
	}
	e.ints(logEnd)
	e.check(e.w.Flush())
	return e.text.Bytes(), e.err
}

func (e *LogEncoder) check(err error) {
	if e.err == nil {
		e.err = err
	}
}

func logBool(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (e *LogEncoder) ints(first int64, rest ...int64) {
	e.check(e.w.writeIntFields('\n', first, rest...))
}

func (e *LogEncoder) line(text string)        { e.check(e.w.writeDBString(text)) }
func (e *LogEncoder) value(value types.Value) { e.check(e.w.writeValue(value)) }

func (e *LogEncoder) values(values []types.Value) {
	e.ints(int64(len(values)))
	for _, value := range values {
		e.value(value)
	}
}

func (e *LogEncoder) object(change store.ChangedObject) {
	prev, next := e.known[change.ID], change.Image
	if next == nil || next.IsRecycled() {
		delete(e.known, change.ID)
		e.ints(logGone, int64(change.ID))
		return
	}
	kind := int64(logChanged)
	if prev == nil {
		kind = logWhole
	}
	e.known[change.ID] = next
	d := store.DiffImages(prev, next)
	e.ints(kind, int64(d.ID), int64(d.Flags), int64(d.Owner), int64(d.Location), logBool(d.Anonymous), int64(d.PropDefsCount))
	e.line(d.Name)
	e.value(d.LastMove)
	for _, ids := range [...]store.IDsDiff{d.Parents, d.Children, d.Contents} {
		e.ints(int64(ids.Head), int64(ids.Tail), int64(len(ids.Insert)))
		for _, id := range ids.Insert {
			e.ints(int64(id))
		}
	}
	if d.VerbsChanged {
		e.ints(int64(len(d.Verbs)))
		for _, verb := range d.Verbs {
			e.verb(verb)
		}
	} else {
		e.ints(logEnd)
	}
	if d.DefinitionsChanged {
		e.ints(int64(len(d.Definitions)))
		for _, name := range d.Definitions {
			e.definition(name)
		}
	} else {
		e.ints(logEnd)
	}
	e.ints(logBool(d.BaseChanged))
	if d.BaseChanged {
		e.base(d.Base)
	}
	e.ints(int64(len(d.Slots)), int64(len(d.Named)))
	for i := range d.Slots {
		e.ints(int64(d.Slots[i].Index))
		e.slot(&d.Slots[i])
	}
	for i := range d.Named {
		e.key(d.Named[i].Key)
		e.slot(&d.Named[i])
	}
}

func (e *LogEncoder) verb(verb store.VerbDiff) {
	e.ints(int64(verb.Same))
	if verb.Same >= 0 {
		return
	}
	e.check(e.w.writeVerbMetadata(verb.View))
	if !verb.View.HasProgram {
		e.ints(logEnd)
		return
	}
	e.ints(int64(len(verb.View.Code)))
	for _, line := range verb.View.Code {
		e.line(line)
	}
}

func (e *LogEncoder) slot(slot *store.SlotDiff) {
	view := &slot.Slot
	bits := int64(0)
	if view.Clear {
		bits |= logSlotClear
	}
	if view.Defined {
		bits |= logSlotDefined
	}
	if slot.Removed {
		e.ints(logSlotRemoved)
		return
	}
	e.ints(bits, int64(view.Owner), int64(view.Perms))
	if !view.Clear {
		e.change(slot.Old, view.Value)
	}
}

// change writes value whole, or as what differs from old in a map.
func (e *LogEncoder) change(old, value types.Value) {
	if !old.IsNone() && old.Type() == types.TYPE_MAP && value.Type() == types.TYPE_MAP {
		type pair struct{ key, old, value types.Value }
		var removed []types.Value
		var set []pair
		types.MapDiff(old, value, func(key, old, value types.Value) {
			set = append(set, pair{key, old, value})
		}, func(key types.Value) { removed = append(removed, key) })
		if 2*(len(set)+len(removed)) <= value.Len() || len(set) == 1 && len(removed) == 0 {
			e.ints(1)
			e.values(removed)
			e.ints(int64(len(set)))
			for _, p := range set {
				e.value(p.key)
				e.change(p.old, p.value)
			}
			return
		}
	}
	e.ints(0)
	e.value(value)
}

// number writes the number of a thing and reports whether this is the first
// time, when the caller goes on to write the thing.
func number[K comparable](e *LogEncoder, numbers map[K]int, thing K) (first bool) {
	n, known := numbers[thing]
	if !known {
		n = len(numbers)
		numbers[thing] = n
	}
	e.ints(int64(n))
	return !known
}

func (e *LogEncoder) key(key string) {
	if number(e, e.keys, key) {
		e.line(key)
	}
}

func (e *LogEncoder) definition(name string) {
	id := definitionOf(name)
	if !number(e, e.definitions, id) {
		return
	}
	e.line(name)
	if place, ok := e.saved[id]; ok {
		e.ints(int64(place.Object), int64(place.Index))
	} else {
		e.ints(logEnd)
	}
}

func (e *LogEncoder) base(base *store.SlotBase) {
	if base == nil {
		e.ints(logEnd)
		return
	}
	if !number(e, e.bases, base) {
		return
	}
	e.ints(int64(base.Len()))
	for i := range base.Len() {
		key, owner, perms := base.At(i)
		e.key(key)
		e.ints(int64(owner), int64(perms))
	}
}

func (e *LogEncoder) task(t *LogTask) {
	switch {
	case t.Gone:
		e.ints(logGone, t.ID)
		return
	case t.State != nil:
		state := *t.State
		kind := int64(logSuspended)
		switch {
		case state.VM == nil && state.Fork != nil:
			kind = logQueued
		case state.IsInterruptedForPersistence():
			kind = logInterrupted
		}
		if kind != logQueued && (state.VM == nil || len(state.VM.Frames) == 0) {
			e.check(fmt.Errorf("task %d has no state to save", t.ID))
			return
		}
		e.ints(kind, t.ID, t.Order)
		switch kind {
		case logQueued:
			e.check(e.w.writeQueuedTask(state))
		case logInterrupted:
			e.check(e.w.writeInterruptedTask(state))
		default:
			e.check(e.w.writeSuspendedTask(state))
		}
	}
	if t.Resumed {
		e.ints(logResumed, t.ID)
		e.value(t.Wake)
	}
}

// writeWaifNumber writes a reference to a WAIF.
func (e *LogEncoder) writeWaifNumber(waif types.Value) error {
	if number(e, e.waifs, waif.WaifIdentity()) {
		e.line(waif.WaifIdentity().String())
		e.ints(int64(waif.Class()), int64(waif.Owner()))
		e.unwritten = append(e.unwritten, waif)
	}
	return e.err
}

func (e *LogEncoder) waifProperties(waif types.Value) {
	image, ok := e.pin.Waif(waif)
	if !ok {
		e.check(fmt.Errorf("WAIF %v has no image at clock %d", waif.WaifIdentity(), e.pin.Clock()))
		return
	}
	class := waif.Class()
	if image.InvalidClass() {
		class = types.ObjNothing
	}
	e.ints(int64(e.waifs[waif.WaifIdentity()]), int64(class))
	if layout := image.Layout(); layout == nil {
		e.ints(logEnd)
	} else {
		e.ints(int64(len(layout.Names())))
		for _, name := range layout.Names() {
			e.definition(name)
		}
	}
	image.VisitProperties(func(name string, value types.Value) {
		e.key(name)
		e.value(value)
	})
	e.ints(logEnd)
}

// logAnonymousNumber is how a log file names an anonymous object: by its
// identity in the server that wrote the file.
func logAnonymousNumber(id types.ObjID) types.ObjID {
	if id >= store.AnonymousIdentityBase {
		return id - store.AnonymousIdentityBase
	}
	return id
}
