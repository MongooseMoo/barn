package server

import (
	"path/filepath"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

// TestRunningCheckpointSavesPendingFinalizations verifies that a checkpoint of
// a running server saves the values still waiting for :recycle, as Toast does
// in every checkpoint (server.cc write_values_pending_finalization), so a crash
// after it does not lose them.
func TestRunningCheckpointSavesPendingFinalizations(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	class := addTestObject(t, store, 9, dbstore.FlagWizard)
	addTestVerb(store, class, ":recycle", "#0.recycled = #0.recycled + 1;")
	addTestVerb(store, class, "recycle", "#0.recycled = #0.recycled + 100;")
	addTestVerb(store, system, "hold", "suspend();", "return args;")

	orphan, stored, held, begun := types.NewWaif(class, 2), types.NewWaif(class, 2), types.NewWaif(class, 2), types.NewWaif(class, 2)
	if !begun.BeginWaifRecycle() {
		t.Fatal("a new WAIF had already begun its recycle")
	}
	for name, value := range map[string]types.Value{"recycled": types.NewInt(0), "stored": stored} {
		if ec := store.DirectTxn().DefineProperty(system, name, dbstore.NewProperty(value, 2, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
			t.Fatalf("define %s: %v", name, ec)
		}
	}
	anonymous, ec := store.DirectTxn().CreateObject([]types.ObjID{class}, 2, true)
	if ec != types.E_NONE {
		t.Fatalf("create anonymous object: %v", ec)
	}

	// The WAIF only the anonymous object holds goes when its holder does.
	inner := types.NewWaif(class, 2)
	if ec := store.DirectTxn().DefineProperty(anonymous, "inner", dbstore.NewProperty(inner, 2, dbstore.PropRead, false, true)); ec != types.E_NONE {
		t.Fatalf("define inner: %v", ec)
	}

	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	// Keep the queue waiting, as it is while tasks run or a sweep is not due.
	runtime.HoldFinalizationUntilStarted()
	runtime.AdoptPendingFinalizations([]types.Value{inner, orphan, stored, held, begun, types.NewAnon(anonymous)})
	if _, err := runtime.RunServerVerbTask(0, "hold", []types.Value{held}, 2); err != nil {
		t.Fatalf("suspend the holding task: %v", err)
	}
	s := &Server{
		store:       store,
		runtime:     runtime,
		input:       NewInputProcessor(store, runtime),
		connManager: NewConnectionManager(0),
		dbPath:      filepath.Join(t.TempDir(), "world.db"),
	}

	// The second checkpoint shows that the first left the queue in place.
	for i := range 2 {
		if err := s.checkpoint(); err != nil {
			t.Fatal(err)
		}
		saved, err := dbformat.LoadDatabase(s.dbPath + ".new")
		if err != nil {
			t.Fatal(err)
		}
		if got := len(saved.PendingFinalizations); got != 2 {
			t.Fatalf("checkpoint %d saved %d pending values %v, want the unreferenced WAIF and anonymous object", i, got, saved.PendingFinalizations)
		}
		reloaded, err := saved.NewStoreFromDatabase()
		if err != nil {
			t.Fatal(err)
		}
		after := engine.NewRuntime(reloaded)
		after.HoldFinalizationUntilStarted()
		after.AdoptPendingFinalizations(reloaded.TakePendingFinalizations())
		after.ReleaseStartupFinalization()
		after.Stop()
		if got, ec := reloaded.DirectTxn().PropertyValue(system, "recycled"); ec != types.E_NONE || !got.Equal(types.NewInt(101)) {
			t.Fatalf("after reloading checkpoint %d #0.recycled = %v (%v), want each :recycle verb run once", i, got, ec)
		}
	}
}
