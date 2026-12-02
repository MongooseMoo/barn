package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestSingleEvalUsesNormalFrameLifecycle(t *testing.T) {
	store := newBytecodeVerbStore()
	registry := BuildVMRegistry()
	program, diagnostics := registry.Compiler().CompileMOO([]string{`return eval("return 42;");`})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	machine := NewVM(store, newTestSessionWithTaskManager(registry))
	machine.Context = task.NewContext()
	machine.Context.Store = store
	machine.Context.Player = 0
	machine.Context.Programmer = 0
	machine.Task = task.NewState(1, 0, 30_000, 10)
	machine.Resumable = true

	result := machine.Run(program)
	want := types.NewList([]types.Value{types.NewInt(1), types.NewInt(42)})
	if result.Flow != types.FlowReturn || !result.Val.Equal(want) {
		t.Fatalf("eval result = %+v, want %v", result, want)
	}
}
