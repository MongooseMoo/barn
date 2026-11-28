package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestNonDebugPushRefTypeErrorLeavesBalancedStack(t *testing.T) {
	tests := []struct {
		name       string
		assignment string
	}{
		{name: "string/index", assignment: `x = "abc"; x[1][1] = suspend(0);`},
		{name: "string/range", assignment: `x = "abc"; x[1][1..2] = suspend(0);`},
		{name: "integer/index", assignment: `x = 5; x[1][1] = suspend(0);`},
		{name: "integer/range", assignment: `x = 5; x[1][1..2] = suspend(0);`},
	}
	registry := BuildVMRegistry()
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			program, diagnostics := registry.Compiler().CompileMOO([]string{
				test.assignment,
				`return "continued";`,
			})
			if len(diagnostics) != 0 {
				t.Fatal(diagnostics)
			}
			machine := NewVM(dbstore.NewStore(), newTestSessionWithTaskManager(registry))
			machine.Context = task.NewContext()
			machine.Task = task.NewState(1, 0, machine.Context.TicksRemaining, 1)
			frame := machine.PrepareVerbFrame(program, 0, 0, 0, "test", 0, nil)
			frame.VerbDebug = false
			if machine.CurrentFrame() != frame {
				t.Fatal("test frame is not active")
			}
			if result := machine.ExecuteLoop(); result.Flow != types.FlowSuspend {
				t.Fatalf("result = %+v, want suspend", result)
			}
			// The RHS suspends after the descent and before the writeback.
			snapshot := machine.PersistenceVMSnapshot()
			stack := snapshot.Frames[0].Stack
			if len(stack) != 1 || !stack[0].Equal(types.NewInt(0)) {
				t.Errorf("stack at suspend = %v, want only the suspend result [0]", stack)
			}
			want := types.NewStr("continued")
			if result := machine.Resume(); result.Flow != types.FlowReturn || !result.Val.Equal(want) {
				t.Errorf("result after resume = %+v, want return %v", result, want)
			}
		})
	}
}
