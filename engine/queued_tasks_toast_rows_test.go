package engine

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/task"
)

// An empty fork body has the line after its fork statement (decompile.cc
// find_line_number).
func TestQueuedEmptyForkLine(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	t.Cleanup(rt.Stop)
	got := rt.EvalCommandOutput(0, `fork a (3600) endfork for i in [1..1] x = 1; fork b (3600) endfork x = 2; endfor r = {}; for q in (queued_tasks()) r = {@r, q[8]}; endfor kill_task(a); kill_task(b); return r;`)
	if got != "{1, {2, 6}}" {
		t.Errorf("empty fork lines = %s, want {1, {2, 6}}", got)
	}
}

// Toast reads the task number of these calls into a C int.
func TestTaskNumbersAreCInts(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	t.Cleanup(rt.Stop)
	got := rt.EvalCommandOutput(0, `fork t (3600) endfork r = {}; for d in ({1, 4294967296, -4294967296}) r = {@r, `+"`kill_task(t + d) ! ANY'"+`}; if (d == 1) continue; endif break; endfor return r;`)
	if got != "{1, {E_INVARG, 0}}" {
		t.Errorf("kill_task past 32 bits = %s, want {1, {E_INVARG, 0}}", got)
	}
}

// Toast lists a task on a background thread, newest thread first, and then one
// in exec() after every other task (tasks.cc bf_queued_tasks).
func TestQueuedTasksListsExternalWaitsLast(t *testing.T) {
	ctx := newTaskBuiltinExecution()
	makeTestWizard(ctx.Context, nil)
	manager := wireTestTaskManager(ctx)
	add := func(id int64, wait func(*task.State)) {
		tk := NewTask(id, 0, 1000, 1)
		tk.SetState(task.TaskRunning)
		manager.RegisterTask(tk)
		wait(&tk.State)
	}
	thread := func(handle int64) func(*task.State) {
		return func(tk *task.State) {
			tk.SuspendExec(task.ThreadWaitLabel, nil)
			tk.SetThreadHandle(tk.SuspendGeneration(), handle)
		}
	}
	add(1, func(tk *task.State) { tk.SuspendExec("executables/sleep", nil) })
	add(2, thread(1))
	add(3, thread(2))
	add(4, func(tk *task.State) { tk.SuspendIndefinite() })
	add(5, func(tk *task.State) { tk.SuspendSeconds(1e18) })
	result := callTaskBuiltin("queued_tasks", ctx, nil)
	var got []int64
	for _, row := range result.Val.Elements() {
		got = append(got, row.Get(1).Int())
	}
	if want := []int64{5, 4, 3, 2, 1}; !slices.Equal(got, want) {
		t.Errorf("queued_tasks() order = %v, want %v", got, want)
	}
}
