package store

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// FindLiveProperty and FindLivePropertyRenewing fetch the object once for the
// existence check and the lookup. They must answer, and leave the read set,
// exactly as ObjectExists followed by FindProperty / FindPropertyRenewing.

func findLiveFixture(t *testing.T) *Store {
	t.Helper()
	s := testChainStore(t)
	if err := s.Add(NewObject(3, 0)); err != nil {
		t.Fatalf("Add #3: %v", err)
	}
	if ec := s.ChangeParents(3, []types.ObjID{0}); ec != types.E_NONE {
		t.Fatalf("ChangeParents #3: %v", ec)
	}
	for _, def := range []struct {
		obj  types.ObjID
		name string
	}{{0, "desc"}, {1, "mid"}, {2, "own"}} {
		if ec := s.DirectTxn().DefineProperty(def.obj, def.name, NewProperty(types.NewStr(def.name), 0, PropRead, false, true)); ec != types.E_NONE {
			t.Fatalf("DefineProperty %s: %v", def.name, ec)
		}
	}
	if err := s.Recycle(3); err != nil {
		t.Fatalf("Recycle #3: %v", err)
	}
	return s
}

var findLiveCases = []struct {
	obj  types.ObjID
	name string
}{
	{2, "desc"}, {2, "DESC"}, {2, "mid"}, {2, "own"}, {2, "nosuch"},
	{0, "desc"}, {0, "own"}, {3, "desc"}, {99, "desc"}, {types.ObjNothing, "desc"},
}

type liveLookup struct {
	value types.Value
	name  string
	ec    types.ErrorCode
}

func existsThenFind(tx *StoreTxn, objID types.ObjID, name string) liveLookup {
	if ec := tx.ObjectExists(objID); ec != types.E_NONE {
		return liveLookup{ec: ec}
	}
	view, ec := tx.FindProperty(objID, name)
	return liveLookup{value: view.Value, name: view.Name, ec: ec}
}

func requireSameLookup(t *testing.T, what string, want, got liveLookup) {
	t.Helper()
	if got.ec != want.ec || got.name != want.name || !got.value.Identical(want.value) {
		t.Fatalf("%s = %+v, want %+v", what, got, want)
	}
}

func requireSameScalarReads(t *testing.T, what string, want, got *StoreTxn) {
	t.Helper()
	if !maps.Equal(want.existenceReads.cloneMap(), got.existenceReads.cloneMap()) {
		t.Fatalf("%s: existenceReads = %v, want %v", what, got.existenceReads, want.existenceReads)
	}
	if !maps.Equal(want.scalarReads.cloneMap(), got.scalarReads.cloneMap()) {
		t.Fatalf("%s: scalarReads = %v, want %v", what, got.scalarReads, want.scalarReads)
	}
}

// warmFindLive resolves objID.name once, so the store-level property memo
// answers both sides of a comparison alike.
func warmFindLive(s *Store, objID types.ObjID, name string) {
	warm := s.BeginSnapshot(0)
	existsThenFind(warm, objID, name)
	warm.Release()
}

func TestFindLivePropertyMatchesObjectExistsThenFindProperty(t *testing.T) {
	s := findLiveFixture(t)
	for _, tc := range findLiveCases {
		warmFindLive(s, tc.obj, tc.name)
		ref := s.BeginSnapshot(0)
		got := s.BeginSnapshot(0)
		// The second round hits the transaction's resolution memo.
		for round := range 2 {
			want := existsThenFind(ref, tc.obj, tc.name)
			view, ec := got.FindLiveProperty(tc.obj, tc.name)
			what := "FindLiveProperty(#" + fmt.Sprint(int64(tc.obj)) + "." + tc.name + ")"
			if round == 1 {
				what += " again"
			}
			requireSameLookup(t, what, want, liveLookup{value: view.Value, name: view.Name, ec: ec})
			requireSameReadSet(t, what, snapshotReadSet(ref), snapshotReadSet(got))
			requireSameScalarReads(t, what, ref, got)
		}
		ref.Release()
		got.Release()
	}
}

func TestFindLivePropertyOnTheDirectTransaction(t *testing.T) {
	s := findLiveFixture(t)
	tx := s.DirectTxn()
	for _, tc := range findLiveCases {
		want := existsThenFind(tx, tc.obj, tc.name)
		view, ec := tx.FindLiveProperty(tc.obj, tc.name)
		requireSameLookup(t, "direct FindLiveProperty(#"+fmt.Sprint(int64(tc.obj))+"."+tc.name+")", want, liveLookup{value: view.Value, name: view.Name, ec: ec})
	}
}

func TestDirectLivePropertyAfterRename(t *testing.T) {
	tx := findLiveFixture(t).DirectTxn()
	check := func(name, key, value string) {
		t.Helper()
		view, ec := tx.FindLiveProperty(2, name)
		if ec != types.E_NONE || view.Name != key || view.Value.Str() != value ||
			view.Owner != 0 || view.Perms != PropRead {
			t.Fatalf("%q returned %+v, %v", name, view, ec)
		}
	}
	check("OwN", "own", "own")
	check("DESC", "desc", "desc")
	if ec := tx.RenameProperty(2, "own", "renamed"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if _, ec := tx.FindLiveProperty(2, "own"); ec != types.E_PROPNF {
		t.Fatalf("old property after rename: %v", ec)
	}
	check("RENAMED", "renamed", "own")
}

func TestFindLivePropertyRenewingMatchesObjectExistsThenRenewing(t *testing.T) {
	for _, tc := range findLiveCases {
		s := findLiveFixture(t)
		warmFindLive(s, tc.obj, tc.name)
		ref := s.BeginSnapshot(0)
		got := s.BeginSnapshot(0)
		var want liveLookup
		if ec := ref.ObjectExists(tc.obj); ec != types.E_NONE {
			want = liveLookup{ec: ec}
		} else {
			view, ec, next := ref.FindPropertyRenewing(tc.obj, tc.name)
			ref = next
			want = liveLookup{value: view.Value, name: view.Name, ec: ec}
		}
		view, ec, next := got.FindLivePropertyRenewing(tc.obj, tc.name)
		got = next
		what := "FindLivePropertyRenewing(#" + fmt.Sprint(int64(tc.obj)) + "." + tc.name + ")"
		requireSameLookup(t, what, want, liveLookup{value: view.Value, name: view.Name, ec: ec})
		requireSameReadSet(t, what, snapshotReadSet(ref), snapshotReadSet(got))
		requireSameScalarReads(t, what, ref, got)
		ref.Release()
		got.Release()
	}
}

// A stale read of a hot property renews the transaction through either path,
// and the renewed transaction still carries the existence read.
func TestFindLivePropertyRenewingRenewsAStaleHotRead(t *testing.T) {
	s, counter, _ := hotReadFixture(t)
	tx := s.BeginSnapshot(0)
	commitValue(t, s, counter, "handle", types.NewInt(7))

	view, ec, next := tx.FindLivePropertyRenewing(counter, "handle")
	if ec != types.E_NONE {
		t.Fatalf("FindLivePropertyRenewing: %v", ec)
	}
	defer next.Release()
	if next == tx {
		t.Fatalf("stale hot read did not renew the transaction")
	}
	if got := view.Value.Int(); got != 7 {
		t.Fatalf("hot read after renewal = %d, want the committed 7", got)
	}
	if _, ok := next.existenceReads.get(counter); !ok {
		t.Fatalf("renewed transaction lost the existence read of #%d", counter)
	}
}

// A record filed by lookups that never checked the receiver's existence does
// not stand in for that check: the first live lookup still records it.
func TestFindLivePropertyRecordsExistenceAfterPlainReads(t *testing.T) {
	s := findLiveFixture(t)
	for _, writing := range []bool{false, true} {
		for _, name := range []string{"own", "nosuch"} {
			tx := s.BeginSnapshot(0)
			if writing {
				tx.mutableObject(0)
			}
			for range 3 {
				tx.FindProperty(2, name)
			}
			if _, marked := tx.existenceReads.get(2); marked {
				t.Fatal("a plain property read recorded the object's existence")
			}
			want, wantEC := tx.FindProperty(2, name)
			for i := range 3 {
				got, ec, next := tx.FindLivePropertyRenewing(2, name)
				if next != tx || ec != wantEC || got != want {
					t.Fatalf("live read %d of %s = %+v, %v, want %+v, %v", i, name, got, ec, want, wantEC)
				}
				if _, marked := tx.existenceReads.get(2); !marked {
					t.Fatalf("live read %d of %s recorded no existence", i, name)
				}
			}
			tx.Release()
		}
	}
}

// A repeated clear-state query or discarded read is answered from the
// transaction's record. The answers and the read set must be what resolving
// every one again gives, across writes that change the clear state.
func TestAccessRecordsMatchFreshResolution(t *testing.T) {
	s := findLiveFixture(t)
	discard := &slotop.Plan{Kind: slotop.Discard}
	type answer struct {
		view  PropertyView
		clear bool
		ec    types.ErrorCode
	}
	run := func(keep bool) (answers []answer, marks []string) {
		tx := s.BeginSnapshot(0)
		defer tx.Release()
		ask := func() {
			for range 3 {
				for _, c := range findLiveCases {
					if !keep {
						tx.clearPropResolve()
					}
					view, ok := tx.ProjectProperty(c.obj, c.name, discard, types.None, types.None)
					answers = append(answers, answer{view: view, clear: ok})
					if !keep {
						tx.clearPropResolve()
					}
					view, clear, ec := tx.FindLivePropertyWithClearState(c.obj, c.name)
					answers = append(answers, answer{view, clear, ec})
				}
			}
			marks = append(marks, fmt.Sprint(maps.Collect(tx.propertyReads.all), maps.Collect(tx.accessReads.all),
				maps.Collect(tx.existenceReads.all), maps.Collect(tx.propertyShapeScans.all)))
		}
		ask()
		tx.mutableObject(1)
		ask()
		mustOK(t, tx.SetPropertyValue(2, "desc", types.NewStr("mine")))
		ask()
		mustOK(t, tx.ClearPropertyOverride(2, "desc"))
		ask()
		return answers, marks
	}
	got, gotMarks := run(true)
	want, wantMarks := run(false)
	if !slices.Equal(got, want) {
		t.Fatalf("answers from records\n%+v\nwant\n%+v", got, want)
	}
	if !slices.Equal(gotMarks, wantMarks) {
		t.Fatalf("read sets from records\n%v\nwant\n%v", gotMarks, wantMarks)
	}

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.ProjectProperty(2, "own", discard, types.None, types.None)
	if _, _, ec := tx.FindLivePropertyWithClearState(2, "own"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if _, marked := tx.existenceReads.get(2); !marked {
		t.Fatal("a clear-state query after a discarded read recorded no existence")
	}
	if n := tx.accessReads.len(); n != 1 || tx.propertyReads.len() != 0 {
		t.Fatalf("recorded %d access and %d value reads, want 1 and 0", n, tx.propertyReads.len())
	}
}
