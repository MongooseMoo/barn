package format

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// LogReplay brings a loaded checkpoint up to the last group applied. Call
// StartFile before the first group of each log file and Finish after the last.
type LogReplay struct {
	database *Database
	log      logReplay
	started  bool
}

// logReplay is the state of a replay. The numbers a file gives to things hold
// within that file; the rest carries on from one file to the next.
type logReplay struct {
	database *Database

	keys        []string
	definitions []string
	bases       []*replayBase
	waifNumbers []types.Value

	objects map[types.ObjID]*replayObject // by the file's ids
	waifs   map[types.WaifIdentity]types.Value
	// anonymous maps the ids of the server that wrote the log to those of the
	// loaded database.
	anonymous map[types.ObjID]types.ObjID
	// Objects made since the checkpoint keep their order: this is added to
	// each of their ids.
	createdOffset types.ObjID
	created       []types.ObjID // their loaded ids

	maxObject   types.ObjID
	tasks       map[int64]*replayTask
	whole       bool // a whole group was applied
	batches     map[uint64]*replayBatch
	pending     []types.Value
	connections map[int64]ActiveConnection
}

type replayBase struct {
	keys   []string
	owners []types.ObjID
	perms  []store.PropertyPerms
}

type replayObject struct {
	builder                     *store.ObjectBuilder
	parents, children, contents []types.ObjID
	verbs                       []replayVerb
	definitions                 []string
	base                        *replayBase
	slots                       map[int]replaySlot
	named                       map[string]replaySlot
}

type replayVerb struct {
	verb       store.Verb
	hasProgram bool
	code       []string
}

type replaySlot struct {
	removed, clear, defined bool
	owner                   types.ObjID
	perms                   store.PropertyPerms
	value                   types.Value
}

type replayTask struct {
	start, order int64
	queued       *QueuedTask
	suspended    *SuspendedTask
}

type replayBatch struct {
	waifs         []types.Value
	anonymousFrom types.ObjID
}

// NewLogReplay prepares to apply the log that follows database's checkpoint.
// saved are the identities its things had in the server that wrote both.
func NewLogReplay(database *Database, saved Identities) (*LogReplay, error) {
	if database.Version != 17 {
		return nil, fmt.Errorf("a commit log cannot follow a database of format version %d", database.Version)
	}
	if len(saved.Waifs) != len(database.savedWaifs) {
		return nil, fmt.Errorf("the commit log follows a database with %d WAIFs, and this one has %d", len(saved.Waifs), len(database.savedWaifs))
	}
	r := &LogReplay{database: database}
	l := &r.log
	*l = logReplay{
		database:    database,
		waifs:       make(map[types.WaifIdentity]types.Value, len(database.savedWaifs)),
		anonymous:   make(map[types.ObjID]types.ObjID, len(saved.Anonymous)),
		maxObject:   types.ObjNothing,
		tasks:       make(map[int64]*replayTask),
		batches:     make(map[uint64]*replayBatch),
		connections: make(map[int64]ActiveConnection),
	}
	for i, loaded := range database.savedWaifs {
		l.waifs[saved.Waifs[i]] = loaded.waif
	}
	for number, id := range saved.Anonymous {
		l.anonymous[id] = store.LoadedAnonymousIdentity(number)
	}
	for _, obj := range database.AnonymousObjs {
		l.createdOffset = max(l.createdOffset, obj.ID()-store.AnonymousIdentityBase+1)
	}
	for id := range database.Objects {
		l.maxObject = max(l.maxObject, id)
	}
	for _, id := range database.RecycledObjs {
		l.maxObject = max(l.maxObject, id)
	}
	// Saved tasks come in the order they are due in; logged ones that start in
	// the same second follow them.
	order := int64(-len(database.QueuedTasks) - len(database.SuspendedTasks))
	for _, queued := range database.QueuedTasks {
		l.tasks[queued.ID] = &replayTask{start: queued.StartTime, order: order, queued: queued}
		order++
	}
	for _, suspended := range database.SuspendedTasks {
		l.tasks[suspended.Snapshot.ID] = &replayTask{start: suspended.Snapshot.StartTime.Unix(), order: order, suspended: suspended}
		order++
	}
	return r, nil
}

// StartFile prepares for the groups of the next log file.
func (r *LogReplay) StartFile() error {
	// A file names definitions by where they were when it started.
	if err := r.log.buildObjects(); err != nil {
		return err
	}
	r.started = true
	l := &r.log
	l.keys, l.definitions, l.bases, l.waifNumbers = nil, nil, nil, nil
	l.objects = make(map[types.ObjID]*replayObject)
	return nil
}

// Apply applies one group, as LogEncoder.Encode wrote it.
func (r *LogReplay) Apply(group []byte) error {
	if !r.started {
		return errors.New("commit log group before the start of its file")
	}
	r.database.log = &r.log
	r.database.loadedStrings = newLoadedStringPool()
	defer func() { r.database.log, r.database.loadedStrings = nil, nil }()
	reader := bufio.NewReader(bytes.NewReader(group))
	d := &logDecoder{replay: &r.log, r: reader}
	d.group()
	if d.err == nil {
		if _, err := reader.ReadByte(); err == nil {
			d.err = errors.New("text after the end of the group")
		}
	}
	return d.err
}

// Finish leaves the database as it was at the last group.
func (r *LogReplay) Finish() error {
	l, database := &r.log, r.database
	if err := l.buildObjects(); err != nil {
		return err
	}
	r.started = false
	recycled := database.RecycledObjs[:0]
	highest := types.ObjNothing
	for _, id := range database.RecycledObjs {
		if id <= l.maxObject {
			recycled = append(recycled, id)
			highest = max(highest, id)
		}
	}
	for id := range database.Objects {
		highest = max(highest, id)
	}
	if highest < l.maxObject {
		recycled = append(recycled, l.maxObject)
	}
	database.RecycledObjs = recycled

	tasks := make([]*replayTask, 0, len(l.tasks))
	for _, t := range l.tasks {
		tasks = append(tasks, t)
	}
	slices.SortFunc(tasks, func(a, b *replayTask) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.order, b.order))
	})
	database.QueuedTasks, database.SuspendedTasks = nil, nil
	for _, t := range tasks {
		if t.queued != nil {
			database.QueuedTasks = append(database.QueuedTasks, t.queued)
		} else {
			database.SuspendedTasks = append(database.SuspendedTasks, t.suspended)
		}
	}

	if !l.whole {
		return nil
	}
	database.ActiveConnections = nil
	for _, id := range sortedKeys(l.connections) {
		database.ActiveConnections = append(database.ActiveConnections, l.connections[id])
	}
	database.PendingFinalizations = l.finalizations()
	return nil
}

func sortedKeys[K cmp.Ordered, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// finalizations lists what may still have to be recycled. The server that
// loads it checks what each is still referred to by.
func (l *logReplay) finalizations() []types.Value {
	waifs := types.NewWaifSet(nil)
	var others []types.Value
	add := func(values []types.Value) {
		for _, value := range values {
			if value.Type() == types.TYPE_WAIF {
				waifs.Add(value)
			} else {
				others = append(others, value)
			}
		}
	}
	add(l.pending)
	anonymous := make(map[types.ObjID]struct{})
	// A task can have let go of any of them, or ended with the server. One
	// request has all from the lowest up looked at.
	if len(l.database.AnonymousObjs) != 0 {
		lowest := slices.MinFunc(l.database.AnonymousObjs, func(a, b *store.ObjectBuilder) int { return cmp.Compare(a.ID(), b.ID()) })
		anonymous[lowest.ID()] = struct{}{}
	}
	// These are saved nowhere yet if nothing refers to them.
	for _, id := range l.created {
		anonymous[id] = struct{}{}
	}
	for _, number := range sortedKeys(l.batches) {
		batch := l.batches[number]
		add(batch.waifs)
		if batch.anonymousFrom == types.ObjNothing {
			continue
		}
		for id, loaded := range l.anonymous {
			if id >= batch.anonymousFrom {
				anonymous[loaded] = struct{}{}
			}
		}
	}
	for _, obj := range l.database.AnonymousObjs {
		if _, wanted := anonymous[obj.ID()]; wanted {
			others = append(others, types.NewAnon(obj.ID()))
		}
	}
	return append(waifs.Values, others...)
}

// buildObjects puts the objects of the file just applied in the database.
func (l *logReplay) buildObjects() error {
	database := l.database
	anonymous := make(map[types.ObjID]*store.ObjectBuilder)
	gone := make(map[types.ObjID]struct{})
	for id, obj := range l.objects {
		if id >= store.AnonymousIdentityBase {
			loaded := l.anonymousID(id)
			if obj == nil {
				gone[loaded] = struct{}{}
			} else {
				anonymous[loaded] = obj.build()
			}
			continue
		}
		if obj == nil {
			if _, existed := database.Objects[id]; existed {
				database.RecycledObjs = append(database.RecycledObjs, id)
			}
			delete(database.Objects, id)
			continue
		}
		database.Objects[id] = obj.build()
	}
	if len(l.objects) != 0 {
		database.RecycledObjs = slices.DeleteFunc(database.RecycledObjs, func(id types.ObjID) bool {
			return database.Objects[id] != nil
		})
	}
	l.objects = nil
	if len(anonymous)+len(gone) == 0 {
		return nil
	}
	kept := database.AnonymousObjs[:0]
	for _, obj := range database.AnonymousObjs {
		if _, recycled := gone[obj.ID()]; recycled {
			continue
		}
		if changed := anonymous[obj.ID()]; changed != nil {
			obj = changed
			delete(anonymous, obj.ID())
		}
		kept = append(kept, obj)
	}
	for _, id := range sortedKeys(anonymous) {
		kept = append(kept, anonymous[id])
	}
	database.AnonymousObjs = kept
	return nil
}

func (o *replayObject) build() *store.ObjectBuilder {
	b := o.builder
	b.SetParents(slices.Clone(o.parents))
	b.SetChildren(slices.Clone(o.children))
	b.SetContents(slices.Clone(o.contents))
	for _, verb := range o.verbs {
		index := b.AppendVerb(verb.verb)
		if verb.hasProgram {
			b.SetVerbCodeByIndex(index, verb.code)
		}
	}
	properties := make(map[string]store.Property, len(o.named))
	put := func(key string, slot replaySlot) {
		properties[key] = store.NewProperty(slot.value, slot.owner, slot.perms, slot.clear, slot.defined)
	}
	if base := o.base; base != nil {
		for i, key := range base.keys {
			slot, own := o.slots[i]
			if !own {
				slot = replaySlot{clear: true, owner: base.owners[i], perms: base.perms[i], value: types.None}
			}
			if !slot.removed {
				put(key, slot)
			}
		}
	}
	for key, slot := range o.named {
		put(key, slot)
	}
	b.ResetProperties(properties, o.definitions)
	return b
}

// anonymousID returns the loaded id for one of the server that wrote the log.
func (l *logReplay) anonymousID(id types.ObjID) types.ObjID {
	loaded, known := l.anonymous[id]
	if !known {
		loaded = id + l.createdOffset
		l.anonymous[id] = loaded
		l.created = append(l.created, loaded)
	}
	return loaded
}

func (l *logReplay) anonymousValue(number types.ObjID) types.Value {
	if number < 0 {
		return types.NewAnon(number)
	}
	return types.NewAnon(l.anonymousID(store.AnonymousIdentityBase + number))
}

func (l *logReplay) readWaif(r *bufio.Reader) (types.Value, error) {
	d := &logDecoder{replay: l, r: r}
	number := d.int()
	if d.err != nil || number < 0 || number > int64(len(l.waifNumbers)) {
		return types.None, d.fail("WAIF %d of %d", number, len(l.waifNumbers))
	}
	if number < int64(len(l.waifNumbers)) {
		return l.waifNumbers[number], nil
	}
	identity, err := types.ParseWaifIdentity(d.line())
	fields := d.ints(2)
	if d.err != nil || err != nil {
		return types.None, d.fail("WAIF %d: %v", number, err)
	}
	waif, known := l.waifs[identity]
	if !known {
		waif = types.NewWaifWithIdentity(types.ObjID(fields[0]), types.ObjID(fields[1]), identity)
		l.waifs[identity] = waif
		l.database.savedWaifs = append(l.database.savedWaifs, waifLoadData{waif: waif})
	}
	l.waifNumbers = append(l.waifNumbers, waif)
	return waif, nil
}

// logDecoder reads one group. After an error every read gives zero values.
type logDecoder struct {
	replay *logReplay
	r      *bufio.Reader
	err    error
}

func (d *logDecoder) fail(format string, args ...any) error {
	if d.err == nil {
		d.err = fmt.Errorf("commit log group: "+format, args...)
	}
	return d.err
}

func (d *logDecoder) check(err error) {
	if err != nil {
		_ = d.fail("%w", err)
	}
}

// ints reads a line of exactly n numbers.
func (d *logDecoder) ints(n int) []int64 {
	numbers := d.intsUpTo(n)
	if d.err == nil && len(numbers) != n {
		_ = d.fail("%d numbers in a line of %d", len(numbers), n)
	}
	if d.err != nil {
		return make([]int64, n)
	}
	return numbers
}

func (d *logDecoder) intsUpTo(n int) []int64 {
	if d.err != nil {
		return nil
	}
	line, err := readLineBytes(d.r)
	if err != nil {
		_ = d.fail("read numbers: %w", err)
		return nil
	}
	numbers := make([]int64, 0, n)
	for _, field := range bytes.Fields(line) {
		number, err := strconv.ParseInt(string(field), 10, 64)
		if err != nil || len(numbers) == n {
			_ = d.fail("line %q, want up to %d numbers", line, n)
			return nil
		}
		numbers = append(numbers, number)
	}
	return numbers
}

func (d *logDecoder) int() int64 { return d.ints(1)[0] }

// count reads how many things follow, or -1.
func (d *logDecoder) count() int {
	n := d.int()
	if n < logEnd || int64(int(n)) != n {
		_ = d.fail("count %d", n)
	}
	if d.err != nil {
		return 0
	}
	return int(n)
}

func (d *logDecoder) line() string {
	if d.err != nil {
		return ""
	}
	line, err := readDBString(d.r)
	d.check(err)
	return line
}

func (d *logDecoder) value() types.Value {
	if d.err != nil {
		return types.None
	}
	value, err := d.replay.database.readValue(d.r)
	d.check(err)
	return value
}

func (d *logDecoder) values() []types.Value {
	n := d.count()
	values := make([]types.Value, 0, min(max(n, 0), maxTrustedCount))
	for range n {
		values = append(values, d.value())
		if d.err != nil {
			return nil
		}
	}
	return values
}

func (d *logDecoder) group() {
	l := d.replay
	header := d.ints(3)
	now := time.Unix(0, header[1])
	if whole := header[2] != 0; whole {
		l.whole = true
		clear(l.batches)
		clear(l.connections)
		l.pending = nil
	}
	for d.err == nil && d.object() {
	}
	if numbers := d.intsUpTo(2); len(numbers) == 2 {
		l.maxObject = types.ObjID(numbers[1])
	}
	for d.err == nil && d.task(now) {
	}
	for range d.count() {
		f := d.ints(3)
		d.finalization(uint64(f[0]), f[1] != 0, types.ObjID(f[2]), d.values())
	}
	recycled := d.values()
	if d.int() != 0 {
		l.pending = d.values()
	}
	for _, waif := range recycled {
		l.pending = withoutWaif(l.pending, waif)
		for _, batch := range l.batches {
			batch.waifs = withoutWaif(batch.waifs, waif)
		}
	}
	for range d.count() {
		conn := d.ints(4)
		if conn[3] != 0 {
			delete(l.connections, conn[0])
		} else {
			l.connections[conn[0]] = ActiveConnection{Player: types.ObjID(conn[1]), Listener: types.ObjID(conn[2])}
		}
	}
	d.values() // names the changed WAIFs that nothing above does
	for d.err == nil && d.waif() {
	}
}

func withoutWaif(values []types.Value, waif types.Value) []types.Value {
	return slices.DeleteFunc(values, func(value types.Value) bool {
		return value.Type() == types.TYPE_WAIF && value.WaifIdentity() == waif.WaifIdentity()
	})
}

func (d *logDecoder) finalization(number uint64, settled bool, from types.ObjID, waifs []types.Value) {
	l := d.replay
	if settled {
		for earlier := range l.batches {
			if earlier <= number {
				delete(l.batches, earlier)
			}
		}
		return
	}
	batch := l.batches[number]
	if batch == nil {
		batch = &replayBatch{anonymousFrom: types.ObjNothing}
		l.batches[number] = batch
	}
	batch.waifs = append(batch.waifs, waifs...)
	if from != types.ObjNothing && (batch.anonymousFrom == types.ObjNothing || from < batch.anonymousFrom) {
		batch.anonymousFrom = from
	}
}

func (d *logDecoder) object() bool {
	header := d.intsUpTo(7)
	if len(header) == 1 && header[0] == logEnd {
		return false
	}
	objects := d.replay.objects
	if len(header) == 2 && header[0] == logGone {
		objects[types.ObjID(header[1])] = nil
		return true
	}
	if len(header) != 7 || header[0] != logWhole && header[0] != logChanged {
		_ = d.fail("object header %v", header)
		return false
	}
	id := types.ObjID(header[1])
	obj := objects[id]
	switch {
	case header[0] == logWhole:
		obj = &replayObject{slots: make(map[int]replaySlot), named: make(map[string]replaySlot)}
		objects[id] = obj
	case obj == nil:
		_ = d.fail("changes to object %d, which the file has not named", id)
		return false
	}
	loaded := id
	if id >= store.AnonymousIdentityBase {
		loaded = d.replay.anonymousID(id)
	}
	b := store.NewObjectBuilder(loaded)
	obj.builder = b
	b.SetFlags(store.ObjectFlags(header[2]))
	b.SetOwner(types.ObjID(header[3]))
	b.SetLocation(types.ObjID(header[4]))
	b.SetAnonymous(header[5] != 0)
	b.SetPropDefsCount(int(header[6]))
	b.SetName(d.line())
	b.SetLastMove(d.value())
	obj.parents = d.ids(obj.parents)
	obj.children = d.ids(obj.children)
	obj.contents = d.ids(obj.contents)
	if n := d.count(); n >= 0 {
		verbs := make([]replayVerb, 0, min(n, maxTrustedCount))
		for range n {
			verbs = append(verbs, d.verb(obj.verbs))
			if d.err != nil {
				return false
			}
		}
		obj.verbs = verbs
	}
	if n := d.count(); n >= 0 {
		obj.definitions = d.definitions(n)
	}
	if d.int() != 0 {
		obj.base = d.base()
		clear(obj.slots)
		clear(obj.named)
	}
	counts := d.ints(2)
	for i := int64(0); i < counts[0] && d.err == nil; i++ {
		index := int(d.int())
		if obj.base == nil || index < 0 || index >= len(obj.base.keys) {
			_ = d.fail("property slot %d of object %d", index, id)
			return false
		}
		obj.slots[index] = d.slot(obj.slots[index].value)
	}
	for i := int64(0); i < counts[1] && d.err == nil; i++ {
		key := d.key()
		if slot := d.slot(obj.named[key].value); slot.removed {
			delete(obj.named, key)
		} else {
			obj.named[key] = slot
		}
	}
	return d.err == nil
}

func (d *logDecoder) ids(old []types.ObjID) []types.ObjID {
	header := d.ints(3)
	head, tail, inserted := header[0], header[1], header[2]
	if head < 0 || tail < 0 || inserted < 0 || head+tail > int64(len(old)) {
		_ = d.fail("%d and %d ids kept of %d", head, tail, len(old))
		return nil
	}
	ids := slices.Clone(old[:head])
	for i := int64(0); i < inserted && d.err == nil; i++ {
		ids = append(ids, types.ObjID(d.int()))
	}
	return append(ids, old[int64(len(old))-tail:]...)
}

func (d *logDecoder) verb(old []replayVerb) replayVerb {
	if same := d.int(); same >= 0 {
		if same >= int64(len(old)) {
			_ = d.fail("verb %d of %d", same, len(old))
			return replayVerb{}
		}
		return old[same]
	}
	if d.err != nil {
		return replayVerb{}
	}
	verb, err := readVerbMetadata(d.r)
	d.check(err)
	lines := d.count()
	if lines < 0 {
		return replayVerb{verb: verb}
	}
	code := make([]string, 0, min(lines, maxTrustedCount))
	for i := 0; i < lines && d.err == nil; i++ {
		code = append(code, d.line())
	}
	return replayVerb{verb: verb, hasProgram: true, code: code}
}

func (d *logDecoder) slot(old types.Value) replaySlot {
	header := d.intsUpTo(3)
	if len(header) == 1 && header[0] == logSlotRemoved {
		return replaySlot{removed: true}
	}
	if len(header) != 3 {
		_ = d.fail("property slot %v", header)
		return replaySlot{}
	}
	slot := replaySlot{
		clear: header[0]&logSlotClear != 0, defined: header[0]&logSlotDefined != 0,
		owner: types.ObjID(header[1]), perms: store.PropertyPerms(header[2]), value: types.None,
	}
	if !slot.clear {
		slot.value = d.change(old)
	}
	return slot
}

func (d *logDecoder) change(old types.Value) types.Value {
	if d.int() == 0 {
		return d.value()
	}
	if d.err != nil || old.IsNone() || old.Type() != types.TYPE_MAP {
		_ = d.fail("changes to a map that is not there")
		return types.None
	}
	value := old
	for _, key := range d.values() {
		value = value.MapDelete(key)
	}
	for range d.count() {
		key := d.value()
		if d.err != nil {
			return types.None
		}
		earlier, found := old.MapGet(key)
		if !found {
			earlier = types.None
		}
		value = value.MapSet(key, d.change(earlier))
	}
	return value
}

func (d *logDecoder) key() string {
	l := d.replay
	return numbered(d, &l.keys, d.line)
}

func (d *logDecoder) definitions(n int) []string {
	names := make([]string, 0, min(n, maxTrustedCount))
	for i := 0; i < n && d.err == nil; i++ {
		names = append(names, numbered(d, &d.replay.definitions, d.newDefinition))
	}
	return names
}

func (d *logDecoder) newDefinition() string {
	name := d.line()
	place := d.intsUpTo(2)
	if len(place) != 2 {
		return name
	}
	obj := d.replay.database.Objects[types.ObjID(place[0])]
	if obj == nil || place[1] < 0 || place[1] >= int64(len(obj.PropOrder())) || obj.PropOrder()[place[1]] != name {
		_ = d.fail("%q is not definition %d of object %d", name, place[1], place[0])
		return ""
	}
	return obj.PropOrder()[place[1]]
}

func (d *logDecoder) base() *replayBase {
	n := d.int()
	if n == logEnd {
		return nil
	}
	return numberedAs(d, n, &d.replay.bases, func() *replayBase {
		base := &replayBase{}
		for i, n := 0, d.count(); i < n && d.err == nil; i++ {
			base.keys = append(base.keys, d.key())
			fields := d.ints(2)
			base.owners = append(base.owners, types.ObjID(fields[0]))
			base.perms = append(base.perms, store.PropertyPerms(fields[1]))
		}
		return base
	})
}

// numbered reads the number of a thing, and the thing itself at first mention.
func numbered[T any](d *logDecoder, things *[]T, read func() T) T {
	return numberedAs(d, d.int(), things, read)
}

func numberedAs[T any](d *logDecoder, n int64, things *[]T, read func() T) (thing T) {
	if d.err != nil || n < 0 || n > int64(len(*things)) {
		_ = d.fail("thing %d of %d", n, len(*things))
		return thing
	}
	if n == int64(len(*things)) {
		*things = append(*things, read())
	}
	return (*things)[n]
}

func (d *logDecoder) task(now time.Time) bool {
	header := d.intsUpTo(3)
	switch {
	case len(header) == 1 && header[0] == logEnd:
		return false
	case len(header) < 2:
		_ = d.fail("task header %v", header)
		return false
	}
	kind, id, l := header[0], header[1], d.replay
	switch kind {
	case logGone:
		delete(l.tasks, id)
		return true
	case logResumed:
		wake := d.value()
		if t := l.tasks[id]; t != nil && t.suspended != nil && d.err == nil {
			// The state may be the checkpoint's own.
			resumed := *t.suspended
			resumed.Snapshot.State = task.TaskQueued
			resumed.Snapshot.StartTime = now
			resumed.Snapshot.WakeValue = wake
			resumed.Snapshot.WakeErrorAsValue = false
			l.tasks[id] = &replayTask{start: now.Unix(), order: t.order, suspended: &resumed}
		} else {
			_ = d.fail("resume of task %d, which is not suspended", id)
		}
		return d.err == nil
	}
	if len(header) != 3 {
		_ = d.fail("task header %v", header)
		return false
	}
	t := &replayTask{order: header[2]}
	var err error
	switch kind {
	case logQueued:
		if t.queued, err = l.database.readQueuedTask(d.r); err == nil {
			t.start = t.queued.StartTime
		}
	case logSuspended:
		if t.suspended, err = l.database.readSuspendedTask(d.r); err == nil {
			t.start = t.suspended.Snapshot.StartTime.Unix()
		}
	case logInterrupted:
		if t.suspended, err = l.database.readInterruptedTask(d.r); err == nil {
			t.start = t.suspended.Snapshot.StartTime.Unix()
		}
	default:
		err = fmt.Errorf("task record of kind %d", kind)
	}
	d.check(err)
	l.tasks[id] = t
	return d.err == nil
}

func (d *logDecoder) waif() bool {
	header := d.intsUpTo(2)
	if len(header) == 1 && header[0] == logEnd {
		return false
	}
	l := d.replay
	if len(header) != 2 || header[0] < 0 || header[0] >= int64(len(l.waifNumbers)) {
		_ = d.fail("WAIF header %v", header)
		return false
	}
	var layout *types.WaifLayout
	if n := d.count(); n >= 0 {
		names := d.definitions(n)
		for _, name := range names {
			if name == "" || name[0] != ':' {
				_ = d.fail("WAIF property definition %q", name)
				return false
			}
		}
		layout = types.NewWaifLayout(names)
	}
	properties := make(map[string]types.Value)
	for d.err == nil {
		n := d.int()
		if n == logEnd {
			break
		}
		key := numberedAs(d, n, &l.keys, d.line)
		properties[key] = d.value()
	}
	if d.err == nil {
		l.waifNumbers[header[0]].SetLoadedWaifImage(types.ObjID(header[1]), properties, layout)
	}
	return d.err == nil
}
