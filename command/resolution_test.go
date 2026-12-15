package command

import (
	"fmt"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestDeferredResolution(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 2, "player", 3, []types.ObjID{4})
	addCommandTestObject(t, store, 3, "room", types.ObjNothing, []types.ObjID{5})
	addCommandTestObject(t, store, 4, "key", 2, nil)
	addCommandTestObject(t, store, 5, "box", 3, nil)
	cmd := ParseCommand("put key in box")
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if ec := store.DirectTxn().SetObjectName(4, "coin"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	cmd.ResolveObjects(tx, 2, 3)
	if cmd.Dobj != 4 || cmd.Iobj != 5 {
		t.Fatalf("pre-hook objects = %d, %d", cmd.Dobj, cmd.Iobj)
	}
}

func BenchmarkHandledCommand(b *testing.B) {
	store := dbstore.NewStore()
	contents := make([]types.ObjID, 128)
	addCommandTestObject(b, store, 2, "player", 3, nil)
	for i := range contents {
		id := types.ObjID(i + 4)
		contents[i] = id
		addCommandTestObject(b, store, id, fmt.Sprintf("lamp %d", i), 3, nil)
	}
	addCommandTestObject(b, store, 3, "room", types.ObjNothing, contents)
	for b.Loop() {
		cmd := ParseCommand("put lamp in box")
		tx := store.BeginSnapshot(0)
		tx.Release()
		if len(cmd.Words) == 0 {
			b.Fatal("missing words")
		}
	}
}
