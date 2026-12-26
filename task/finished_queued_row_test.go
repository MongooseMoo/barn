package task

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// A task can finish between queued_tasks() collecting the tasks and reading
// this one. Toast lists no finished task (tasks.cc bf_queued_tasks).
func TestFinishedTaskHasNoQueuedRow(t *testing.T) {
	for _, state := range []TaskState{TaskCompleted, TaskKilled} {
		tk := NewState(7, types.ObjID(2), 1000, 1)
		tk.Kind = TaskForked
		tk.PushFrame(types.ActivationFrame{Verb: "body", LineNumber: 3})
		tk.SetState(TaskQueued)
		if _, visible := tk.QueuedTaskSnapshot(nil, true, false); !visible {
			t.Fatal("a waiting fork has no row")
		}
		tk.SetState(TaskRunning)
		tk.ClearCallStack()
		tk.SetState(state)
		for _, countOnly := range []bool{false, true} {
			if _, visible := tk.QueuedTaskSnapshot(nil, true, countOnly); visible {
				t.Errorf("state %v, count only %v: a finished task has a row", state, countOnly)
			}
		}
	}
}
