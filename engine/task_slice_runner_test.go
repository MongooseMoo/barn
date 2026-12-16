package engine

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestSuspendedSliceDetachesRunnerCallbacks(t *testing.T) {
	s := NewRuntime(dbstore.NewStore())
	t.Cleanup(s.Stop)
	program := compileTestProgram(t, s.registry, "suspend(); return 42;")
	id := s.CreateBackgroundTask(types.ObjNothing, program, 0)
	suspended := s.taskManager.GetTask(id)
	if got := s.ProcessReadyTasks(); got != 1 || suspended.GetState() != task.TaskSuspended {
		t.Fatalf("processed %d tasks with suspended state %v", got, suspended.GetState())
	}
	machine := suspended.VM()
	if machine == nil || machine.Preempt != nil || machine.ExternalIO != nil || suspended.ContextValue().BeforeIrreversibleEffect != nil {
		t.Fatal("suspended task retained a pooled runner callback")
	}
	if outcome := s.Eval(types.ObjNothing, []string{"return 7;"}); outcome.Panic != nil || outcome.Result.Val.Int() != 7 {
		t.Fatalf("following slice = %+v", outcome)
	}
	if machine.Preempt != nil || machine.ExternalIO != nil || suspended.ContextValue().BeforeIrreversibleEffect != nil {
		t.Fatal("following slice changed callbacks on the suspended task")
	}
}

func BenchmarkShortBackgroundSlice(b *testing.B) {
	runtime := NewRuntime(dbstore.NewStore())
	b.Cleanup(runtime.Stop)
	program, diagnostics := runtime.registry.Compiler().CompileMOO([]string{"return 42;"})
	if len(diagnostics) != 0 {
		b.Fatal(diagnostics)
	}
	b.ReportAllocs()
	for b.Loop() {
		runtime.CreateBackgroundTask(types.ObjNothing, program, 0)
		if got := runtime.ProcessReadyTasks(); got != 1 {
			b.Fatalf("processed %d tasks, want one", got)
		}
	}
}
