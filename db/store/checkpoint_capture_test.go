package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestCheckpointCaptureOwnsHistoricalGraphAndTaskRoots(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	mustDefine(t, store.DirectTxn(), 0, ":n", 0)
	mustDefine(t, store.DirectTxn(), 0, ":self", 0)
	anonID := AnonymousIdentityBase
	anon := NewObject(anonID, 0)
	anon.anonymous = true
	store.AddAnonymous(anon)
	waif := types.NewWaif(0, 0).SetProperty("n", types.NewInt(1))
	waif.SetProperty("self", waif)
	pending := types.NewWaif(0, 0).SetProperty("n", types.NewInt(2))
	anonValue := types.NewAnon(anonID)
	root := types.NewMap([][2]types.Value{{anonValue, waif}})
	if code := store.DirectTxn().DefineProperty(0, "graph", NewProperty(root, 0, PropRead|PropWrite, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := store.DirectTxn().DefineProperty(anonID, "alias", NewProperty(waif, 0, PropRead|PropWrite, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	store.SetPendingFinalizations([]types.Value{waif, pending})
	before := store.HistoryStats().Readers
	capture := store.CaptureCheckpoint([]types.Value{anonValue})
	defer capture.Close()
	if readers := store.HistoryStats().Readers; readers != before+1 {
		t.Fatalf("retained readers = %d, want %d", readers, before+1)
	}

	for i := int64(3); i < 6; i++ {
		if code := store.DirectTxn().SetWaifProperty(waif, "n", types.NewInt(i)); code != types.E_NONE {
			t.Fatal(code)
		}
		if code := store.DirectTxn().SetPropertyValue(0, "graph", types.NewInt(i)); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	if err := store.Recycle(anonID); err != nil {
		t.Fatal(err)
	}
	store.TakePendingFinalizations()
	snapshot, rewrite, err := capture.Materialize()
	if err != nil {
		t.Fatal(err)
	}
	capture.Close()
	if readers := store.HistoryStats().Readers; readers != before {
		t.Fatalf("readers after release = %d, want %d", readers, before)
	}
	if len(snapshot.AnonymousObjects) != 1 || len(snapshot.PendingFinalizations) != 1 {
		t.Fatalf("checkpoint has %d anonymous objects and %d pending roots",
			len(snapshot.AnonymousObjects), len(snapshot.PendingFinalizations))
	}
	frozenAnon := snapshot.AnonymousObjects[0]
	alias, ok := frozenAnon.Property("alias")
	if !ok {
		t.Fatal("captured anonymous property missing")
	}
	graph, ok := snapshot.Objects[0].Property("graph")
	if !ok {
		t.Fatal("captured numbered property missing")
	}
	taskRoot := rewrite.Rewrite(anonValue)
	frozenWaif, ok := graph.Value.MapGet(taskRoot)
	if !ok || frozenWaif != alias.Value || taskRoot.ID() != frozenAnon.ID {
		t.Fatalf("captured aliases diverged: map key %v, anonymous %d", taskRoot, frozenAnon.ID)
	}
	if value, ok := frozenWaif.GetProperty("n"); !ok || value.Int() != 1 {
		t.Fatalf("historical WAIF property = %v", value)
	}
	if self, ok := frozenWaif.GetProperty("self"); !ok || self != frozenWaif {
		t.Fatal("captured WAIF self-reference lost its identity")
	}
	if kept := snapshot.PendingFinalizations[0]; kept.WaifIdentity() != pending.WaifIdentity() {
		t.Fatalf("wrong pending root: %v", kept)
	}
}
