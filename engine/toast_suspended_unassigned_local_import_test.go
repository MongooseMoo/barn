package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast writes every runtime slot of a suspended activation, an unassigned
// local as TYPE_NONE (execute.cc write_rt_env, db_io.cc dbio_write_var), and
// queued_tasks(1) lists only slots that are not TYPE_NONE (execute.cc
// make_rt_var_map). A task Barn restores from Toast's checkpoint must list the
// same variables. See testdata/toast-suspended-unassigned-local.md.
func TestToastSuspendedImportOmitsUnassignedLocal(t *testing.T) {
	database := loadNativeImportFixture(t, "testdata/toast-suspended-unassigned-local.db", "4abe52988c385a9a3fdd60d6d269580ef696da781268e9122fcd7396bf8dff49")
	if len(database.SuspendedTasks) != 1 {
		t.Fatalf("native suspended tasks=%d, want 1", len(database.SuspendedTasks))
	}
	saved := database.SuspendedTasks[0]
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	runtime := newTestRuntimeWithBuiltins(t, store)
	defer runtime.Stop()
	if err := runtime.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	restored := runtime.GetTask(saved.Snapshot.ID)
	if restored == nil {
		t.Fatal("task was not restored")
	}
	variables := restored.ToQueuedTaskInfo(true).Get(11)
	if variables.Type() != types.TYPE_MAP {
		t.Fatalf("queued_tasks(1) variables=%s, want a map", variables)
	}
	if _, listed := variables.MapGet(types.NewStr("never")); listed {
		t.Fatalf("queued_tasks(1) variables=%s list the unassigned local never", variables)
	}
	if assigned, listed := variables.MapGet(types.NewStr("assigned")); !listed || !assigned.Equal(types.NewInt(2)) {
		t.Fatalf("queued_tasks(1) variables=%s, want assigned => 2", variables)
	}
}
