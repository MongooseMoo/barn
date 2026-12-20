package vm

import (
	"path/filepath"
	"strings"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// A frame kept in Barn's form keeps the player variable it inherited without
// a slot for it (StackFrame.PlayerVariable) across a checkpoint, so the verbs
// it calls after a restart still get that player.
func TestBarnFormCheckpointKeepsInheritedPlayerVariable(t *testing.T) {
	registry := rebuildRegistry(t)
	program, diagnostics := registry.Compiler().CompileMOO(strings.Split("suspend(0); return 1;", "\n"))
	if len(diagnostics) != 0 {
		t.Fatalf("does not compile: %v", diagnostics)
	}
	if program.BuiltinSlots.Player != 0 {
		t.Fatal("program has a player slot; the test needs one without")
	}
	session := newTestSessionWithTaskManager(registry)
	t.Cleanup(func() { _ = session.Close() })
	store := newCheckpointResumeStore(t)
	machine := newSourceFuzzVM(store, session, 1, sourceFuzzTicks)
	machine.Context.Programmer, machine.Context.IsWizard, machine.Task.Programmer = 2, true, 2
	if result := machine.Run(program); result.Flow != types.FlowSuspend {
		t.Fatalf("task did not suspend: %+v", result)
	}
	inherited := types.ObjNothing
	machine.CurrentFrame().PlayerVariable = &inherited
	suspended := []task.Snapshot{{
		ID: 1, Owner: machine.Task.Owner, State: task.TaskSuspended,
		WakeValue: types.NewInt(0), TaskLocal: types.NewEmptyMap(),
		Programmer: machine.Context.Programmer, This: machine.Context.ThisObj,
		ReadingPlayer: types.ObjNothing, VM: machine.PersistenceVMSnapshot(),
	}}
	path := filepath.Join(t.TempDir(), "checkpoint.db")
	if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := restoreReloaded(t, registry, reloaded.SuspendedTasks[0].Snapshot.VM)
	if err != nil {
		t.Fatal(err)
	}
	got := restored.CurrentFrame().PlayerVariable
	if got == nil || *got != types.ObjNothing {
		t.Fatalf("restored inherited player variable = %v, want #-1", got)
	}
}
