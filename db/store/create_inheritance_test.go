package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestCreateCrossOwnerInheritsSharedBase(t *testing.T) {
	s := NewStore()
	const chown = PropRead | PropChown
	addLoaded(t, s, 1, nil, map[string]Property{
		"fixed": NewProperty(types.NewInt(1), 4, PropRead, false, true),
		"owned": NewProperty(types.NewInt(2), 1, chown, false, true),
	})
	addLoaded(t, s, 2, []types.ObjID{1}, map[string]Property{
		"fixed": placeholder(4, PropRead),
		"owned": placeholder(1, chown),
	})
	addLoaded(t, s, 3, []types.ObjID{2}, map[string]Property{
		"fixed": placeholder(4, PropRead),
		"owned": placeholder(7, chown),
	})
	s.ShareLoadedPropertySlots(nil)
	anon, ec := s.DirectTxn().CreateObject([]types.ObjID{2}, 7, true)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := s.liveObjectLocked(anon).properties; got.s.base != s.load(3).properties.s.base || got.privateCount() != 0 {
		t.Fatal("anonymous child did not inherit the loaded sibling's clear slots")
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	// Before shareCreatedProperties, inheritance should already have found
	// the loaded sibling's base without building a private table.
	got := tx.copyInheritedProperties([]types.ObjID{2}, 7)
	if got.s.base != s.load(3).properties.s.base || got.privateCount() != 0 {
		t.Fatalf("cross-owner inheritance rebuilt %d private slots", got.privateCount())
	}
	for _, id := range []types.ObjID{1, 2} {
		if _, ok := tx.propertyScans.get(id); !ok {
			t.Fatalf("missing property scan on #%d", id)
		}
	}
	perms := PropWrite
	if ec := tx.SetPropertyInfo(2, "owned", nil, &perms); ec != types.E_NONE {
		t.Fatal(ec)
	}
	child, ec := tx.CreateObject([]types.ObjID{2}, 7)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	slot, ok := tx.object(child).properties.lookup("owned")
	if !ok || !isBasePlaceholder(slot) || slot.owner != 1 || slot.perms != perms {
		t.Fatalf("child ignored staged metadata: %+v", slot)
	}
	if other, _ := s.load(3).properties.lookup("owned"); other.owner != 7 || other.perms != chown {
		t.Fatalf("loaded sibling changed: %+v", other)
	}
}

func TestCreateSparseParentKeepsAncestorSlots(t *testing.T) {
	s := NewStore()
	addLoaded(t, s, 1, nil, map[string]Property{
		"origin": NewProperty(types.NewInt(1), 4, PropRead, false, true),
	})
	addLoaded(t, s, 2, []types.ObjID{1}, map[string]Property{
		"origin": placeholder(9, PropWrite),
	})
	addLoaded(t, s, 3, []types.ObjID{2}, map[string]Property{
		"own": NewProperty(types.NewInt(2), 1, PropRead, false, true),
	})
	s.ShareLoadedPropertySlots(nil)
	got := s.copyInheritedPropertiesLocked([]types.ObjID{3}, 7)
	if prop, ok := got.lookup("origin"); !ok || prop.owner != 9 || prop.perms != PropWrite || !isBasePlaceholder(prop) {
		t.Fatalf("lost nearest ancestor metadata: %+v", prop)
	}
}

func TestCreateCoveredShapeChecksOverflowAndRemovals(t *testing.T) {
	s := NewStore()
	addLoaded(t, s, 1, nil, map[string]Property{
		"origin": NewProperty(types.NewInt(1), 4, PropRead, false, true),
	})
	addLoaded(t, s, 2, []types.ObjID{1}, map[string]Property{
		"origin": placeholder(9, PropWrite),
		"own":    NewProperty(types.NewInt(2), 1, PropRead, false, true),
	})
	s.ShareLoadedPropertySlots(nil)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	copySlots := func() propTable { return tx.copyInheritedProperties([]types.ObjID{2}, 7) }
	if prop, _ := copySlots().lookup("origin"); prop.owner != 9 {
		t.Fatalf("lost closest owner: %+v", prop)
	}
	// Keep the original shapes, changing only the transaction's private slots.
	tx.mutableFacets(1, facetProperties).properties.put("extra", placeholder(5, PropRead))
	if prop, ok := copySlots().lookup("extra"); !ok || prop.owner != 5 {
		t.Fatalf("ignored overflow on covered ancestor: %+v", prop)
	}
	tx.mutableFacets(2, facetProperties).properties.remove("origin")
	if prop, ok := copySlots().lookup("origin"); !ok || prop.owner != 4 {
		t.Fatalf("missing ancestor slot after removal from parent: %+v", prop)
	}
}

func BenchmarkCreateInheritedSlots(b *testing.B) {
	for _, depth := range []int{1, 12} {
		s := NewStore()
		slots := make(map[string]Property)
		for i := range 256 {
			slots[fmt.Sprintf("slot%d", i)] = NewProperty(types.NewInt(1), 1, PropRead|PropChown, false, true)
		}
		addLoaded(b, s, 1, nil, slots)
		for k := range slots {
			slots[k] = placeholder(1, PropRead|PropChown)
		}
		for i := 2; i <= depth; i++ {
			addLoaded(b, s, types.ObjID(i), []types.ObjID{types.ObjID(i - 1)}, slots)
		}
		s.ShareLoadedPropertySlots(nil)
		parents := []types.ObjID{types.ObjID(depth)}
		for _, owner := range []types.ObjID{1, 7} {
			b.Run(fmt.Sprintf("depth=%d/owner=%d", depth, owner), func(b *testing.B) {
				tx := s.BeginSnapshot(0)
				defer tx.Release()
				b.ReportAllocs()
				for b.Loop() {
					table := tx.copyInheritedProperties(parents, owner)
					s.shareCreatedProperties(table)
				}
			})
		}
	}
}
