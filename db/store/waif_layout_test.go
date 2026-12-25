package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// waifLayoutFixture has a class of :a, :b, :c below a parent of :p, :q, and a
// WAIF holding all but :b. Every change reuses the names' original strings, as
// a program naming one property twice with the same literal does, so only the
// order of the definitions tells a replaced one apart.
type waifLayoutFixture struct {
	s             *Store
	parent, class types.ObjID
	w             types.Value
}

func newWaifLayoutFixture(t *testing.T) waifLayoutFixture {
	t.Helper()
	f := waifLayoutFixture{s: oneBodyStore(t)}
	d := f.s.DirectTxn()
	f.parent = mustCreate(t, d, 0, false)
	f.class = mustCreate(t, d, f.parent, false)
	for _, name := range []string{":p", ":q"} {
		mustDefine(t, d, f.parent, name, 0)
	}
	for _, name := range []string{":a", ":b", ":c"} {
		mustDefine(t, d, f.class, name, 0)
	}
	f.w = types.NewWaif(f.class, 0)
	f.s.RegisterWaif(f.class, f.w)
	for i, name := range []string{"a", "c", "p", "q"} {
		mustSetWaif(t, d, f.w, name, int64(i+1))
	}
	return f
}

func readdWaifDefinition(t *testing.T, tx *StoreTxn, class types.ObjID, name string) {
	t.Helper()
	if ec := tx.DeleteDefinedProperty(class, name); ec != types.E_NONE {
		t.Fatalf("delete %s: %v", name, ec)
	}
	mustDefine(t, tx, class, name, 9)
}

func mustRename(t *testing.T, tx *StoreTxn, class types.ObjID, from, to string) {
	t.Helper()
	if ec := tx.RenameProperty(class, from, to); ec != types.E_NONE {
		t.Fatalf("rename %s to %s: %v", from, to, ec)
	}
}

// Each want is what Toast's update_waif_propdefs keeps.
var waifLayoutCases = []struct {
	name   string
	change func(*testing.T, *StoreTxn, waifLayoutFixture)
	want   map[string]int64
	direct bool // the change is not one a single transaction can commit
}{
	{name: "first definition added again", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		readdWaifDefinition(t, tx, f.class, ":a")
	}, want: map[string]int64{"a": -1, "c": 2, "p": 3, "q": 4}},
	{name: "last definition added again", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		readdWaifDefinition(t, tx, f.class, ":c") // same string, same place
	}, want: map[string]int64{"a": 1, "c": 2, "p": 3, "q": 4}},
	{name: "ancestor definition added again", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		readdWaifDefinition(t, tx, f.parent, ":p")
	}, want: map[string]int64{"a": 1, "c": 2, "p": -1, "q": 4}},
	{name: "ancestor definition moved to the class", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		if ec := tx.DeleteDefinedProperty(f.parent, ":q"); ec != types.E_NONE {
			t.Fatal(ec)
		}
		mustDefine(t, tx, f.class, ":q", 9)
	}, want: map[string]int64{"a": 1, "c": 2, "p": -1, "q": 4}, direct: true},
	{name: "unwritten definition moved before a written one", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		readdWaifDefinition(t, tx, f.class, ":a")
		readdWaifDefinition(t, tx, f.class, ":c") // now :b, :a, :c
	}, want: map[string]int64{"a": -1, "c": 2, "p": 3, "q": 4}},
	{name: "definition added", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		mustDefine(t, tx, f.class, ":new", 9)
	}, want: map[string]int64{"a": 1, "c": 2, "p": 3, "q": 4, "new": -1}},
	{name: "renamed", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		mustRename(t, tx, f.class, ":a", ":z")
	}, want: map[string]int64{"a": -1, "z": 1, "c": 2, "p": 3, "q": 4}},
	{name: "added again, then renamed", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		readdWaifDefinition(t, tx, f.class, ":a")
		mustRename(t, tx, f.class, ":a", ":z")
	}, want: map[string]int64{"a": -1, "z": -1, "c": 2, "p": 3, "q": 4}},
	{name: "renamed, then added under the old name", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		mustRename(t, tx, f.class, ":a", ":z")
		mustDefine(t, tx, f.class, ":a", 9)
	}, want: map[string]int64{"a": -1, "z": 1, "c": 2, "p": 3, "q": 4}},
	{name: "names swapped around a third", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		mustRename(t, tx, f.class, ":b", ":t")
		mustRename(t, tx, f.class, ":c", ":b")
		mustRename(t, tx, f.class, ":t", ":c")
	}, want: map[string]int64{"a": 1, "b": 2, "c": -1, "p": 3, "q": 4}},
	{name: "reparented away", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		if ec := f.s.ChangeParents(f.class, nil); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}, want: map[string]int64{"a": 1, "c": 2, "p": -1, "q": -1}, direct: true},
	{name: "reparented away and back unread", change: func(t *testing.T, tx *StoreTxn, f waifLayoutFixture) {
		for _, parents := range [][]types.ObjID{nil, {f.parent}} {
			if ec := f.s.ChangeParents(f.class, parents); ec != types.E_NONE {
				t.Fatal(ec)
			}
		}
	}, want: map[string]int64{"a": 1, "c": 2, "p": 3, "q": 4}, direct: true},
}

func syncedWaif(t *testing.T, tx *StoreTxn, w types.Value) {
	t.Helper()
	if _, ec := tx.SyncWaifProperties(w); ec != types.E_NONE {
		t.Fatal(ec)
	}
}

func TestWaifKeepsValuesByDefinitionOrder(t *testing.T) {
	for _, tc := range waifLayoutCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("one transaction", func(t *testing.T) {
				if tc.direct {
					t.Skip("the change takes more than one transaction")
				}
				f := newWaifLayoutFixture(t)
				tx := f.s.BeginSnapshot(0)
				defer tx.Release()
				tc.change(t, tx, f)
				syncedWaif(t, tx, f.w)
				wantWaif(t, tx, "own view", f.w, tc.want)
				mustCommit(t, tx)
				next := f.s.BeginSnapshot(0)
				defer next.Release()
				syncedWaif(t, next, f.w)
				wantWaif(t, next, "after commit", f.w, tc.want)
			})
			t.Run("unread until later", func(t *testing.T) {
				f := newWaifLayoutFixture(t)
				tc.change(t, f.s.DirectTxn(), f)
				capture := f.s.CaptureCheckpoint([]types.Value{f.w})
				defer capture.Close()
				_, rewrite, err := capture.MaterializeForSerialization()
				if err != nil {
					t.Fatal(err)
				}
				for name, value := range tc.want {
					got, held := rewrite.Rewrite(f.w).GetProperty(name)
					if held != (value >= 0) || held && got != types.NewInt(value) {
						t.Errorf("checkpoint .%s = %v (held %v), want %d", name, got, held, value)
					}
				}
				tx := f.s.BeginSnapshot(0)
				defer tx.Release()
				syncedWaif(t, tx, f.w)
				wantWaif(t, tx, "later", f.w, tc.want)
			})
		})
	}
}

// Reading a WAIF brings it up to date without publishing it again, and every
// WAIF written under one set of definitions shares their layout.
func TestWaifLayoutIsSharedAndReadsPublishNothing(t *testing.T) {
	f := newWaifLayoutFixture(t)
	other := types.NewWaif(f.class, 0)
	f.s.RegisterWaif(f.class, other)
	write := func(w types.Value) {
		tx := f.s.BeginSnapshot(0)
		defer tx.Release()
		syncedWaif(t, tx, w)
		mustSetWaif(t, tx, w, "b", 5)
		mustCommit(t, tx)
	}
	write(f.w)
	write(other)
	if f.w.LatestWaifImage().Layout() != other.LatestWaifImage().Layout() {
		t.Error("two WAIFs of an unchanged class hold separate layouts")
	}
	mustDefine(t, f.s.DirectTxn(), f.class, ":new", 9)
	before := f.w.LatestWaifImage()
	tx := f.s.BeginSnapshot(0)
	defer tx.Release()
	syncedWaif(t, tx, f.w)
	mustCommit(t, tx)
	if f.w.LatestWaifImage() != before {
		t.Error("a read that dropped nothing published the WAIF")
	}
}

func TestWaifLayoutDropped(t *testing.T) {
	a, b, c := ":a", ":b", ":c"
	layout := func(names ...string) *types.WaifLayout { return types.NewWaifLayout(names) }
	for _, tc := range []struct {
		label    string
		old, now *types.WaifLayout
		want     []string
	}{
		{"same", layout(a, b, c), layout(a, b, c), nil},
		{"added", layout(a, c), layout(b, a, c), nil},
		{"removed", layout(a, b, c), layout(a, c), []string{"b"}},
		{"first moved last", layout(a, b, c), layout(b, c, a), []string{"a"}},
		{"last moved first", layout(a, b, c), layout(c, a, b), []string{"a", "b"}},
		{"none left", layout(a, b), layout(), []string{"a", "b"}},
	} {
		var got []string
		tc.old.VisitDropped(tc.now, func(key string) { got = append(got, key) })
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: dropped %v, want %v", tc.label, got, tc.want)
		}
	}
}
