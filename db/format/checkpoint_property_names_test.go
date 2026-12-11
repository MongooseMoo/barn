package format

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestCheckpointSerializesSharedInheritedPropertyNames(t *testing.T) {
	s := store.NewStore()
	if err := s.Add(store.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	tx := s.DirectTxn()
	property := store.NewProperty(types.NewInt(2), 0, store.PropRead, false, true)
	if code := tx.DefineProperty(0, "InheritedName", property); code != types.E_NONE {
		t.Fatal(code)
	}
	ids := make([]types.ObjID, 2)
	for i := range ids {
		id, code := tx.CreateObject([]types.ObjID{0}, 0)
		if code != types.E_NONE {
			t.Fatal(code)
		}
		ids[i] = id
	}
	if code := tx.SetPropertyValue(ids[1], "InheritedName", types.NewInt(9)); code != types.E_NONE {
		t.Fatal(code)
	}

	path := filepath.Join(t.TempDir(), "checkpoint.db")
	if err := WriteCheckpoint(path, s, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	db, err := LoadDatabaseReadOnly(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := db.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	snapshot := reloaded.Snapshot()
	for i, id := range ids {
		if names := snapshot.PropertyNames[id]; !slices.Equal(names, []string{"InheritedName"}) {
			t.Fatalf("#%d names = %v", id, names)
		}
		prop, ok := snapshot.Objects[id].Property("InheritedName")
		if !ok || prop.Clear != (i == 0) || i == 1 && prop.Value.Int() != 9 {
			t.Fatalf("#%d property = %+v, found = %t", id, prop, ok)
		}
	}
}
