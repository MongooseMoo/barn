package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestContentsListReuse(t *testing.T) {
	store := dbstore.NewStore()
	for id := range types.ObjID(3) {
		if err := store.Add(dbstore.NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	read := func(tx *dbstore.StoreTxn) types.Value {
		v, ok := getBuiltinProperty(tx, 0, "contents")
		if !ok {
			t.Fatal("contents unavailable")
		}
		return v
	}
	for _, id := range []types.ObjID{1, 2} {
		if ec := tx.MoveObject(id, 0, 0); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	initial := read(tx)
	if n := testing.AllocsPerRun(100, func() { read(tx) }); n != 0 {
		t.Errorf("unchanged contents allocated %g times per read", n)
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	old := store.BeginSnapshot(0)
	defer old.Release()
	before := read(store.DirectTxn())
	if !before.Equal(types.NewObjectList([]types.ObjID{1, 2})) {
		t.Fatalf("published contents = %v", before)
	}
	if &read(old).Elements()[0] != &before.Elements()[0] {
		t.Error("snapshots of the same contents rebuilt the list")
	}
	writer := store.BeginSnapshot(0)
	defer writer.Release()
	if ec := writer.MoveObject(2, 0, 1); ec != types.E_NONE {
		t.Fatal(ec)
	}
	want := types.NewObjectList([]types.ObjID{2, 1})
	if !read(writer).Equal(want) || !read(old).Equal(initial) {
		t.Fatal("private reorder was missing or visible to another reader")
	}
	if ec := writer.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if !read(store.DirectTxn()).Equal(want) || !read(old).Equal(initial) || !before.Equal(types.NewObjectList([]types.ObjID{1, 2})) {
		t.Fatal("reorder changed a saved list or returned stale contents")
	}
	if ec := old.SetObjectName(0, "stale"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := old.Commit(); ec != types.E_INVARG || !old.ValidationFailed() {
		t.Fatalf("write after cached contents became stale: %v", ec)
	}
}
