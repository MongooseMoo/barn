package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast runs a task's slice to its end before it runs the next command, and a
// task that has ended is in no queue bf_queued_tasks (tasks.cc) reads. So a
// client that has a task's output cannot find that task in queued_tasks().
// Barn sends the output while the slice is still settling.
func TestQueuedTasksOmitsTaskWhoseOutputWasSent(t *testing.T) {
	const owner = types.ObjID(5)
	for _, tc := range []struct {
		name, code string
		forked     bool
	}{
		{"fork that returns", "send_output(); return 1;", true},
		{"fork that raises", "send_output(); raise(E_PERM);", true},
		{"resumed task that returns", "suspend(0); send_output(); return 1;", false},
		{"resumed task that raises", "suspend(0); send_output(); raise(E_PERM);", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBoundaryTestStore(t)
			var rt *Runtime
			var observer *Task
			var owns bool
			var listedBefore int
			sent := 0
			var send builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
				listedBefore = len(rt.taskManager.GetQueuedTasks(nil))
				ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{
					Kind: task.PendingEffectAsyncStart, Start: func() {
						sent++
						owns = rt.OwnsQueuedTasks(owner)
						if err := rt.runTask(observer); err != nil {
							t.Error(err)
						}
					},
				})
				return types.Ok(types.NewInt(0))
			}
			rt = newTestRuntimeWithWorkersAndBuiltins(t, s, config.Options{}, 2,
				testBuiltinSlot("send_output", 0, 0, []int64{}, &send))
			defer rt.Stop()
			finishing := registerRowTask(t, rt, 6421, owner, tc.code)
			if tc.forked {
				finishing.Kind = task.TaskForked
			}
			observer = newRowTask(t, rt, 6422, 0,
				`return {queued_tasks(), queued_tasks(0, 1), queue_info(#5) && queue_info(#5)["num_bg_tasks"]};`)
			if err := rt.runTask(finishing); err != nil {
				t.Fatal(err)
			}
			if !tc.forked {
				if err := rt.runTask(finishing); err != nil {
					t.Fatal(err)
				}
			}
			if sent != 1 || listedBefore != 1 {
				t.Fatalf("output sent %d times, %d tasks listed while it ran, want 1 and 1", sent, listedBefore)
			}
			if got := resultString(observer); got != "{{}, 0, 0}" || owns {
				t.Fatalf("queued_tasks(), its count and num_bg_tasks when the output arrived = %s, owns queued tasks = %v, want {{}, 0, 0} and false", got, owns)
			}
		})
	}
}
