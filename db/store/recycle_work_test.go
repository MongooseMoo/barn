package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestRecycleFinalizerScan(t *testing.T) {
	s := NewStore()
	_, child := loadedClass(t, s, 256)
	d := s.DirectTxn()
	first, last := types.NewAnon(101), types.NewWaif(1, 0)
	mustOK(t, d.SetPropertyValue(child, "p105", last))
	mustOK(t, d.SetPropertyValue(child, "p001", first))
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	staged := types.NewAnon(102)
	mustOK(t, tx.DefineProperty(child, "added", NewProperty(staged, 0, PropRead, false, true)))
	before := tx.propertyReads.len()
	var got []types.Value
	mustOK(t, tx.VisitFinalizablePropertyValues(child, func(v types.Value) {
		got = append(got, v)
	}))
	if !slices.Equal(got, []types.Value{first, last, staged}) {
		t.Fatalf("release order = %v", got)
	}
	if n := tx.propertyReads.len() - before; n != 0 {
		t.Errorf("finalizer scan added %d slot reads", n)
	}
	// An override of a previously empty slot must invalidate even a visit
	// that returned no value for that slot.
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	mustOK(t, reader.VisitFinalizablePropertyValues(child, func(types.Value) {}))
	mustOK(t, reader.SetObjectName(child, "dependent"))
	mustOK(t, d.SetPropertyValue(child, "p099", types.NewAnon(103)))
	if ec := reader.Commit(); ec == types.E_NONE || !reader.ValidationFailed() {
		t.Fatalf("concurrent override: commit=%v, validation failed=%t", ec, reader.ValidationFailed())
	}
}

func TestRecycleBatchedChildren(t *testing.T) {
	s, ids := immutFixture(t, 8)
	left, right, target, prefix := ids[0], ids[1], ids[2], ids[3]
	first, shared, last, suffix := ids[4], ids[5], ids[6], ids[7]
	mustOK(t, s.ChangeParents(prefix, []types.ObjID{left}))
	mustOK(t, s.ChangeParents(target, []types.ObjID{left, right}))
	mustOK(t, s.ChangeParents(first, []types.ObjID{target}))
	mustOK(t, s.ChangeParents(shared, []types.ObjID{left, target, right}))
	mustOK(t, s.ChangeParents(last, []types.ObjID{target}))
	mustOK(t, s.ChangeParents(suffix, []types.ObjID{left}))
	before := s.BeginSnapshot(0)
	defer before.Release()
	prior := s.load(left)
	if err := s.Recycle(target); err != nil {
		t.Fatal(err)
	}
	assertRelationshipHistory(t, s, left, prior)
	if s.load(left).properties.s != prior.properties.s {
		t.Error("reparenting copied the unchanged parent property table")
	}
	if got, ec := before.Children(left); ec != types.E_NONE || !slices.Equal(got, []types.ObjID{prefix, target, shared, suffix}) {
		t.Fatalf("old children = %v (%v)", got, ec)
	}
	for id, want := range map[types.ObjID][]types.ObjID{
		left:  {prefix, shared, suffix, first, last},
		right: {shared, first, last},
	} {
		if got, ec := s.DirectTxn().Children(id); ec != types.E_NONE || !slices.Equal(got, want) {
			t.Fatalf("children of #%d = %v (%v), want %v", id, got, ec, want)
		}
	}
	for _, id := range []types.ObjID{first, shared, last} {
		if got, ec := s.DirectTxn().Parents(id); ec != types.E_NONE || !slices.Equal(got, []types.ObjID{left, right}) {
			t.Fatalf("parents of #%d = %v (%v)", id, got, ec)
		}
	}
}

func TestRecycleDescendantSnapshot(t *testing.T) {
	s, ids := immutFixture(t, 5)
	left, right, target, child, leaf := ids[0], ids[1], ids[2], ids[3], ids[4]
	mustOK(t, s.ChangeParents(target, []types.ObjID{left}))
	mustOK(t, s.ChangeParents(child, []types.ObjID{target}))
	mustOK(t, s.ChangeParents(leaf, []types.ObjID{child}))
	mustOK(t, s.DirectTxn().DefineProperty(target, "inherited", NewProperty(types.NewInt(10), 0, PropRead, false, true)))
	before := s.BeginSnapshot(0)
	defer before.Release()
	original := s.load(left)
	if err := s.Recycle(target); err != nil {
		t.Fatal(err)
	}
	if prop, ok, ec := before.LocalProperty(leaf, "inherited"); ec != types.E_NONE || !ok || !prop.Clear {
		t.Fatalf("snapshot lost descendant slot: %v, %t, %v", prop, ok, ec)
	}
	if _, ok, ec := s.DirectTxn().LocalProperty(leaf, "inherited"); ec != types.E_NONE || ok {
		t.Fatalf("live descendant slot: %t, %v", ok, ec)
	}
	// A subsequent tracked reparent must detach the map shared by the
	// relationship-only recycle image and its pre-operation snapshot.
	mustOK(t, s.ChangeParents(right, []types.ObjID{left}))
	if original.chparentChildren[right] || !s.load(left).chparentChildren[right] {
		t.Fatal("tracked child addition did not isolate the old parent")
	}
	tracked := s.load(left)
	mustOK(t, s.ChangeParents(right, nil))
	if !tracked.chparentChildren[right] || s.load(left).chparentChildren[right] {
		t.Fatal("tracked child removal did not isolate the old parent")
	}
}

func BenchmarkRecycleFinalizerScan(b *testing.B) {
	s := NewStore()
	_, child := loadedClass(b, s, 256)
	b.ReportAllocs()
	for b.Loop() {
		tx := s.BeginSnapshot(0)
		if ec := tx.VisitFinalizablePropertyValues(child, func(v types.Value) {
			b.Fatal("unexpected finalizer")
		}); ec != types.E_NONE {
			b.Fatal(ec)
		}
		tx.Release()
	}
}

func BenchmarkRecycleWideParent(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		s := NewStore()
		parent, target := NewObject(0, 0), NewObject(1, 0)
		parent.children.flat = []types.ObjID{1}
		target.parents = []types.ObjID{0}
		for id := types.ObjID(2); id < 4098; id++ {
			child := NewObject(id, 0)
			child.parents = []types.ObjID{1}
			target.children.flat = append(target.children.flat, id)
			if err := s.Add(child); err != nil {
				b.Fatal(err)
			}
		}
		if err := s.Add(parent); err != nil {
			b.Fatal(err)
		}
		if err := s.Add(target); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err := s.Recycle(1); err != nil {
			b.Fatal(err)
		}
	}
}
