package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestRecycleReparentsAnonymousChildrenWithOldSnapshot(t *testing.T) {
	s := NewStore()
	live := s.DirectTxn()
	create := func(anonymous bool, parents ...types.ObjID) types.ObjID {
		t.Helper()
		id, ec := live.CreateObject(parents, types.ObjNothing, anonymous)
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
		return id
	}
	first, second, side := create(false), create(false), create(false)
	parent := create(false, first, second)
	define := func(id types.ObjID, name string, value int64) {
		t.Helper()
		if ec := live.DefineProperty(id, name, NewProperty(types.NewInt(value), id, PropRead, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	define(parent, "lost", 17)
	define(second, "kept", 2)
	anon := create(true, side, parent, first)
	if ec := live.SetPropertyValue(anon, "kept", types.NewInt(42)); ec != types.E_NONE {
		t.Fatal(ec)
	}

	old := s.BeginSnapshot(0)
	t.Cleanup(old.Release)
	assertParents := func(tx *StoreTxn, want ...types.ObjID) {
		t.Helper()
		got, ec := tx.Parents(anon)
		if ec != types.E_NONE || !slices.Equal(got, want) {
			t.Fatalf("parents = %v, %v, want %v", got, ec, want)
		}
	}
	assertParents(old, side, parent, first)
	if _, ec := old.PropertyValue(anon, "lost"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if handled, ec := old.RecycleObject(parent); handled || ec != types.E_NONE {
		t.Fatalf("staged recycle = %v, %v, want coarse fallback", handled, ec)
	}
	if err := s.Recycle(parent); err != nil {
		t.Fatal(err)
	}
	assertParents(live, side, first, second)
	assertParents(old, side, parent, first)
	if got, ec := old.PropertyValue(anon, "lost"); ec != types.E_NONE || !got.Equal(types.NewInt(17)) {
		t.Fatalf("old property = %v, %v", got, ec)
	}
	if _, ec := live.PropertyValue(anon, "lost"); ec != types.E_PROPNF {
		t.Fatalf("removed property = %v, want E_PROPNF", ec)
	}
	if got, ec := live.PropertyValue(anon, "kept"); ec != types.E_NONE || !got.Equal(types.NewInt(42)) {
		t.Fatalf("surviving override = %v, %v", got, ec)
	}
	if children, ec := old.AnonymousChildren(second); ec != types.E_NONE || len(children) != 0 {
		t.Fatalf("old reverse links = %v, %v, want empty", children, ec)
	}
	for _, id := range []types.ObjID{side, first, second} {
		if children, ec := live.AnonymousChildren(id); ec != types.E_NONE || !slices.Equal(children, []types.ObjID{anon}) {
			t.Fatalf("reverse links on %v = %v, %v, want [%v]", id, children, ec, anon)
		}
	}
}
