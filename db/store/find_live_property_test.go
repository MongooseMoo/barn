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

func metadataChain(t testing.TB, tx *StoreTxn, depth int) types.ObjID {
	t.Helper()
	id, ec := tx.CreateNumberedObject(nil, 0, false)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec = tx.DefineProperty(id, "p", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	for range depth {
		id, ec = tx.CreateNumberedObject([]types.ObjID{id}, 0, false)
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	return id
}

func TestMetadataChain(t *testing.T) {
	s := NewStore()
	tx := s.BeginSnapshot(0)
	leaf := metadataChain(t, tx, 60)
	check := func(tx *StoreTxn) {
		t.Helper()
		before := tx.propertyReads.len()
		for range 60 {
			info, clear, ec := tx.FindLivePropertyWithClearState(leaf, "p")
			want := PropertyView{Name: "p", Value: types.None, Owner: 0, Perms: PropRead | PropWrite}
			if ec != types.E_NONE || !clear || info != want {
				t.Fatalf("metadata = %+v, clear=%v, error=%v", info, clear, ec)
			}
		}
		if added := tx.propertyReads.len() - before; added != 1 || tx.accessReads.len() != 0 {
			t.Fatalf("metadata added %d slot reads and %d access reads, want only the receiver", added, tx.accessReads.len())
		}
		if _, ok := tx.propertyReads.get(propertyReadKey{leaf, "p"}); !ok {
			t.Fatal("missing receiver dependency")
		}
	}
	check(tx)
	mustOK(t, tx.Commit())
	tx.Release()
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	check(reader)
	if reader.objects.len() != 1 {
		t.Fatalf("fetched %d objects for metadata", reader.objects.len())
	}
}

func TestMetadataValueDependency(t *testing.T) {
	for _, order := range []string{"metadata only", "value first", "value last"} {
		t.Run(order, func(t *testing.T) {
			s := propMemoStore(t)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			mustOK(t, tx.SetPropertyValue(3, "w", types.NewInt(1)))
			read := func() {
				v, ec := tx.PropertyValue(2, "p")
				if ec != types.E_NONE || !v.Identical(types.NewStr("root")) {
					t.Fatalf("value = %v, %v", v, ec)
				}
			}
			if order == "value first" {
				read()
			}
			_, clear, ec := tx.FindLivePropertyWithClearState(2, "P")
			if ec != types.E_NONE || !clear {
				t.Fatalf("clear = %v, %v", clear, ec)
			}
			if order == "value last" {
				read()
			}
			mustOK(t, s.DirectTxn().SetPropertyValue(1, "p", types.NewInt(7)))
			ec = tx.Commit()
			if order == "metadata only" {
				mustOK(t, ec)
			} else if ec == types.E_NONE || !tx.ValidationFailed() {
				t.Fatalf("stale inherited value accepted: %v", ec)
			}
		})
	}
}

func TestMetadataReceiverChanges(t *testing.T) {
	for _, change := range []string{"override", "permission", "owner", "delete", "rename", "recycle"} {
		t.Run(change, func(t *testing.T) {
			s := propMemoStore(t)
			tx := s.BeginSnapshot(0)
			info, clear, ec := tx.FindLivePropertyWithClearState(2, "p")
			if ec != types.E_NONE || !clear || !tx.AllowsProperty(3, info, PropRead) {
				t.Fatalf("initial read = %+v %v %v", info, clear, ec)
			}
			tx = crossBoundary(t, tx)
			next := tx.renewAtCurrentClock(nil)
			if next == nil {
				t.Fatal("renewal refused before mutation")
			}
			defer next.Release()
			mustOK(t, next.SetPropertyValue(3, "w", types.NewInt(1)))
			d := s.DirectTxn()
			switch change {
			case "override":
				mustOK(t, d.SetPropertyValue(2, "p", types.NewInt(1)))
			case "permission":
				perms := PropWrite
				mustOK(t, d.SetPropertyInfo(2, "p", nil, &perms))
			case "owner":
				owner := types.ObjID(1)
				mustOK(t, d.SetPropertyInfo(2, "p", &owner, nil))
			case "delete":
				mustOK(t, d.DeleteDefinedProperty(0, "p"))
			case "rename":
				mustOK(t, d.RenameProperty(0, "p", "q"))
			case "recycle":
				if err := s.Recycle(2); err != nil {
					t.Fatal(err)
				}
			}
			if ec := next.Commit(); ec == types.E_NONE || !next.ValidationFailed() {
				t.Fatalf("stale metadata accepted: %v", ec)
			}
			if v, ec := d.PropertyValue(3, "w"); ec != types.E_NONE || v != types.NewInt(0) {
				t.Fatalf("marker = %v, %v", v, ec)
			}
			if change == "permission" {
				after, _, ec := d.FindLivePropertyWithClearState(2, "p")
				if ec != types.E_NONE || d.AllowsProperty(3, after, PropRead) {
					t.Fatalf("revoked read allowed: %+v, %v", after, ec)
				}
			}
		})
	}
}

func TestMetadataStagedChanges(t *testing.T) {
	s := propMemoStore(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	check := func(name string) {
		t.Helper()
		// The independent walk resolves a value even on a clear receiver.
		want, key, ec, _ := tx.walkProperty(2, nil, propertyNameKey(name))
		local, present, localEC := tx.LocalProperty(2, name)
		mustOK(t, localEC)
		wantClear := ec == types.E_NONE && (!present || !local.Defined && local.Clear)
		view := want.View(key)
		view.Value = types.None
		for range 3 {
			got, clear, gotEC := tx.FindLivePropertyWithClearState(2, name)
			if gotEC != ec || clear != wantClear || ec == types.E_NONE && got != view {
				t.Fatalf("%s: got %+v %v %v, want %+v %v %v", name, got, clear, gotEC, view, wantClear, ec)
			}
		}
		if ec == types.E_NONE {
			discard, ok := tx.ProjectProperty(2, name, &slotop.Plan{Kind: slotop.Discard}, types.None, types.None)
			if !ok || !discard.Value.Identical(want.value) {
				t.Fatalf("discard got %+v, want %v", discard, want.value)
			}
		}
	}
	check("p")
	mustOK(t, tx.SetPropertyValue(2, "P", types.NewInt(42)))
	check("p")
	mustOK(t, tx.ClearPropertyOverride(2, "p"))
	check("P")
	owner, perms := types.ObjID(1), PropWrite
	mustOK(t, tx.SetPropertyInfo(2, "p", &owner, &perms))
	check("P")
	mustOK(t, tx.RenameProperty(0, "p", "renamed"))
	check("P")
	check("renamed")
	mustOK(t, tx.DeleteDefinedProperty(0, "renamed"))
	check("renamed")
	mustOK(t, tx.DefineProperty(0, "renamed", NewProperty(types.NewInt(8), 0, PropRead, false, true)))
	check("renamed")
}

func TestMetadataReplay(t *testing.T) {
	s := propMemoStore(t)
	tx := s.BeginSnapshot(0)
	trace := tx.TraceReplayReads(nil)
	want, clear, ec := tx.FindLivePropertyWithClearState(2, "p")
	mustOK(t, ec)
	images, err := trace.Images()
	tx.Release()
	if err != nil {
		t.Fatal(err)
	}
	world, allowed, err := StoreFromReplayImages(images)
	if err != nil {
		t.Fatal(err)
	}
	replay := world.BeginSnapshot(0)
	defer replay.Release()
	reads := replay.TraceReplayReads(allowed)
	got, again, ec := replay.FindLivePropertyWithClearState(2, "p")
	if ec != types.E_NONE || got != want || again != clear || reads.Err() != nil {
		t.Fatalf("replay: %+v %v %v %v", got, again, ec, reads.Err())
	}
}

func TestMetadataInheritedAuthority(t *testing.T) {
	s := propMemoStore(t)
	d := s.DirectTxn()
	mustOK(t, d.DefineProperty(3, "private", NewProperty(types.NewInt(4), 0, PropChown, false, true)))
	id, ec := d.CreateObject([]types.ObjID{2, 3}, 1)
	mustOK(t, ec)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	for range 3 {
		for _, name := range []string{"private", "p", "PRIVATE"} {
			info, clear, ec := tx.FindLivePropertyWithClearState(id, name)
			if ec != types.E_NONE || !clear || !tx.AllowsProperty(1, info, PropRead) {
				t.Fatalf("%s: %+v %v %v", name, info, clear, ec)
			}
			if tx.AllowsProperty(2, info, PropRead) != (name == "p") {
				t.Fatalf("wrong authority for #2 on %s: %+v", name, info)
			}
		}
	}
	if err := s.Recycle(3); err != nil {
		t.Fatal(err)
	}
	if _, _, ec := d.FindLivePropertyWithClearState(id, "private"); ec != types.E_PROPNF {
		t.Fatalf("removed inherited property: %v", ec)
	}
}
