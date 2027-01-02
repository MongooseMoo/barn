package store

import (
	"errors"
	"maps"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

var errWriteRefused = errors.New("refused")

func TestCachedPropertySurvivesMovedAndFrozenSlots(t *testing.T) {
	s, id, _ := elisionFixture(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	_, outcome, ec, err := tx.WriteLocalProperty(id, "aliases", types.NewInt(1), func(PropertyView) error { return nil })
	if outcome != LocalWriteDone || ec != types.E_NONE || err != nil {
		t.Fatalf("stage: %v %v %v", outcome, ec, err)
	}
	table := tx.objects.value(id).properties
	// Insert before and after the cached slot and force a leaf split.
	for i := range propChunkSize + 1 {
		table.put("a"+string(rune('A'+i)), NewProperty(types.NewInt(int64(i)), id, 0, false, true))
	}
	table.put("z", NewProperty(types.NewInt(9), id, 0, false, true))
	assert := func(table propTable, key string, want int64) {
		t.Helper()
		if p, ok := table.lookup(key); !ok || p.value != types.NewInt(want) {
			t.Fatalf("slot %s: %v %v", key, p.value, ok)
		}
	}
	if !tx.WriteCachedProperty(id, "aliases", id, types.NewInt(2)) {
		t.Fatal("miss after split")
	}
	assert(table, "aliases", 2)
	assert(table, "aA", 0)
	assert(table, "z", 9)
	frozen := table.clone()
	if !tx.WriteCachedProperty(id, "aliases", id, types.NewInt(3)) {
		t.Fatal("miss after freeze")
	}
	assert(frozen, "aliases", 2)
	assert(table, "aliases", 3)
}

func TestCachedPropertyUsesCurrentAccessAndValue(t *testing.T) {
	s, parent, child := elisionFixture(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.DefineProperty(parent, "private", NewProperty(types.NewInt(0), parent, 0, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	_, result, ec, err := tx.WriteLocalProperty(parent, "private", types.NewInt(1), func(PropertyView) error { return nil })
	if result != LocalWriteDone || ec != types.E_NONE || err != nil {
		t.Fatalf("first write: %v %v %v", result, ec, err)
	}
	if _, ok := tx.CachedProperty(parent, "private", child); ok || tx.WriteCachedProperty(parent, "private", child, types.NewInt(2)) {
		t.Fatal("borrowed authority")
	}
	if !tx.WriteCachedProperty(parent, "private", parent, types.NewInt(3)) {
		t.Fatal("owner write")
	}
	if v, ok := tx.CachedProperty(parent, "private", parent); !ok || v != types.NewInt(3) {
		t.Fatalf("read %v %v", v, ok)
	}
	if ec := tx.SetPropertyInfo(parent, "private", &child, nil); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if tx.WriteCachedProperty(parent, "private", parent, types.NewInt(4)) {
		t.Fatal("stale owner")
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if v, ec := s.DirectTxn().PropertyValue(parent, "private"); ec != types.E_NONE || v != types.NewInt(3) {
		t.Fatalf("committed %v %v", v, ec)
	}
}

// writeLocalPropertyBySteps is what WriteLocalProperty replaces: the calls the
// VM made for objID.name = value before it, with their outcomes in its terms.
func writeLocalPropertyBySteps(tx *StoreTxn, objID types.ObjID, name string, value types.Value, check func(PropertyView) error) (types.Value, LocalWriteOutcome, types.ErrorCode, error) {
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

type stagedWrite struct {
	name    string
	value   types.Value
	clear   bool
	orig    types.Value
	hasOrig bool
}

// txnRecord is what a write leaves in a transaction that validation, commit,
// and later reads in the transaction depend on.
type txnRecord struct {
	scalarReads, propertyScans, propertyShapeScans map[types.ObjID]uint64
	existenceReads                                 map[types.ObjID]uint64
	propertyReads                                  map[propertyReadKey]uint64
	owned                                          map[types.ObjID]objectFacets
	writes                                         map[propertyWriteKey]stagedWrite
	elisions                                       uint64
}

func recordTxn(tx *StoreTxn) txnRecord {
	writes := make(map[propertyWriteKey]stagedWrite, len(tx.propertyWrites))
	for key, w := range tx.propertyWrites {
		writes[key] = stagedWrite{name: w.name, value: w.prop.value, clear: w.prop.clear, orig: w.orig.value, hasOrig: w.hasOrig}
	}
	return txnRecord{
		scalarReads:        tx.scalarReads.cloneMap(),
		existenceReads:     tx.existenceReads.cloneMap(),
		propertyScans:      tx.propertyScans.cloneMap(),
		propertyShapeScans: tx.propertyShapeScans.cloneMap(),
		propertyReads:      tx.propertyReads.cloneMap(),
		owned:              maps.Clone(tx.owned),
		writes:             writes,
		elisions:           tx.store.PropertyWriteElisions(),
	}
}

// recordTxn, with an overwrite's narrower read (markOverwrite) counted as the
// ordinary read SetPropertyValue marks.
func recordOverwrites(tx *StoreTxn) txnRecord {
	r := recordTxn(tx)
	for key, read := range tx.accessReads.all {
		if _, ok := r.propertyReads[key]; !ok {
			if r.propertyReads == nil {
				r.propertyReads = make(map[propertyReadKey]uint64)
			}
			r.propertyReads[key] = read.version
		}
	}
	return r
}

func sameIDMap[K comparable, V comparable](a, b map[K]V) bool {
	return len(a) == len(b) && (len(a) == 0 || maps.Equal(a, b))
}

func (r txnRecord) differs(o txnRecord) string {
	switch {
	case !sameIDMap(r.scalarReads, o.scalarReads):
		return "scalarReads"
	case !sameIDMap(r.existenceReads, o.existenceReads):
		return "existenceReads"
	case !sameIDMap(r.propertyScans, o.propertyScans):
		return "propertyScans"
	case !sameIDMap(r.propertyShapeScans, o.propertyShapeScans):
		return "propertyShapeScans"
	case !sameIDMap(r.propertyReads, o.propertyReads):
		return "propertyReads"
	case !sameIDMap(r.owned, o.owned):
		return "owned"
	case r.elisions != o.elisions:
		return "elisions"
	case len(r.writes) != len(o.writes):
		return "propertyWrites"
	}
	for key, w := range r.writes {
		x, ok := o.writes[key]
		if !ok || w.name != x.name || !w.value.Identical(x.value) || w.clear != x.clear || w.hasOrig != x.hasOrig || !w.orig.Identical(x.orig) {
			return "propertyWrites"
		}
	}
	return ""
}

// WriteLocalProperty records the reads and writes, an overwrite's as an access
// (TestOverwritePair in package vm), and returns exactly the outcome, of the ObjectExists, LocalProperty, check, SetPropertyValue
// sequence it replaces, in every case the VM can reach: a staged write, a
// same-value elision, a repeat write in one transaction, a clear inherited
// slot, a name the object does not hold, a refused write (whose read must
// stay), a missing object and a recycled one.
func TestWriteLocalPropertyMatchesStepwiseWrite(t *testing.T) {
	allow := func(PropertyView) error { return nil }
	refuse := func(PropertyView) error { return errWriteRefused }
	type step struct {
		obj   func(parent, child, recycled types.ObjID) types.ObjID
		name  string
		value types.Value
		check func(PropertyView) error
	}
	onParent := func(parent, _, _ types.ObjID) types.ObjID { return parent }
	onChild := func(_, child, _ types.ObjID) types.ObjID { return child }
	onRecycled := func(_, _, recycled types.ObjID) types.ObjID { return recycled }
	onMissing := func(_, _, _ types.ObjID) types.ObjID { return 9999 }
	cases := []struct {
		name  string
		steps []step
	}{
		{"staged", []step{{onParent, "aliases", types.NewInt(1), allow}}},
		{"name case differs", []step{{onParent, "ALIASES", types.NewInt(1), allow}}},
		{"same value elided", []step{{onParent, "aliases", strList("a", "b"), allow}}},
		{"repeat writes", []step{
			{onParent, "aliases", types.NewInt(1), allow},
			{onParent, "aliases", types.NewInt(2), allow},
			{onParent, "aliases", types.NewInt(2), allow},
			{onParent, "aliases", strList("a", "b"), allow},
		}},
		{"clear inherited slot", []step{{onChild, "aliases", strList("a", "b"), allow}}},
		{"child then parent", []step{
			{onChild, "aliases", types.NewInt(3), allow},
			{onParent, "aliases", types.NewInt(4), allow},
		}},
		{"alternating cached writes", []step{
			{onChild, "aliases", types.NewInt(3), allow},
			{onParent, "aliases", types.NewInt(4), allow},
			{onChild, "aliases", types.NewInt(5), allow},
			{onParent, "aliases", types.NewInt(6), allow},
			{onChild, "aliases", types.NewInt(7), allow},
			{onParent, "ALIASES", types.NewInt(8), allow},
			{onParent, "aliases", strList("a", "b"), allow},
			{onParent, "ALIASES", types.NewInt(9), allow},
		}},
		{"not local", []step{{onParent, "nope", types.NewInt(1), allow}}},
		{"refused", []step{{onParent, "aliases", types.NewInt(1), refuse}}},
		{"refused after a write", []step{
			{onParent, "aliases", types.NewInt(1), allow},
			{onParent, "aliases", types.NewInt(2), refuse},
		}},
		{"missing object", []step{{onMissing, "aliases", types.NewInt(1), allow}}},
		{"recycled object", []step{{onRecycled, "aliases", types.NewInt(1), allow}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := func(write func(*StoreTxn, types.ObjID, string, types.Value, func(PropertyView) error) (types.Value, LocalWriteOutcome, types.ErrorCode, error)) ([]string, txnRecord, types.Value) {
				s, parent, child := elisionFixture(t)
				recycled, ec := s.DirectTxn().CreateObject(nil, 0, false)
				if ec != types.E_NONE {
					t.Fatalf("CreateObject: %v", ec)
				}
				if ec := s.DirectTxn().RecycleObject(recycled, nil); ec != types.E_NONE {
					t.Fatalf("RecycleObject: %v", ec)
				}
				tx := s.BeginSnapshot(0)
				defer tx.Release()
				var results []string
				for _, st := range tc.steps {
					objID := st.obj(parent, child, recycled)
					prev, outcome, ec, err := write(tx, objID, st.name, st.value, st.check)
					results = append(results, prev.String()+" "+string(rune('0'+outcome))+" "+types.NewErr(ec).String()+" "+errString(err))
				}
				got, _ := tx.PropertyValue(parent, "aliases")
				return results, recordOverwrites(tx), got
			}
			wantResults, want, wantValue := run(writeLocalPropertyBySteps)
			gotResults, got, gotValue := run((*StoreTxn).WriteLocalProperty)
			for i := range wantResults {
				if gotResults[i] != wantResults[i] {
					t.Fatalf("step %d: WriteLocalProperty = %q, stepwise = %q", i, gotResults[i], wantResults[i])
				}
			}
			if field := got.differs(want); field != "" {
				t.Fatalf("%s differ: WriteLocalProperty %+v, stepwise %+v", field, got, want)
			}
			if !gotValue.Identical(wantValue) {
				t.Fatalf("read after writes: WriteLocalProperty %v, stepwise %v", gotValue, wantValue)
			}
		})
	}
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// The direct transaction takes the stepwise path itself: its write publishes
// at once and its outcomes are the same.
func TestWriteLocalPropertyDirect(t *testing.T) {
	s, parent, _ := elisionFixture(t)
	direct := s.DirectTxn()
	prev, outcome, ec, err := direct.WriteLocalProperty(parent, "aliases", types.NewInt(5), func(PropertyView) error { return nil })
	if outcome != LocalWriteDone || ec != types.E_NONE || err != nil || !prev.Identical(strList("a", "b")) {
		t.Fatalf("direct write = %v %v %v %v", prev, outcome, ec, err)
	}
	if got, _ := s.DirectTxn().PropertyValue(parent, "aliases"); !got.Identical(types.NewInt(5)) {
		t.Fatalf("direct write did not publish: %v", got)
	}
	if _, outcome, _, _ := direct.WriteLocalProperty(parent, "nope", types.NewInt(5), func(PropertyView) error { return nil }); outcome != LocalWriteNotLocal {
		t.Fatalf("direct write of an absent name = %v, want LocalWriteNotLocal", outcome)
	}
	if _, outcome, _, err := direct.WriteLocalProperty(parent, "aliases", types.NewInt(6), func(PropertyView) error { return errWriteRefused }); outcome != LocalWriteRefused || err != errWriteRefused {
		t.Fatalf("refused direct write = %v %v", outcome, err)
	}
	if got, _ := s.DirectTxn().PropertyValue(parent, "aliases"); !got.Identical(types.NewInt(5)) {
		t.Fatalf("refused direct write changed the value: %v", got)
	}
}
