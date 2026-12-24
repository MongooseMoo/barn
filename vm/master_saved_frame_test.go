package vm

import (
	"encoding/hex"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// masterSavedFingerprint is the fingerprint origin/master 6ac85a41 wrote for
// the program of testdata/master-suspended-loop-try-dollar.db: a verb with
// two `$` index contexts and a for loop whose try body suspended.
const masterSavedFingerprint = "77f11112ce99b83a2b13cd123df3488af7967716a7a7c43923e517ca8d2da607"

// TestFrameSavedByMasterRestores loads a checkpoint written by origin/master
// and resumes its suspended task. The restore recompiles the verb's source
// and accepts the frame only if the fingerprint is the one master saved, so
// the lines added for Toast's loop and try lookups and the compiler's
// temporaries must leave a program that compiled before unchanged.
func TestFrameSavedByMasterRestores(t *testing.T) {
	database, err := dbformat.LoadDatabase("testdata/master-suspended-loop-try-dollar.db")
	if err != nil {
		t.Fatal(err)
	}
	if len(database.SuspendedTasks) != 1 {
		t.Fatalf("suspended tasks = %d, want 1", len(database.SuspendedTasks))
	}
	saved := database.SuspendedTasks[0].Snapshot.VM
	if got := hex.EncodeToString(saved.Frames[0].Rebuild.Fingerprint[:]); got != masterSavedFingerprint {
		t.Fatalf("fixture fingerprint = %s, want %s", got, masterSavedFingerprint)
	}
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	registry := rebuildRegistry(t)
	session := newTestSessionWithTaskManager(registry)
	t.Cleanup(func() { _ = session.Close() })
	context := task.NewContext()
	context.Programmer = 2
	setTestWizardFlag(store, 2, true)
	context.TicksRemaining = sourceFuzzTicks
	restored, err := RestoreVMSnapshot(saved, store, session, context)
	if err != nil {
		t.Fatalf("frame saved by master does not restore: %v", err)
	}
	restored.TickLimit = sourceFuzzTicks
	restored.Task = task.NewState(1, context.Player, sourceFuzzTicks, sourceFuzzTaskBudget.Seconds())
	result := restored.Resume()
	for result.Flow == types.FlowSuspend {
		result = restored.Resume()
	}
	want := types.NewList([]types.Value{types.NewInt(3), types.NewList([]types.Value{types.NewInt(2), types.NewInt(3)}), types.NewInt(6)})
	if result.Flow != types.FlowReturn || !result.Val.Equal(want) {
		t.Fatalf("resumed task = %+v, want return %s", result, want)
	}
}
