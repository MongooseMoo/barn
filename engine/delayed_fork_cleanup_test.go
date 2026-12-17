package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestKillDelayedForkReleasesWaitingEntry(t *testing.T) {
	for _, mode := range []string{"task-row", "runtime"} {
		t.Run(mode, func(t *testing.T) {
			rt := NewRuntime(newBoundaryTestStore(t))
			t.Cleanup(rt.Stop)
			victimDelay, survivorDelay := 60, 120
			if mode == "runtime" {
				victimDelay, survivorDelay = survivorDelay, victimDelay
			}
			out := rt.Eval(0, []string{
				fmt.Sprintf("fork victim (%d) return 1; endfork", victimDelay),
				fmt.Sprintf("fork survivor (%d) return 2; endfork", survivorDelay),
				"return {victim, survivor};",
			})
			if out.Panic != nil || out.Result.Flow != types.FlowReturn {
				t.Fatalf("fork creation: %+v", out)
			}
			victim := rt.GetTask(out.Result.Val.Get(1).Int())
			survivor := rt.GetTask(out.Result.Val.Get(2).Int())
			if victim == nil || survivor == nil {
				t.Fatal("one of the new forks is missing")
			}
			assertQueueOwnsOnly(t, received(rt.scheduler), victim, survivor)
			if mode == "task-row" {
				out := rt.Eval(0, []string{fmt.Sprintf("kill_task(%d); return 0;", victim.ID)})
				if out.Panic != nil || out.Result.Flow != types.FlowReturn {
					t.Fatalf("kill_task: %+v", out)
				}
			} else if err := rt.KillTask(victim.ID, 0); err != nil {
				t.Fatal(err)
			}
			if victim.GetState() != task.TaskKilled {
				t.Fatalf("victim state = %v", victim.GetState())
			}
			assertQueueOwnsOnly(t, received(rt.scheduler), survivor)
			if victim.waiting.Load() != nil {
				t.Fatal("killed fork has a waiting mark")
			}
			rt.CleanupFinishedTasks()
			if rt.GetTask(victim.ID) != nil {
				t.Fatal("completed cleanup kept the killed fork")
			}
			assertNextDelayedFork(t, rt, survivor)
		})
	}
}

func TestKillDelayedForkBeforeEnqueue(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	t.Cleanup(rt.Stop)
	victim := NewTask(1, 0, 100, 1)
	victim.Kill()
	rt.scheduler.Enqueue(victim)
	assertQueueOwnsOnly(t, received(rt.scheduler))
	if victim.waiting.Load() != nil {
		t.Fatal("killed fork acquired a waiting mark")
	}
}

func assertNextDelayedFork(t *testing.T, rt *Runtime, child *Task) {
	t.Helper()
	start, _, _ := child.SchedulingSnapshot()
	if wake := rt.NextTaskWake(); !wake.Equal(start) {
		t.Fatalf("next wake = %v, want %v", wake, start)
	}
	catalog := rt.taskManager.Unfinished()
	if ready := rt.scheduler.Ready(start.Add(-time.Nanosecond), catalog); len(ready) != 0 {
		t.Fatalf("premature readiness = %v", ready)
	}
	if ready := rt.scheduler.Ready(start, catalog); len(ready) != 1 || ready[0] != child {
		t.Fatalf("ready at wake = %v, want just task %d", ready, child.ID)
	}
	assertQueueOwnsOnly(t, received(rt.scheduler))
}
