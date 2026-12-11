package store

import (
	"fmt"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func checkpointPropertyNameFixture(t testing.TB, properties, children int) (*Store, []types.ObjID) {
	t.Helper()
	s := NewStore()
	root := NewObjectBuilder(0)
	root.SetFlags(FlagWizard | FlagRead | FlagWrite)
	if err := s.Add(root.Build()); err != nil {
		t.Fatal(err)
	}
	tx := s.DirectTxn()
	for i := range properties {
		if code := tx.DefineProperty(0, fmt.Sprintf("MixedCase%d", i), Property{value: types.NewInt(int64(i)), perms: PropRead}); code != types.E_NONE {
			t.Fatalf("define property %d: %v", i, code)
		}
	}
	ids := make([]types.ObjID, children)
	for i := range ids {
		id, code := tx.CreateObject([]types.ObjID{0}, 0, false)
		if code != types.E_NONE {
			t.Fatalf("create child %d: %v", i, code)
		}
		ids[i] = id
	}
	return s, ids
}

func TestCheckpointInheritedPropertyNamesStayIndependent(t *testing.T) {
	s, ids := checkpointPropertyNameFixture(t, 2, 3)
	tx := s.DirectTxn()
	anon, code := tx.CreateObject([]types.ObjID{0}, 0, true)
	mustOK(t, code)
	mustOK(t, tx.SetPropertyValue(ids[1], "MixedCase1", types.NewAnon(anon)))
	capture := s.CaptureCheckpoint(nil)
	defer capture.Close()
	mustOK(t, tx.RenameProperty(0, "MixedCase0", "Renamed"))
	mustOK(t, tx.DefineProperty(ids[2], "Local", Property{value: types.NewInt(4)}))

	writing, _, err := capture.MaterializeForSerialization()
	if err != nil {
		t.Fatal(err)
	}
	first := writing.OrderedPropertyNames(ids[0])
	second := writing.OrderedPropertyNames(ids[1])
	if first.Len() != 2 || first.At(0) != "MixedCase0" || !slices.Equal(first.names, second.names) {
		t.Fatalf("captured names = %v and %v", first.names, second.names)
	}
	if &first.names[0] != &second.names[0] {
		t.Fatal("serialization snapshots did not share the matching inherited lists")
	}
	prop, found := writing.Objects[ids[1]].Property("MixedCase1")
	if !found || len(writing.AnonymousObjects) != 1 || prop.Value.ID() != writing.AnonymousObjects[0].ID {
		t.Fatalf("inherited override lost its anonymous reference: %v, found = %t", prop, found)
	}

	detached, _, err := capture.Materialize()
	if err != nil {
		t.Fatal(err)
	}
	detached.PropertyNames[ids[0]][0] = "edited"
	if got := detached.PropertyNames[ids[1]][0]; got != "MixedCase0" {
		t.Fatalf("editing the public snapshot changed its sibling: %s", got)
	}
	if first.At(0) != "MixedCase0" {
		t.Fatalf("editing the public snapshot changed the serialization snapshot: %s", first.At(0))
	}
	fresh := s.Snapshot()
	want := []string{"Local", "Renamed", "MixedCase1"}
	if got := fresh.PropertyNames[ids[2]]; !slices.Equal(got, want) {
		t.Fatalf("new snapshot names = %v, want %v", got, want)
	}
}

func BenchmarkCheckpointInheritedPropertyNames(b *testing.B) {
	s, ids := checkpointPropertyNameFixture(b, 100, 10000)
	b.ReportAllocs()
	for b.Loop() {
		capture := s.CaptureCheckpoint(nil)
		snapshot, _, err := capture.MaterializeForSerialization()
		capture.Close()
		if err != nil || len(snapshot.Objects) != len(ids)+1 || snapshot.OrderedPropertyNames(ids[len(ids)-1]).Len() != 100 {
			b.Fatalf("objects = %d, materialize error = %v", len(snapshot.Objects), err)
		}
	}
}
