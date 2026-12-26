package store

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// replaceWaifDefinition deletes class's property name and defines it again
// under a new string of the same spelling.
func replaceWaifDefinition(t *testing.T, s *Store, class types.ObjID, name string, value int64) {
	t.Helper()
	if ec := s.DirectTxn().DeleteDefinedProperty(class, name); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustDefine(t, s.DirectTxn(), class, strings.Clone(name), value)
}

// A checkpoint saves the overrides a first access at its timestamp would
// find: those of a since-replaced definition, own or inherited, are left out.
func TestCheckpointDropsOverridesOfReplacedDefinitions(t *testing.T) {
	f := newWaifMoveFixture(t)
	roots := []types.Value{f.w, f.v}
	before := f.s.CaptureCheckpoint(roots)
	defer before.Close()
	replaceWaifDefinition(t, f.s, f.class, ":a", 7)
	after := f.s.CaptureCheckpoint(roots)
	defer after.Close()

	check := func(label string, rewrite SnapshotValueRewriter, a bool) {
		t.Helper()
		for _, w := range roots {
			if _, held := rewrite.Rewrite(w).GetProperty("a"); held != a {
				t.Errorf("%s: WAIF of #%d holds a = %v, want %v", label, w.Class(), held, a)
			}
		}
		if b, held := rewrite.Rewrite(f.w).GetProperty("b"); !held || b != types.NewInt(20) {
			t.Errorf("%s: untouched override b = %v (held %v), want 20", label, b, held)
		}
	}
	for _, tc := range []struct {
		label   string
		capture *CheckpointCapture
		a       bool
	}{{"captured before", before, true}, {"captured after", after, false}} {
		_, rewrite, err := tc.capture.MaterializeForSerialization()
		if err != nil {
			t.Fatal(err)
		}
		check(tc.label, rewrite, tc.a)
	}
	_, rewrite := f.s.SnapshotWithRoots(roots)
	check("ordinary snapshot", rewrite, false)
}

// An anonymous object only a discarded override refers to is not saved,
// whether its definition was replaced or its class recycled.
func TestCheckpointOmitsAnonymousObjectsOfDiscardedOverrides(t *testing.T) {
	for _, tc := range []struct {
		name    string
		discard func(*testing.T, waifMoveFixture)
		want    int
	}{
		{"kept", func(*testing.T, waifMoveFixture) {}, 1},
		{"replaced", func(t *testing.T, f waifMoveFixture) { replaceWaifDefinition(t, f.s, f.class, ":a", 7) }, 0},
		{"recycled class", func(t *testing.T, f waifMoveFixture) {
			if err := f.s.Recycle(f.sub); err != nil {
				t.Fatal(err)
			}
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWaifMoveFixture(t)
			anon := NewObject(AnonymousIdentityBase, 0)
			anon.anonymous = true
			f.s.AddAnonymous(anon)
			if ec := f.s.DirectTxn().SetWaifProperty(f.v, "a", types.NewAnon(anon.id)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tc.discard(t, f)
			capture := f.s.CaptureCheckpoint([]types.Value{f.v})
			defer capture.Close()
			snapshot, _, err := capture.MaterializeForSerialization()
			if err != nil {
				t.Fatal(err)
			}
			if got := len(snapshot.AnonymousObjects); got != tc.want {
				t.Errorf("checkpoint saves %d anonymous objects, want %d", got, tc.want)
			}
		})
	}
}

// A WAIF a database load restored has its definitions' names before anything
// reads it, and an ordinary snapshot must judge it by them too.
func TestOrdinarySnapshotDropsReplacedOverrideOfUnreadLoadedWaif(t *testing.T) {
	s := oneBodyStore(t)
	class := mustCreate(t, s.DirectTxn(), 0, false)
	name := ":a"
	mustDefine(t, s.DirectTxn(), class, name, 1)
	w := types.NewWaif(class, 0)
	w.SetProperty("a", types.NewInt(42))
	w.SetLoadedWaifLayout(types.NewWaifLayout([]string{name}))
	{
		_, rewrite := s.SnapshotWithRoots([]types.Value{w})
		if a, held := rewrite.Rewrite(w).GetProperty("a"); !held || a != types.NewInt(42) {
			t.Fatalf("a = %v (held %v) before the replacement, want 42", a, held)
		}
	}
	replaceWaifDefinition(t, s, class, name, 7)
	_, rewrite := s.SnapshotWithRoots([]types.Value{w})
	if a, held := rewrite.Rewrite(w).GetProperty("a"); held {
		t.Fatalf("a = %v after the replacement, want absent", a)
	}
}
