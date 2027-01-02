package format

import (
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// loadedObject returns a builder in the state the object reader leaves it:
// own definitions named, slots held by position. Slot i holds the int i and is
// owned by the object.
func loadedObject(id types.ObjID, parents []types.ObjID, definitions []string, slotCount int) *store.ObjectBuilder {
	obj := store.NewObjectBuilder(id)
	obj.SetParents(parents)
	obj.SetPropDefsCount(len(definitions))
	obj.SetPropOrder(definitions)
	var slots store.LoadedSlots
	for i := range slotCount {
		slots.Append(store.NewProperty(types.NewInt(int64(i)), id, store.PropRead, false, i < len(definitions)))
	}
	obj.SetLoadedSlots(&slots)
	return obj
}

func requireSlots(t *testing.T, obj *store.ObjectBuilder, want map[string]int64) {
	t.Helper()
	for name, value := range want {
		prop, ok := obj.Property(name)
		if !ok {
			t.Errorf("#%d has no property %q", obj.ID(), name)
			continue
		}
		if prop.Value.Int() != value {
			t.Errorf("#%d.%s = %v, want slot %d", obj.ID(), name, prop.Value, value)
		}
	}
	if got := obj.PropertyCount(); got != len(want) {
		t.Errorf("#%d has %d properties, want %d", obj.ID(), got, len(want))
	}
}

func TestSurplusSlotOrder(t *testing.T) {
	for _, count := range []int{10, 11, 12} {
		defs := []string{"a", "b", "c", "d", "e", "f"}
		obj := loadedObject(0, nil, defs, count)
		db := &Database{Objects: map[types.ObjID]*store.ObjectBuilder{0: obj}}
		db.resolvePropertyNames()
		for i := len(defs); i < count; i++ {
			obj.SetProperty(inheritedSlotPlaceholder(i), store.NewProperty(
				types.NewInt(int64(i)), types.ObjID(100+i), store.PropertyPerms(i%8), i == 10, false))
		}
		first, second, err := checkpointTwice(db)
		if err != nil {
			t.Fatal(err)
		}
		for round, saved := range []persistedState{first, second} {
			for i := len(defs); i < count; i++ {
				p, ok := saved.snapshot.Objects[0].Property(inheritedSlotPlaceholder(i))
				if !ok || p.Owner != types.ObjID(100+i) || p.Perms != store.PropertyPerms(i%8) ||
					p.Clear != (i == 10) || (!p.Clear && p.Value != types.NewInt(int64(i))) {
					t.Fatalf("%d slots, save %d, slot %d: %+v (present %v)", count, round+1, i, p, ok)
				}
			}
		}
	}
}

func TestResolvePropertyNamesNamesSlotsFromTheAncestry(t *testing.T) {
	database := &Database{Objects: map[types.ObjID]*store.ObjectBuilder{
		1: loadedObject(1, nil, []string{"a", "b"}, 2),
		2: loadedObject(2, []types.ObjID{1}, []string{"c"}, 3),
		// An instance: no definitions, one parent, as many slots as the parent.
		3: loadedObject(3, []types.ObjID{2}, nil, 3),
		// Fewer slots than the ancestry defines: the leading names apply.
		4: loadedObject(4, []types.ObjID{2}, nil, 2),
		// More slots than the ancestry defines: the rest keep placeholders.
		5: loadedObject(5, []types.ObjID{2}, nil, 4),
		// Two parents: self, then each parent's ancestry, each object once.
		6: loadedObject(6, []types.ObjID{2, 1}, []string{"d"}, 4),
		// A parent loop must not hang, and resolves to placeholders.
		7: loadedObject(7, []types.ObjID{8}, nil, 1),
		8: loadedObject(8, []types.ObjID{7}, nil, 1),
	}}
	database.AnonymousObjs = []*store.ObjectBuilder{loadedObject(3, []types.ObjID{2}, nil, 3)}

	database.resolvePropertyNames()

	requireSlots(t, database.Objects[1], map[string]int64{"a": 0, "b": 1})
	requireSlots(t, database.Objects[2], map[string]int64{"c": 0, "a": 1, "b": 2})
	requireSlots(t, database.Objects[3], map[string]int64{"c": 0, "a": 1, "b": 2})
	requireSlots(t, database.Objects[4], map[string]int64{"c": 0, "a": 1})
	requireSlots(t, database.Objects[5], map[string]int64{"c": 0, "a": 1, "b": 2, "_inherited_3": 3})
	requireSlots(t, database.Objects[6], map[string]int64{"d": 0, "c": 1, "a": 2, "b": 3})
	requireSlots(t, database.Objects[7], map[string]int64{"_inherited_0": 0})
	requireSlots(t, database.Objects[8], map[string]int64{"_inherited_0": 0})
	requireSlots(t, database.AnonymousObjs[0], map[string]int64{"c": 0, "a": 1, "b": 2})
}

func TestMetadataAfterReload(t *testing.T) {
	for _, valid := range []bool{true, false} {
		root := loadedObject(0, nil, []string{"p", "_inherited_0"}, 2)
		child := loadedObject(1, []types.ObjID{0}, nil, 3)
		root.SetChildren([]types.ObjID{1})
		db := &Database{Objects: map[types.ObjID]*store.ObjectBuilder{0: root, 1: child}}
		db.resolvePropertyNames()
		if !valid {
			root.SetProperty("p", store.NewProperty(types.None, 0, store.PropRead, true, true))
		}
		for _, name := range []string{"p", "_inherited_0", "_inherited_2"} {
			child.SetProperty(name, store.NewProperty(types.None, 1, store.PropWrite, true, false))
		}
		s, err := db.NewStoreFromDatabase()
		if err != nil {
			t.Fatal(err)
		}
		s, err = dumpAndReload(s)
		if err != nil {
			t.Fatal(err)
		}
		tx := s.BeginSnapshot(0)
		for _, name := range []string{"p", "_inherited_0", "_inherited_2"} {
			want := types.E_NONE
			if name == "_inherited_2" || name == "p" && !valid {
				want = types.E_PROPNF
			}
			for range 2 {
				info, clear, ec := tx.FindLivePropertyWithClearState(1, name)
				if ec != want || ec == types.E_NONE && (!clear || info.Owner != 1 || info.Perms != store.PropWrite || !info.Value.IsNone()) {
					t.Fatalf("valid=%t %s: %+v clear=%v error=%v, want %v", valid, name, info, clear, ec, want)
				}
			}
		}
		tx.Release()
	}
}
