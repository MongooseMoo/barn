package task

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// suspend() changes the task's state before the VM saves the locals of its
// activations. Until then queued_tasks() lists the task as it stood when the
// slice started, or not at all when Toast would not have queued it.
func TestSuspendingTaskIsListedAsRunning(t *testing.T) {
	saved := func(name string) []*types.RuntimeVariableSnapshot {
		return []*types.RuntimeVariableSnapshot{{Names: []string{name}, Values: []types.Value{types.NewInt(1)}}}
	}
	variables := func(tk *State) string {
		t.Helper()
		entry, visible := tk.QueuedTaskSnapshot(nil, true, false)
		if !visible || !tk.ListedByQueuedTasks() {
			t.Fatal("the task is not listed")
		}
		return entry.Info.Get(11).String()
	}
	for _, seconds := range []float64{0, 5, -1} {
		tk := NewState(7, types.ObjID(2), 1000, 1)
		tk.SetState(TaskQueued)
		tk.StartExecution()
		tk.PushFrame(types.ActivationFrame{Verb: "body", LineNumber: 3})
		tk.SuspendSeconds(seconds)
		if tk.ListedByQueuedTasks() {
			t.Errorf("suspend(%v): a command is listed before its locals are saved", seconds)
		}
		tk.UpdateCallStackRuntimeVariableSnapshots(saved("first"))
		first := variables(tk)
		tk.SetExecutionActive(false)
		if got := variables(tk); got != first || got == types.NewEmptyMap().String() {
			t.Errorf("suspend(%v): variables %s, then %s", seconds, first, got)
		}

		tk.Resume(types.NewInt(0))
		tk.StartExecution()
		tk.NoteResumedSlice()
		tk.PushFrame(types.ActivationFrame{Verb: "called", LineNumber: 1})
		tk.SuspendSeconds(seconds)
		if got := variables(tk); got != first {
			t.Errorf("suspend(%v) in a later slice: variables %s, want %s", seconds, got, first)
		}
	}
}
