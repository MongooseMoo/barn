package store

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
	"pgregory.net/rapid"
)

// The commit-history property drives interleaved snapshot transactions and
// coarse live operations on one store and replays every successful commit, in
// commit order, on a second store built the same way. It checks:
//
//   - the committed state of the two stores is equal after every publication;
//   - a commit that validated its reads (one with staged writes, store_txn_commit.go:269,
//     or any CommitAndRenewCarryingReads boundary) gives every operation the
//     result it gives at the commit point: a read whose value another commit
//     changed after the snapshot must make the commit fail validation
//     (validateReadsLocked, store_txn_validation.go:32);
//   - a transaction with no staged writes reads exactly the committed state at
//     its snapshot, however many commits land after it;
//   - a commit fails only when something was published since its snapshot;
//   - reads carried across a boundary are still current at the final commit.
//
// Property reads go through FindPropertyRenewing, as the VM's do, and every
// property slot starts hot, so a stale read may move the transaction to the
// current clock; the replay at the commit point reads plainly and must give
// the same results. #0.m holds a map read and written per key as the VM's
// keyed access does: a fetch of the map, later the entry it reads (with other
// operations of the transaction in between, and a read of #0.a just before,
// as in #0.m[#0.a]), and keyed assignments that also set #0.a (#1859). A fetch
// still unread at a boundary is dropped, as when its index expression raises.
//
// The store records no dependency for an object that does not exist in the
// transaction's view (Valid, store_txn_objects.go:39-53), so an operation on
// such an object is not compared against the commit point.

func FuzzStoreCommitsMatchSerialReplay(f *testing.F) {
	// MakeFuzz interprets bytes as Rapid choices, not serialized operations.
	f.Add(make([]byte, 128))
	seed := make([]byte, 16*1024)
	_, _ = rand.New(rand.NewSource(811)).Read(seed)
	f.Add(seed)
	f.Fuzz(rapid.MakeFuzz(storeCommitsMatchSerialReplay))
}

var (
	historyProps   = []string{"a", "b", "c", "m"}
	historyVerbs   = []string{"v0", "v1"}
	historyMapKeys = []string{"x", "y", "z"}
)

// historyCapture is a keyed fetch of #0.m whose entry is not read yet.
type historyCapture struct {
	value types.Value
	keyed bool
}

type historyReadKind uint8

const (
	readValid historyReadKind = iota
	readParents
	readChildren
	readVerbNames
	readDefined
	readProp
	readVerb
	readInheritedVerb
)

type historyReadKey struct {
	kind historyReadKind
	obj  types.ObjID
	name string
}

// historyRead returns what one read gives through tx, rendered for comparison.
func historyRead(tx *StoreTxn, k historyReadKey) string {
	switch k.kind {
	case readValid:
		return fmt.Sprint(tx.Valid(k.obj))
	case readParents:
		ids, ec := tx.Parents(k.obj)
		return fmt.Sprint(ids, ec)
	case readChildren:
		ids, ec := tx.Children(k.obj)
		return fmt.Sprint(ids, ec)
	case readVerbNames:
		names, ec := tx.VerbNames(k.obj)
		return fmt.Sprint(names, ec)
	case readDefined:
		names, ec := tx.DefinedPropertyNames(k.obj)
		return fmt.Sprint(names, ec)
	case readProp:
		p, ec := tx.FindProperty(k.obj, k.name)
		if ec != types.E_NONE {
			return ec.String()
		}
		return fmt.Sprintf("%s owner=%d clear=%v defined=%v", p.Value, p.Owner, p.Clear, p.Defined)
	case readInheritedVerb:
		v, at, err := tx.FindVerb(k.obj, k.name)
		if err != nil {
			return "no verb"
		}
		return fmt.Sprint(at, v.Names, v.Code)
	default:
		v, err := tx.FindVerbOnObject(k.obj, k.name)
		if err != nil {
			return "no verb"
		}
		return fmt.Sprint(v.Names, v.Code)
	}
}

// historyKeys lists every read the dump takes for ids 0..maxID.
func historyKeys(maxID types.ObjID) []historyReadKey {
	var keys []historyReadKey
	for id := types.ObjID(0); id <= maxID; id++ {
		for _, kind := range []historyReadKind{readValid, readParents, readChildren, readVerbNames, readDefined} {
			keys = append(keys, historyReadKey{kind: kind, obj: id})
		}
		for _, name := range historyProps {
			keys = append(keys, historyReadKey{kind: readProp, obj: id, name: name})
		}
		for _, name := range historyVerbs {
			keys = append(keys, historyReadKey{kind: readVerb, obj: id, name: name},
				historyReadKey{kind: readInheritedVerb, obj: id, name: name})
		}
	}
	return keys
}

type historyDump struct {
	maxID types.ObjID
	reads map[historyReadKey]string
}

func dumpHistory(tx *StoreTxn, maxID types.ObjID) historyDump {
	d := historyDump{maxID: maxID, reads: make(map[historyReadKey]string)}
	for _, k := range historyKeys(maxID) {
		d.reads[k] = historyRead(tx, k)
	}
	return d
}

// diff names the first key whose reads differ, or "" when the dumps agree.
func (d historyDump) diff(other historyDump) string {
	for _, k := range historyKeys(max(d.maxID, other.maxID)) {
		if d.reads[k] != other.reads[k] {
			return fmt.Sprintf("%+v: %q vs %q", k, d.reads[k], other.reads[k])
		}
	}
	return ""
}

type historyOpKind uint8

const (
	opRead historyOpKind = iota
	opCreate
	opSet
	opDefine
	opClear
	opDeleteDefined
	opRecycle
	opDeleteVerb
	opSetVerbCode
	opAddVerb
	opChangeParents
	opMapFetch    // the map of #0.m[key], before the key is evaluated
	opMapEntry    // [key] of the most recent unread fetch
	opMapWrite    // #0.m[key] = value
	lastHistoryOp = opMapWrite
)

type historyOp struct {
	kind historyOpKind
	read historyReadKey
	// obj is the object op acts on (read.obj for a read; a create's parent).
	obj   types.ObjID
	name  string
	value int64
	// parents are the new parents of a change of parents.
	parents []types.ObjID
	// created is the id a create allocated; the replay creates the same id.
	created types.ObjID
	// absent is set when an object operand did not exist in the txn's view.
	absent bool
	result string
}

func (op historyOp) String() string {
	return fmt.Sprintf("{kind:%d read:%+v obj:#%d name:%q value:%d parents:%v created:#%d absent:%v result:%q}",
		op.kind, op.read, op.obj, op.name, op.value, op.parents, op.created, op.absent, op.result)
}

// apply runs op on tx and returns its rendered result. On the replay store,
// forceID makes a create allocate the id the original commit published. caps
// holds the transaction's unread keyed fetches. With renew, property reads go
// through FindPropertyRenewing, as the VM's do, and apply returns the
// transaction to use from then on; the replay reads plainly, since renewal
// must not show at the commit point.
func (op *historyOp) apply(tx *StoreTxn, forceID func(types.ObjID), caps *[]historyCapture, renew bool) (string, *StoreTxn) {
	switch op.kind {
	case opRead:
		if op.read.kind == readProp {
			return historyReadProp(tx, op.read.obj, op.read.name, renew)
		}
		return historyRead(tx, op.read), tx
	case opMapEntry:
		// The index expression reads hot #0.a, which may renew the transaction
		// between the fetch and the entry, as #0.m[#0.a] can (#1859).
		a, tx := historyReadProp(tx, 0, "a", renew)
		return "a=" + a + " " + op.applyEntry(tx, caps), tx
	case opMapWrite:
		// Like the commit in #1859 that moves #0.a and an entry of #0.m together.
		if ec := tx.SetPropertyValue(0, "a", types.NewInt(op.value)); ec != types.E_NONE {
			return ec.String(), tx
		}
	}
	return op.applyOne(tx, forceID, caps), tx
}

// historyReadProp is historyRead of objID.name, renewing tx at a stale hot read
// when renew is set.
func historyReadProp(tx *StoreTxn, objID types.ObjID, name string, renew bool) (string, *StoreTxn) {
	if !renew {
		return historyRead(tx, historyReadKey{kind: readProp, obj: objID, name: name}), tx
	}
	p, ec, tx := tx.FindPropertyRenewing(objID, name)
	if ec != types.E_NONE {
		return ec.String(), tx
	}
	return fmt.Sprintf("%s owner=%d clear=%v defined=%v", p.Value, p.Owner, p.Clear, p.Defined), tx
}

// applyEntry reads the entry op names from the most recent unread fetch.
func (op *historyOp) applyEntry(tx *StoreTxn, caps *[]historyCapture) string {
	if len(*caps) == 0 {
		return "no fetch"
	}
	c := (*caps)[len(*caps)-1]
	*caps = (*caps)[:len(*caps)-1]
	if c.value.Type() != types.TYPE_MAP {
		return "E_TYPE"
	}
	key := types.NewStr(op.name)
	if c.keyed {
		tx.ObserveMapKey(op.obj, "m", c.value, key)
	}
	v, ok := c.value.MapGet(key)
	return fmt.Sprint(v, ok)
}

// applyOne runs every op that cannot renew the transaction.
func (op *historyOp) applyOne(tx *StoreTxn, forceID func(types.ObjID), caps *[]historyCapture) string {
	switch op.kind {
	case opMapFetch:
		view, keyed, ec := tx.MapPropertyForKey(op.obj, "m", false)
		if ec != types.E_NONE {
			return ec.String()
		}
		*caps = append(*caps, historyCapture{value: view.Value, keyed: keyed})
		return "fetched"
	case opMapWrite:
		view, _, ec := tx.MapPropertyForKey(op.obj, "m", true)
		if ec != types.E_NONE {
			return ec.String()
		}
		if view.Value.Type() != types.TYPE_MAP {
			return "E_TYPE"
		}
		key := types.NewStr(op.name)
		return tx.SetPropertyMapKey(op.obj, "m", key, view.Value.MapSet(key, types.NewInt(op.value)), 0).String()
	case opCreate:
		if !tx.Valid(op.obj) {
			return "no parent"
		}
		if forceID != nil {
			forceID(op.created)
		}
		id, ec := tx.CreateObject([]types.ObjID{op.obj}, types.ObjNothing)
		op.created = id
		return ec.String()
	case opSet:
		return tx.SetPropertyValue(op.obj, op.name, types.NewInt(op.value)).String()
	case opDefine:
		return tx.DefineProperty(op.obj, op.name, NewProperty(types.NewInt(op.value), op.obj, PropRead|PropWrite, false, true)).String()
	case opClear:
		return tx.ClearPropertyOverride(op.obj, op.name).String()
	case opDeleteDefined:
		return tx.DeleteDefinedProperty(op.obj, op.name).String()
	case opRecycle:
		handled, ec := tx.RecycleObject(op.obj)
		return fmt.Sprint(handled, ec)
	case opDeleteVerb:
		resolved, err := tx.ResolveVerbOnObject(op.obj, op.name)
		if err != nil {
			return "no verb"
		}
		return tx.DeleteResolvedVerb(resolved).String()
	case opAddVerb:
		_, ec := tx.AddVerb(op.obj, historyVerb(op.name))
		return ec.String()
	case opChangeParents:
		return changeHistoryParents(tx, op.obj, op.parents)
	default:
		return tx.SetVerbCode(op.obj, op.name, []string{fmt.Sprintf("return %d;", op.value)}).String()
	}
}

type historyTxn struct {
	tx *StoreTxn
	// caps are the keyed fetches whose entry is not read yet.
	caps []historyCapture
	// ops is the current segment: everything since the snapshot or the last
	// boundary.
	ops []historyOp
	// begin is the committed state when the segment's snapshot was taken.
	begin historyDump
	// carried holds reads from earlier segments with their value at the
	// boundary that carried them.
	carried map[historyReadKey]string
	// published is commitHistory.published when the segment began.
	published int
}

type commitHistory struct {
	// published counts the publications so far.
	published int
	lastObj   types.ObjID // the last object an op drew
	t         *rapid.T
	real, ref *Store
	txns      [3]*historyTxn
}

// historyBystander is an object no operation here names.
const historyBystander types.ObjID = 4

// newHistoryStore builds #0 defining a, #1 (child of #0) defining b with verb
// v0, #2 (child of #1), #3 (child of #0) and the bystander.
func newHistoryStore(t *rapid.T) *Store {
	s := NewStore()
	if err := s.Add(NewObject(0, types.ObjNothing)); err != nil {
		t.Fatal(err)
	}
	d := s.DirectTxn()
	for _, parent := range []types.ObjID{0, 1, 0} {
		if _, ec := d.CreateObject([]types.ObjID{parent}, types.ObjNothing); ec != types.E_NONE {
			t.Fatalf("create under #%d: %s", parent, ec)
		}
	}
	if _, ec := d.CreateObject(nil, types.ObjNothing); ec != types.E_NONE {
		t.Fatalf("create bystander: %s", ec)
	}
	for id, name := range []string{"a", "b"} {
		id := types.ObjID(id)
		if ec := d.DefineProperty(id, name, NewProperty(types.NewInt(0), id, PropRead|PropWrite, false, true)); ec != types.E_NONE {
			t.Fatalf("define #%d.%s: %s", id, name, ec)
		}
	}
	m := types.NewMap([][2]types.Value{{types.NewStr("x"), types.NewInt(0)}, {types.NewStr("y"), types.NewInt(0)}})
	if ec := d.DefineProperty(0, "m", NewProperty(m, 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatalf("define #0.m: %s", ec)
	}
	// Every property slot starts hot, so a stale read of one renews.
	for id := types.ObjID(0); id <= 3; id++ {
		for _, name := range historyProps {
			s.MarkHotProperty(id, name)
		}
	}
	if _, ec := s.AddVerb(1, historyVerb("v0")); ec != types.E_NONE {
		t.Fatalf("add verb: %s", ec)
	}
	return s
}

func historyVerb(name string) Verb {
	return NewVerb([]string{name}, 0, VerbRead|VerbExecute, VerbArgs{This: "this", Prep: "none", That: "none"}, []string{"return 0;"})
}

func storeCommitsMatchSerialReplay(t *rapid.T) {
	h := &commitHistory{t: t, real: newHistoryStore(t), ref: newHistoryStore(t)}
	defer h.releaseAll()
	h.requireSameCommitted("setup")
	steps := rapid.IntRange(1, 80).Draw(t, "steps")
	for range steps {
		if rapid.IntRange(0, 7).Draw(t, "coarse") == 0 {
			h.coarse()
			continue
		}
		slot := rapid.IntRange(0, len(h.txns)-1).Draw(t, "slot")
		if h.txns[slot] == nil {
			h.txns[slot] = h.begin(h.real.BeginSnapshot(0), nil)
		}
		switch rapid.IntRange(0, 11).Draw(t, "txn step") {
		case 0:
			h.commit(slot)
		case 1:
			h.txns[slot].tx.Release()
			h.txns[slot] = nil
		case 2:
			h.boundary(slot)
		case 3:
			h.rereadSnapshot(slot)
		default:
			h.operate(slot)
		}
	}
}

func (h *commitHistory) releaseAll() {
	for i, ht := range h.txns {
		if ht != nil {
			ht.tx.Release()
			h.txns[i] = nil
		}
	}
}

func (h *commitHistory) begin(tx *StoreTxn, carried map[historyReadKey]string) *historyTxn {
	return &historyTxn{tx: tx, begin: h.committedDump(h.ref), carried: carried, published: h.published}
}

func (h *commitHistory) dumpRange() types.ObjID {
	return max(h.real.maxObjectID(), h.ref.maxObjectID()) + 1
}

func (h *commitHistory) committedDump(s *Store) historyDump {
	return dumpHistory(s.DirectTxn(), h.dumpRange())
}

func (h *commitHistory) requireSameCommitted(after string) {
	if diff := h.committedDump(h.real).diff(h.committedDump(h.ref)); diff != "" {
		h.t.Fatalf("after %s the committed state differs from the serial replay: %s", after, diff)
	}
	if got, want := h.real.LowestFreeID(), h.ref.LowestFreeID(); got != want {
		h.t.Fatalf("after %s LowestFreeID is #%d, serial replay #%d", after, got, want)
	}
}

func (h *commitHistory) drawObject(label string) types.ObjID {
	id := types.ObjID(rapid.IntRange(0, int(h.dumpRange())-1).Draw(h.t, label))
	if id >= historyBystander {
		id++
	}
	return id
}

func (h *commitHistory) drawOp() historyOp {
	t := h.t
	// Five even bits, since rapid's ranges favor their low end. Values past the
	// last kind are reads too, so about a fifth of ops read.
	bits := 0
	for range 5 {
		bits <<= 1
		if rapid.Bool().Draw(t, "op bit") {
			bits++
		}
	}
	kind := historyOpKind(bits / 2)
	if kind > lastHistoryOp {
		kind = opRead
	}
	// Half of the ops stay on the object of the one before.
	if !rapid.Bool().Draw(t, "same object") {
		h.lastObj = h.drawObject("object")
	}
	op := historyOp{
		kind:  kind,
		obj:   h.lastObj,
		value: int64(rapid.IntRange(0, 3).Draw(t, "value")),
	}
	switch kind {
	case opRead:
		op.read = historyReadKey{kind: historyReadKind(rapid.IntRange(0, int(readInheritedVerb)).Draw(t, "read")), obj: op.obj}
		switch op.read.kind {
		case readProp:
			op.read.name = rapid.SampledFrom(historyProps).Draw(t, "prop")
		case readVerb, readInheritedVerb:
			op.read.name = rapid.SampledFrom(historyVerbs).Draw(t, "verb")
		}
	case opDeleteVerb, opSetVerbCode, opAddVerb:
		op.name = rapid.SampledFrom(historyVerbs).Draw(t, "verb")
	case opChangeParents:
		op.parents = make([]types.ObjID, rapid.IntRange(0, 2).Draw(t, "parents"))
		for i := range op.parents {
			op.parents[i] = h.drawObject("new parent")
		}
	case opMapFetch, opMapEntry, opMapWrite:
		op.obj = 0
		op.name = rapid.SampledFrom(historyMapKeys).Draw(t, "key")
	default:
		op.name = rapid.SampledFrom(historyProps).Draw(t, "prop")
	}
	return op
}

func (h *commitHistory) operate(slot int) {
	ht := h.txns[slot]
	op := h.drawOp()
	// tx.object records no read, so peeking leaves the read set as op makes it.
	op.absent = !validLiveObject(ht.tx.object(op.obj))
	for _, parent := range op.parents {
		op.absent = op.absent || !validLiveObject(ht.tx.object(parent))
	}
	unwritten := !ht.tx.HasWrites()
	var next *StoreTxn
	op.result, next = op.apply(ht.tx, nil, &ht.caps, true)
	if next != ht.tx {
		// Renewed at the current clock, which the serial store holds.
		ht.tx = next
		ht.begin = h.committedDump(h.ref)
	}
	if op.kind == opRead && unwritten {
		if want, ok := ht.begin.reads[op.read]; ok && op.result != want {
			h.t.Fatalf("txn %d read %+v = %q, but its snapshot held %q", slot, op.read, op.result, want)
		}
	}
	ht.ops = append(ht.ops, op)
}

// rereadSnapshot reads the whole dump through a txn with nothing staged and
// requires the committed state at its snapshot.
func (h *commitHistory) rereadSnapshot(slot int) {
	ht := h.txns[slot]
	if ht.tx.HasWrites() {
		return
	}
	got := dumpHistory(ht.tx, ht.begin.maxID)
	if diff := got.diff(ht.begin); diff != "" {
		h.t.Fatalf("txn %d snapshot changed after later commits: %s", slot, diff)
	}
}

func (h *commitHistory) commit(slot int) {
	ht := h.txns[slot]
	h.txns[slot] = nil
	defer ht.tx.Release()
	validated := ht.tx.HasWrites()
	h.commitUnrelated()
	if ec := ht.tx.Commit(); ec != types.E_NONE {
		h.requireConflict(slot, ht, ec)
		return
	}
	if validated {
		h.requireCarriedCurrent(slot, ht)
		h.replay(slot, ht)
	}
	h.requireSameCommitted(fmt.Sprintf("txn %d commit", slot))
}

func (h *commitHistory) boundary(slot int) {
	ht := h.txns[slot]
	h.commitUnrelated()
	next, _, ec := ht.tx.CommitAndRenewCarryingReads()
	if ec != types.E_NONE {
		h.requireConflict(slot, ht, ec)
		ht.tx.Release()
		h.txns[slot] = nil
		return
	}
	h.requireCarriedCurrent(slot, ht)
	h.replay(slot, ht)
	h.requireSameCommitted(fmt.Sprintf("txn %d boundary", slot))
	carried := make(map[historyReadKey]string)
	refTx := h.ref.DirectTxn()
	keep := func(k historyReadKey) {
		if v := historyRead(refTx, k); !isMissingRead(v) {
			carried[k] = v
		}
	}
	for k := range ht.carried {
		keep(k)
	}
	for _, op := range ht.ops {
		if op.kind == opRead && !op.absent {
			keep(op.read)
		}
	}
	h.txns[slot] = h.begin(next, carried)
}

// commitUnrelated publishes a write no transaction here reads. A commit that
// follows no other would skip the check of its reads.
func (h *commitHistory) commitUnrelated() {
	tx := h.real.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.SetObjectName(historyBystander, "renamed"); ec != types.E_NONE {
		h.t.Fatal(ec)
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		h.t.Fatal(ec)
	}
}

// requireConflict checks that a transaction that failed to commit had something
// to lose to: one that began after the last publication conflicts with nothing,
// and would fail the same way on every retry.
func (h *commitHistory) requireConflict(slot int, ht *historyTxn, ec types.ErrorCode) {
	if ht.published == h.published {
		h.t.Fatalf("txn %d failed to commit (%s, stale on %s) though nothing was published since it began; segment %v",
			slot, ec, ht.tx.StaleReads(4), ht.ops)
	}
}

// isMissingRead reports a read of something gone; the boundary drops such
// reads from the carried set (store_txn_commit.go:103-107).
func isMissingRead(v string) bool {
	return v == "false" || v == "no verb" || strings.Contains(v, "E_")
}

// requireCarriedCurrent checks, at a validated commit, the reads an earlier
// boundary carried: they must not have changed since that boundary.
func (h *commitHistory) requireCarriedCurrent(slot int, ht *historyTxn) {
	refTx := h.ref.DirectTxn()
	for k, want := range ht.carried {
		if got := historyRead(refTx, k); got != want {
			h.t.Fatalf("txn %d committed although carried read %+v changed from %q to %q", slot, k, want, got)
		}
	}
}

// replay applies the segment's ops on the serial store at the commit point;
// each must give the result it gave the committed transaction.
func (h *commitHistory) replay(slot int, ht *historyTxn) {
	h.published++
	tx := h.ref.BeginSnapshot(0)
	defer tx.Release()
	forceID := func(id types.ObjID) {
		h.ref.ids.highWater.Store(int64(id) - 1)
	}
	highWater := h.ref.highWater()
	var caps []historyCapture
	for i := range ht.ops {
		op := ht.ops[i]
		if op.absent {
			if op.kind == opMapEntry && len(caps) > 0 {
				caps = caps[:len(caps)-1] // the transaction read this fetch's entry
			}
			continue
		}
		got, _ := op.apply(tx, forceID, &caps, false)
		if op.kind == opCreate && op.created != ht.ops[i].created {
			h.t.Fatalf("replay created #%d, commit published #%d", op.created, ht.ops[i].created)
		}
		highWater = max(highWater, h.ref.highWater())
		h.ref.ids.highWater.Store(int64(highWater))
		if got != op.result {
			h.t.Fatalf("txn %d committed, but op %d %s gives %q at the commit point; segment %v",
				slot, i, op, got, ht.ops)
		}
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		h.t.Fatalf("serial replay of txn %d failed to commit: %s", slot, ec)
	}
}

// changeHistoryParents is chparents() without its permission checks
// (builtins/objects_hierarchy.go).
func changeHistoryParents(tx *StoreTxn, obj types.ObjID, parents []types.ObjID) string {
	if !tx.Valid(obj) {
		return "E_INVARG"
	}
	for _, p := range parents {
		if !tx.Valid(p) {
			return "E_INVARG"
		}
	}
	for _, p := range parents {
		if tx.HasAncestor(p, obj) {
			return "E_RECMOVE"
		}
	}
	if len(parents) == 2 && parents[0] == parents[1] {
		return "E_INVARG"
	}
	conflict, ec := tx.HasDuplicatePropertyInAncestry(parents)
	if ec == types.E_NONE && !conflict {
		conflict, ec = tx.HasChparentPropertyConflict(obj, parents)
	}
	if ec != types.E_NONE || conflict {
		return "E_INVARG"
	}
	return tx.ChangeParents(obj, parents, nil).String()
}

// coarse runs one live store operation on both stores, as a coarse builtin
// does while its task holds the commit gate exclusively.
func (h *commitHistory) coarse() {
	h.published++
	t := h.t
	obj := h.drawObject("coarse object")
	var describe string
	var run func(s *Store) string
	switch rapid.IntRange(0, 4).Draw(t, "coarse op") {
	case 0:
		name := rapid.SampledFrom(historyVerbs).Draw(t, "verb")
		describe = fmt.Sprintf("add verb #%d:%s", obj, name)
		run = func(s *Store) string { _, ec := s.AddVerb(obj, historyVerb(name)); return ec.String() }
	case 1:
		name := rapid.SampledFrom(historyVerbs).Draw(t, "verb")
		describe = fmt.Sprintf("delete verb #%d:%s", obj, name)
		run = func(s *Store) string { return s.DeleteVerb(obj, name).String() }
	case 2:
		parent := h.drawObject("new parent") - 1
		parents := []types.ObjID{}
		if parent >= 0 {
			parents = []types.ObjID{parent}
		}
		describe = fmt.Sprintf("chparent #%d %v", obj, parents)
		run = func(s *Store) string {
			return changeHistoryParents(s.DirectTxn(), obj, parents)
		}
	case 3:
		describe = fmt.Sprintf("recycle #%d", obj)
		run = func(s *Store) string { return fmt.Sprint(s.Recycle(obj) == nil) }
	default:
		newID := h.real.LowestFreeID()
		if newID >= obj {
			return
		}
		describe = fmt.Sprintf("renumber #%d to #%d", obj, newID)
		run = func(s *Store) string { return fmt.Sprint(s.Renumber(obj, newID) == nil) }
	}
	grant, err := h.real.AcquireExclusive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := run(h.real)
	grant.Release()
	if want := run(h.ref); got != want {
		t.Fatalf("%s gives %q, serial replay %q", describe, got, want)
	}
	h.requireSameCommitted(describe)
}

// The same property on generated histories, which reach longer ones than the
// fuzzer's mutated bytes do. -rapid.checks sets how many.
func TestStoreCommitsMatchSerialReplay(t *testing.T) {
	rapid.Check(t, storeCommitsMatchSerialReplay)
}
