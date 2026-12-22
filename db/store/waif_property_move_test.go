package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// A rename moves a WAIF override immediately. A delete drops it when the WAIF
// next synchronizes with its class while the definition is absent.

type waifMoveFixture struct {
	s             *Store
	class, sub    types.ObjID
	w, v, unwrote types.Value // w and unwrote of class; v of sub
}

func newWaifMoveFixture(t *testing.T) waifMoveFixture {
	t.Helper()
	s := oneBodyStore(t)
	d := s.DirectTxn()
	f := waifMoveFixture{s: s}
	f.class = mustCreate(t, d, 0, false)
	mustDefine(t, d, f.class, ":a", 1)
	mustDefine(t, d, f.class, ":b", 2)
	f.sub = mustCreate(t, d, f.class, false)
	f.w, f.v, f.unwrote = types.NewWaif(f.class, 0), types.NewWaif(f.sub, 0), types.NewWaif(f.class, 0)
	s.RegisterWaif(f.class, f.w)
	s.RegisterWaif(f.sub, f.v)
	s.RegisterWaif(f.class, f.unwrote)
	mustSetWaif(t, d, f.w, "a", 10)
	mustSetWaif(t, d, f.w, "b", 20)
	mustSetWaif(t, d, f.v, "a", 30)
	return f
}

func mustSetWaif(t *testing.T, tx *StoreTxn, w types.Value, name string, value int64) {
	t.Helper()
	if ec := tx.SetWaifProperty(w, name, types.NewInt(value)); ec != types.E_NONE {
		t.Fatalf("set waif .%s: %s", name, ec)
	}
}

// wantWaif checks w's own values: want maps each name to its value, or to -1
// for a name w must not hold.
func wantWaif(t *testing.T, tx *StoreTxn, label string, w types.Value, want map[string]int64) {
	t.Helper()
	for name, value := range want {
		got, held, ec := tx.WaifProperty(w, name)
		switch {
		case ec != types.E_NONE:
			t.Errorf("%s.%s: %s", label, name, ec)
		case value < 0 && held:
			t.Errorf("%s.%s = %v, want absent", label, name, got)
		case value >= 0 && (!held || !got.Identical(types.NewInt(value))):
			t.Errorf("%s.%s = %v (held %v), want %d", label, name, got, held, value)
		}
	}
}

func TestWaifValuesFollowClassPropertyRename(t *testing.T) {
	for _, route := range renameRoutes {
		t.Run(route.name, func(t *testing.T) {
			f := newWaifMoveFixture(t)
			route.run(t, f.s, func(tx *StoreTxn) types.ErrorCode {
				for _, step := range [][2]string{{":a", ":t"}, {":b", ":a"}, {":t", ":b"}} {
					if ec := tx.RenameProperty(f.class, step[0], step[1]); ec != types.E_NONE {
						return ec
					}
				}
				wantWaif(t, tx, "w in txn", f.w, map[string]int64{"a": 20, "b": 10, "t": -1})
				return types.E_NONE
			})
			tx := f.s.BeginSnapshot(0)
			defer tx.Release()
			wantWaif(t, tx, "w", f.w, map[string]int64{"a": 20, "b": 10, "t": -1})
			wantWaif(t, tx, "v", f.v, map[string]int64{"a": -1, "b": 30})
			wantWaif(t, tx, "unwrote", f.unwrote, map[string]int64{"a": -1, "b": -1})
		})
	}
}

func TestWaifValuesGoWithDeletedClassProperty(t *testing.T) {
	for _, route := range renameRoutes {
		t.Run(route.name, func(t *testing.T) {
			f := newWaifMoveFixture(t)
			route.run(t, f.s, func(tx *StoreTxn) types.ErrorCode {
				if ec := tx.DeleteDefinedProperty(f.class, ":a"); ec != types.E_NONE {
					return ec
				}
				if _, ec := tx.SyncWaifProperties(f.w); ec != types.E_NONE {
					return ec
				}
				wantWaif(t, tx, "w in txn", f.w, map[string]int64{"a": -1, "b": 20})
				return tx.DefineProperty(f.class, ":a", NewProperty(types.NewInt(7), 0, PropRead|PropWrite, false, true))
			})
			tx := f.s.BeginSnapshot(0)
			defer tx.Release()
			wantWaif(t, tx, "w", f.w, map[string]int64{"a": -1, "b": 20})
			wantWaif(t, tx, "v", f.v, map[string]int64{"a": 30})
		})
	}
}

func TestWaifClassShapeReadConflictsWithReparent(t *testing.T) {
	f := newWaifMoveFixture(t)
	old := f.s.BeginSnapshot(0)
	defer old.Release()
	if class, ec := old.SyncWaifProperties(f.v); class != f.sub || ec != types.E_NONE {
		t.Fatalf("class before reparent: #%d / %v", class, ec)
	}
	wantWaif(t, old, "old", f.v, map[string]int64{"a": 30})
	if ec := f.s.ChangeParents(f.sub, nil); ec != types.E_NONE {
		t.Fatal(ec)
	}
	wantWaif(t, old, "old after reparent", f.v, map[string]int64{"a": 30})
	mustSetWaif(t, old, f.v, "a", 31)
	mustLose(t, old, ConflictPropertyShape)

	fresh := f.s.BeginSnapshot(0)
	defer fresh.Release()
	if class, ec := fresh.SyncWaifProperties(f.v); class != f.sub || ec != types.E_NONE {
		t.Fatalf("class after reparent: #%d / %v", class, ec)
	}
	wantWaif(t, fresh, "fresh", f.v, map[string]int64{"a": -1})
	mustCommit(t, fresh)
}

func TestWaifClassMemoSurvivesValueWriteAndRefreshesAfterAncestorEdit(t *testing.T) {
	f := newWaifMoveFixture(t)
	mustDefine(t, f.s.DirectTxn(), f.sub, "counter", 0)
	other := types.NewWaif(f.sub, 0)
	tx := f.s.BeginSnapshot(0)
	defer tx.Release()
	check := func(w types.Value) *waifClassDefinitions {
		t.Helper()
		if got, ec := tx.SyncWaifProperties(w); got != f.sub || ec != types.E_NONE {
			t.Fatalf("class synchronization = %v, %v", got, ec)
		}
		return tx.waifs[w.WaifIdentity()].checkedClass
	}
	original := check(f.v)
	if got := check(other); got != original {
		t.Fatal("same-class WAIFs did not share their definition resolution")
	}
	if ec := tx.SetPropertyValue(f.sub, "counter", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := check(f.v); got != original {
		t.Fatal("ordinary class value write discarded the definition resolution")
	}
	if ec := tx.DeleteDefinedProperty(f.class, ":a"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := check(f.v); got == original {
		t.Fatal("ancestor definition deletion retained the stale resolution")
	}
	wantWaif(t, tx, "WAIF after deletion", f.v, map[string]int64{"a": -1})
}

func TestCachedWaifClassReadStillValidatesAncestorShape(t *testing.T) {
	f := newWaifMoveFixture(t)
	second := types.NewWaif(f.sub, 0)
	tx := f.s.BeginSnapshot(0)
	defer tx.Release()
	for _, w := range []types.Value{f.v, second} {
		if got, ec := tx.SyncWaifProperties(w); got != f.sub || ec != types.E_NONE {
			t.Fatalf("class synchronization = %v, %v", got, ec)
		}
	}
	mustDefine(t, f.s.DirectTxn(), f.class, ":later", 0)
	mustSetWaif(t, tx, second, "a", 20)
	mustLose(t, tx, ConflictPropertyShape)
}

func TestSwapWaifProperty(t *testing.T) {
	f := newWaifMoveFixture(t)
	tx := f.s.BeginSnapshot(0)
	defer tx.Release()
	swap := func(w types.Value, next int64, wantHeld bool, want int64) {
		t.Helper()
		old, held, ec := tx.SwapWaifProperty(w, "a", types.NewInt(next))
		if ec != types.E_NONE || held != wantHeld || (held && !old.Identical(types.NewInt(want))) {
			t.Fatalf("swap to %d returned %v, %v, %v, want previous %d, held %v", next, old, held, ec, want, wantHeld)
		}
	}
	swap(f.unwrote, 1, false, 0)
	swap(f.unwrote, 2, true, 1)
	swap(f.w, 10, true, 10)
	swap(f.w, 11, true, 10)
	swap(f.w, 11, true, 11)
	swap(f.w, 12, true, 11)
	mustCommit(t, tx)
	wantWaif(t, f.s.DirectTxn(), "first override", f.unwrote, map[string]int64{"a": 2})
	wantWaif(t, f.s.DirectTxn(), "replacement", f.w, map[string]int64{"a": 12})
}

func TestWaifWriteReusesClassWithoutReadingOverride(t *testing.T) {
	f := newWaifMoveFixture(t)
	tx := f.s.BeginSnapshot(0)
	defer tx.Release()
	check := func(w types.Value, read bool, want int64) {
		t.Helper()
		class, prop, syncErr, ec := tx.FindWaifClassProperty(w, ":a", read)
		if class != f.class || syncErr != types.E_NONE || ec != types.E_NONE || !prop.Value.Identical(types.NewInt(want)) {
			t.Fatalf("lookup (read %v) = #%d, %+v, %v / %v, want #%d value %d", read, class, prop, syncErr, ec, f.class, want)
		}
	}
	for range 4 {
		check(f.w, false, 1)
	}
	if tx.propResolve == nil || tx.propResolve.waifRead.image != tx.cachedWaifImage(f.w) {
		t.Fatal("write lookup did not cache the class property")
	}
	if _, observed := tx.cachedWaifImage(f.w).fields["a"]; observed {
		t.Fatal("class-only lookup observed the override")
	}
	check(f.w, true, 10)
	mustSetWaif(t, tx, f.w, "a", 11)
	check(f.w, false, 1)
	check(f.w, true, 11)
	check(f.unwrote, true, 1)
	check(f.w, false, 1)
	if tx.propResolve.waifRead.image != tx.cachedWaifImage(f.w) {
		t.Fatal("write lookup did not switch back to the first instance")
	}
	requireNone(t, "change default", tx.SetPropertyValue(f.class, ":a", types.NewInt(7)))
	check(f.w, false, 7)
	check(f.w, true, 11)
}

func TestWaifRepeatedReadKeepsCurrentOverrideAndClassMetadata(t *testing.T) {
	f := newWaifMoveFixture(t)
	tx := f.s.BeginSnapshot(0)
	defer tx.Release()
	read := func(waif types.Value, value int64) PropertyView {
		t.Helper()
		_, prop, syncErr, err := tx.FindWaifClassProperty(waif, ":a", true)
		if syncErr != types.E_NONE || err != types.E_NONE || prop.Value.Int() != value {
			t.Fatalf("read = %+v, %v / %v, want %d", prop, syncErr, err, value)
		}
		return prop
	}
	for range 4 {
		read(f.unwrote, 1)
	}
	if tx.propResolve.waifRead.image == nil {
		t.Fatal("reader never memoized the successful WAIF read")
	}
	if ec := tx.SetPropertyValue(f.class, ":a", types.NewInt(7)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	read(f.unwrote, 7)
	for range 4 {
		read(f.w, 10)
	}
	if tx.propResolve.waifRead.image == nil {
		t.Fatal("writer never memoized the successful WAIF read")
	}
	mustSetWaif(t, tx, f.w, "a", 11)
	read(f.w, 11)
	read(f.unwrote, 7)
	read(f.w, 11)
	perms := PropertyPerms(0)
	if ec := tx.SetPropertyInfo(f.class, ":a", nil, &perms); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := read(f.w, 11).Perms; got != perms {
		t.Fatalf("read permissions = %v, want %v", got, perms)
	}
	if ec := tx.DeleteDefinedProperty(f.class, ":a"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if _, _, syncErr, err := tx.FindWaifClassProperty(f.w, ":a", true); syncErr != types.E_NONE || err != types.E_PROPNF {
		t.Fatalf("deleted property read = %v / %v", syncErr, err)
	}
	for range 4 {
		if _, _, syncErr, err := tx.FindWaifClassProperty(f.w, ":b", true); syncErr != types.E_NONE || err != types.E_NONE {
			t.Fatalf("read before rebinding class = %v / %v", syncErr, err)
		}
	}
	if tx.propResolve.waifRead.image == nil {
		t.Fatal("writer did not restore the read memo")
	}
	tx.ForgetObject(f.class)
	if class, _, syncErr, err := tx.FindWaifClassProperty(f.w, ":b", true); class != types.ObjNothing || syncErr != types.E_NONE || err != types.E_INVIND {
		t.Fatalf("rebound class read = %v / %v / %v", class, syncErr, err)
	}
}

func TestObservedDeadWaifClassSurvivesReuseAndCheckpoint(t *testing.T) {
	f := newWaifMoveFixture(t)
	// Keep the recycled class number inside the live numbered range.
	mustCreate(t, f.s.DirectTxn(), 0, false)
	beforeCheckpoint := f.s.CaptureCheckpoint([]types.Value{f.v})
	defer beforeCheckpoint.Close()
	older := f.s.BeginSnapshot(0)
	defer older.Release()
	if err := f.s.Recycle(f.sub); err != nil {
		t.Fatal(err)
	}
	observer := f.s.BeginSnapshot(0)
	defer observer.Release()
	if class, ec := observer.SyncWaifProperties(f.v); class != types.ObjNothing || ec != types.E_NONE {
		t.Fatalf("invalidated class: #%d / %v", class, ec)
	}
	mustCommit(t, observer)
	if err := f.s.Recreate(f.sub, f.class, 0); err != nil {
		t.Fatal(err)
	}
	if class, ec := older.SyncWaifProperties(f.v); class != f.sub || ec != types.E_NONE {
		t.Fatalf("older class: #%d / %v", class, ec)
	}
	wantWaif(t, older, "older", f.v, map[string]int64{"a": 30})

	fresh := f.s.BeginSnapshot(0)
	defer fresh.Release()
	if class, ec := fresh.WaifClass(f.v); class != types.ObjNothing || ec != types.E_NONE {
		t.Fatalf("class after reuse: #%d / %v", class, ec)
	}
	wantWaif(t, fresh, "fresh", f.v, map[string]int64{"a": -1})
	_, rewrite := f.s.SnapshotWithRoots([]types.Value{f.v})
	if class := rewrite.Rewrite(f.v).Class(); class != types.ObjNothing {
		t.Fatalf("checkpoint class: #%d, want #-1", class)
	}
	afterCheckpoint := f.s.CaptureCheckpoint([]types.Value{f.v})
	defer afterCheckpoint.Close()
	for _, tc := range []struct {
		capture *CheckpointCapture
		class   types.ObjID
	}{
		{beforeCheckpoint, f.sub},
		{afterCheckpoint, types.ObjNothing},
	} {
		_, rewrite, err := tc.capture.Materialize()
		if err != nil {
			t.Fatal(err)
		}
		if class := rewrite.Rewrite(f.v).Class(); class != tc.class {
			t.Errorf("captured class = #%d, want #%d", class, tc.class)
		}
	}
}

// A WAIF of the class published after the renaming txn walked the class is
// moved by that txn's commit.
func TestWaifRenameMovesWaifPublishedAfterWalk(t *testing.T) {
	f := newWaifMoveFixture(t)
	tx := f.s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.RenameProperty(f.class, ":a", ":c"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	late := types.NewWaif(f.sub, 0)
	f.s.RegisterWaif(f.sub, late)
	mustSetWaif(t, f.s.DirectTxn(), late, "a", 40)
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatalf("Commit: %s", ec)
	}
	after := f.s.BeginSnapshot(0)
	defer after.Release()
	wantWaif(t, after, "late", late, map[string]int64{"a": -1, "c": 40})
	wantWaif(t, after, "w", f.w, map[string]int64{"a": -1, "c": 10})
}

// A task that found the class property and staged a WAIF value under its name
// is stale once the property is renamed.
func TestWaifWriterConflictsWithRename(t *testing.T) {
	f := newWaifMoveFixture(t)
	writer := f.s.BeginSnapshot(0)
	defer writer.Release()
	if _, ec := writer.FindProperty(f.sub, ":b"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustSetWaif(t, writer, f.v, "b", 50)
	if ec := f.s.DirectTxn().RenameProperty(f.class, ":b", ":c"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := writer.Commit(); ec != types.E_INVARG || !writer.ValidationFailed() {
		t.Fatalf("writer Commit = %s, validation failed %v; want E_INVARG, true", ec, writer.ValidationFailed())
	}
	after := f.s.BeginSnapshot(0)
	defer after.Release()
	wantWaif(t, after, "v", f.v, map[string]int64{"a": 30, "b": -1, "c": -1})
}
