package vm

import (
	"slices"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestLineSyncDoesNotMaterializeRuntimeVariables(t *testing.T) {
	taskValue := &task.State{}
	taskValue.PushFrame(types.ActivationFrame{Verb: "raise"})
	machine := &VM{
		Context: &task.Context{},
		Task:    taskValue,
		Frames: []*StackFrame{{
			Program: &bytecode.Program{VarNames: []string{"local"}},
			Locals:  []types.Value{types.NewInt(42)},
		}},
	}

	machine.syncTaskLineNumbers()
	stack := taskValue.GetCallStack()
	if stack[0].LineNumber != 1 {
		t.Fatalf("line = %d, want 1", stack[0].LineNumber)
	}
	if stack[0].RuntimeVariables.Type() == types.TYPE_MAP {
		t.Fatal("line synchronization materialized a runtime-variable map")
	}
}

func TestCaughtErrorMaterializesObservedOrPendingValue(t *testing.T) {
	for _, handlerType := range []bytecode.HandlerType{bytecode.HandlerExcept, bytecode.HandlerFinally} {
		machine := &VM{}
		frame := &StackFrame{
			ExceptStack: []bytecode.Handler{{
				Type: handlerType, VarIndex: -1, HandlerIP: 10,
				Codes: []types.ErrorCode{types.E_DIV},
			}},
		}
		machine.pushFrame(frame)
		if machine.CurrentFrame() != frame {
			t.Fatal("fixture has no active frame")
		}
		handled, value := machine.HandleError(VMException{Code: types.E_DIV, Value: types.None})
		if !handled || machine.Frames[0].IP != 10 {
			t.Fatalf("handler %v did not receive control", handlerType)
		}
		if handlerType == bytecode.HandlerFinally {
			pending, ok := frame.PendingReasons[len(frame.PendingReasons)-1].Error.(VMException)
			if !ok || value.Len() != 4 || !pending.Value.Equal(value) {
				t.Fatal("finally did not preserve the original exception tuple")
			}
		} else if !value.IsNone() {
			t.Error("unnamed except materialized an unobserved exception value")
		}
	}
}

func TestTracebackRuntimeVariablesFollowServerOption(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		ctx := &task.Context{PendingEffects: []task.PendingEffect{{
			Kind:          task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{IncludeRTVars: enabled},
		}}}
		taskValue := &task.State{}
		taskValue.PushFrame(types.ActivationFrame{Verb: "boom"})
		machine := &VM{Context: ctx, Task: taskValue,
			Builtins: newTestSessionWithTaskManager(BuildVMRegistry())}
		machine.pushFrame(&StackFrame{
			Program: &bytecode.Program{VarNames: []string{"local", "unbound"}},
			Locals:  []types.Value{types.NewInt(42)},
		})
		traceback := machine.buildTraceback(1)
		frame := traceback.Get(1)
		wantLength := 6
		if enabled {
			wantLength = 7
		}
		if frame.Len() != wantLength {
			t.Fatalf("include_rt_vars=%v: frame length=%d, want %d", enabled, frame.Len(), wantLength)
		}
		if enabled {
			variables := frame.Get(7)
			value, found := variables.MapGet(types.NewStr("local"))
			// The bound local and every built-in variable, as Toast's
			// make_rt_var_map lists them; "unbound" is omitted.
			if !found || value.Int() != 42 || variables.Len() != 1+len(types.BuiltinVariableNames) {
				t.Fatal("traceback did not preserve bound local variables")
			}
		}
	}
}

func suspendedVariableSnapshot(t testing.TB) *types.RuntimeVariableSnapshot {
	t.Helper()
	registry := BuildVMRegistry()
	compiler := registry.Compiler()
	program, diagnostics := compiler.CompileMOO([]string{"delay = 1; suspend(delay); return 0;"})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	machine := &VM{Builtins: newTestSessionWithTaskManager(registry)}
	for ip := 1; ip <= len(program.Code); ip++ {
		cleared, ok := compiler.ClearedVariables(program, ip)
		if ok && slices.Contains(cleared, "delay") {
			return &types.RuntimeVariableSnapshot{
				Names:   []string{"delay", "kept"},
				Values:  []types.Value{types.NewInt(1), types.NewInt(42)},
				Cleared: machine.clearedVariables(&StackFrame{Program: program, IP: ip}),
			}
		}
	}
	t.Fatal("missing suspend call with a cleared delay")
	return nil
}

// A later activation waiting at the same call shares the names already found:
// finding them compiles the whole verb again.
func TestClearedVariablesAreResolvedOncePerProgram(t *testing.T) {
	registry := BuildVMRegistry()
	program, diagnostics := registry.Compiler().CompileMOO([]string{"delay = 1; suspend(delay); fork (0) x = 1; suspend(x); endfork return 0;"})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	machine := &VM{Builtins: newTestSessionWithTaskManager(registry)}
	for _, body := range []*bytecode.Program{program, program.ExtractFork(1)} {
		seen := 0
		for ip := 1; ip <= len(body.Code); ip++ {
			first := machine.clearedVariables(&StackFrame{Program: body, IP: ip})()
			if len(first) == 0 {
				continue
			}
			seen++
			second := machine.clearedVariables(&StackFrame{Program: body, IP: ip})()
			if &first[0] != &second[0] {
				t.Errorf("position %d was resolved again", ip)
			}
		}
		if seen == 0 {
			t.Error("no call clears a variable")
		}
	}
}

func TestConcurrentSuspendedVariables(t *testing.T) {
	snapshot := suspendedVariableSnapshot(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			variables := snapshot.ToMap()
			value, ok := variables.MapGet(types.NewStr("kept"))
			if variables.Len() != 1 || !ok || value.Int() != 42 {
				t.Errorf("want only the bound variable, got %v", variables)
			}
		})
	}
	wg.Wait()
}

func BenchmarkSuspendedVariables(b *testing.B) {
	snapshot := suspendedVariableSnapshot(b)
	b.ReportAllocs()
	for b.Loop() {
		snapshot.ToMap()
	}
}

func TestRuntimeVariableSnapshotSurvivesResume(t *testing.T) {
	taskValue := &task.State{}
	taskValue.PushFrame(types.ActivationFrame{Verb: "suspended"})
	machine := &VM{Task: taskValue}
	machine.pushFrame(&StackFrame{
		Program: &bytecode.Program{VarNames: []string{"local", "unbound"}},
		Locals:  []types.Value{types.NewInt(42)},
	})
	machine.snapshotTaskRuntimeVariables()
	before := taskValue.GetCallStack()[0]
	if before.RuntimeVariables.Type() == types.TYPE_MAP {
		t.Fatal("snapshot eagerly constructed a map")
	}
	machine.CurrentFrame().Locals[0] = types.NewInt(99)
	machine.snapshotTaskRuntimeVariables()
	after := taskValue.GetCallStack()[0]
	for i, frame := range []types.ActivationFrame{before, after} {
		variables := frame.RuntimeVariableMap()
		value, found := variables.MapGet(types.NewStr("local"))
		want := int64(42)
		if i == 1 {
			want = 99
		}
		// The bound local and every built-in variable; "unbound" is omitted.
		if !found || value.Int() != want || variables.Len() != 1+len(types.BuiltinVariableNames) {
			t.Fatalf("snapshot %d did not retain its bound locals", i)
		}
	}
}

func TestUncaughtStackCapturesOptionalRuntimeVariables(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		ctx := &task.Context{PendingEffects: []task.PendingEffect{{
			Kind:          task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{IncludeRTVars: enabled},
		}}}
		machine := &VM{Context: ctx,
			Builtins: newTestSessionWithTaskManager(BuildVMRegistry())}
		machine.pushFrame(&StackFrame{
			Program: &bytecode.Program{VarNames: []string{"local"}},
			Locals:  []types.Value{types.NewInt(42)},
		})
		stack := machine.snapshotActivationFrames(1)
		if (stack[0].RuntimeVariableSnapshot != nil) != enabled {
			t.Fatalf("include_rt_vars=%v: uncaught snapshot variable presence differs", enabled)
		}
		if enabled {
			value, found := stack[0].RuntimeVariableMap().MapGet(types.NewStr("local"))
			if !found || value.Int() != 42 {
				t.Fatal("uncaught snapshot lost the local")
			}
		}
	}
}
