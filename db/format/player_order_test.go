package format

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// players() keeps its order across a checkpoint, and a player the file's list
// leaves out comes after the listed ones.
func TestPlayerOrderSurvivesCheckpoint(t *testing.T) {
	s := store.NewStore()
	for _, id := range []types.ObjID{0, 1, 2, 3} {
		if err := s.Add(store.NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	want := []types.ObjID{3, 0, 2}
	for _, id := range want {
		if code := s.DirectTxn().SetObjectFlag(id, store.FlagUser, true); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	loaded, err := dumpAndReload(s)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Players(); !slices.Equal(got, want) {
		t.Fatalf("reloaded players = %v, want %v", got, want)
	}

	database := &Database{Version: 17, Players: []types.ObjID{2, 2, 9}, Objects: map[types.ObjID]*store.ObjectBuilder{}}
	for _, id := range want {
		database.Objects[id] = store.NewObjectBuilder(id)
		database.Objects[id].SetFlags(store.FlagUser)
	}
	loaded, err = database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := loaded.Players(), []types.ObjID{2, 0, 3}; !slices.Equal(got, want) {
		t.Fatalf("players missing from the list = %v, want %v", got, want)
	}
}
