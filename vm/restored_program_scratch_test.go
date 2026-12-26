package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// A task restored from a checkpoint keeps its program for as long as it runs,
// so what is worked out once per program must be kept on that program too:
// queued_tasks() asks for every restored task's cleared variables, and finding
// them compiles the verb again.
func TestRestoredProgramKeepsWhatItResolves(t *testing.T) {
	registry := BuildVMRegistry()
	restore := func(source string) (*VM, *StackFrame) {
		program, diagnostics := registry.Compiler().CompileMOO([]string{source})
		if len(diagnostics) != 0 {
			t.Fatal(diagnostics)
		}
		session := newTestSessionWithTaskManager(registry)
		t.Cleanup(func() { _ = session.Close() })
		store, ctx := dbstore.NewStore(), task.NewContext()
		machine := NewVM(store, session)
		machine.Context = ctx
		machine.Task = task.NewState(1, 0, ctx.TicksRemaining, 1)
		if result := machine.Run(program); result.Flow != types.FlowSuspend {
			t.Fatalf("result = %+v, want suspend", result)
		}
		restored, err := RestoreVMSnapshot(machine.PersistenceVMSnapshot(), store, session, task.NewContext())
		if err != nil {
			t.Fatal(err)
		}
		return restored, restored.Frames[0]
	}

	machine, frame := restore("delay = 1; suspend(delay); return 0;")
	first, second := machine.clearedVariables(frame)(), machine.clearedVariables(frame)()
	if len(first) == 0 || &first[0] != &second[0] {
		t.Errorf("cleared variables %v were resolved again", first)
	}

	_, frame = restore("suspend(1); fork (0) x = 1; endfork return 0;")
	start, length, ok := frame.Program.ForkBody(1)
	if !ok {
		t.Fatal("the restored program has no fork body")
	}
	body, again := frame.Program.ExtractForkBody(start, length), frame.Program.ExtractForkBody(start, length)
	if body != again {
		t.Error("the fork body was extracted again")
	}
}
