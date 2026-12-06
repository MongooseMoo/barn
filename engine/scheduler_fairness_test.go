package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

func TestReadyWakeWaitsForPhysicalExecutionHandoff(t *testing.T) {
	s := newRuntimeWithWorkerCount(dbstore.NewStore(), config.Options{}, 1)
	defer s.Stop()
	tk := newReadyTestTask(t, s.registry, 90001, types.ObjNothing)
	s.QueueTask(tk)
	s.acquireTaskExecution(tk)
	s.acquireInheritedTaskExecution(tk.ID)
	tk.SetState(task.TaskQueued) // A builtin has yielded, but its VM still runs.
	if got := s.ProcessReadyBatch(); got != 0 {
		t.Fatalf("active VM dispatched again: %d", got)
	}
	if at := s.NextTaskWake(); !at.IsZero() {
		t.Fatalf("active VM would spin the idle timer: %v", at)
	}
	select {
	case <-s.ScheduleChanged():
	default:
	}
	s.releaseTaskExecution(tk.ID)
	if at := s.NextTaskWake(); !at.IsZero() || tk.TryClaimQueued() {
		t.Fatal("nested lease release exposed a still-active VM")
	}
	s.releaseTaskExecution(tk.ID)
	select {
	case <-s.ScheduleChanged():
	default:
		t.Fatal("physical handoff lost its wakeup")
	}
	if at := s.NextTaskWake(); at.IsZero() || at.After(time.Now()) {
		t.Fatalf("retained task is not ready after handoff: %v", at)
	}
	if got := s.ProcessReadyBatch(); got != 1 || tk.GetState() != task.TaskCompleted {
		t.Fatalf("retained task lost: count=%d state=%v", got, tk.GetState())
	}
	if at := s.NextTaskWake(); !at.IsZero() {
		t.Fatalf("idle runtime has a wake deadline: %v", at)
	}
}

func TestConcurrentReadierHandoffPreservesForkOrder(t *testing.T) {
	s := newRuntimeWithWorkerCount(dbstore.NewStore(), config.Options{}, 1)
	defer s.Stop()
	for attempt := range 10000 {
		parent := NewTask(int64(2*attempt+1), 0, 1000, 1)
		child := NewTask(int64(2*attempt+2), 0, 1000, 1)
		if !s.acquireTaskExecution(parent) {
			t.Fatal("parent did not acquire execution")
		}
		child.SetState(task.TaskQueued)
		child.SetReadier(&parent.State)
		child.SetVM(&vm.VM{}) // Readiness markers only; no VM executes.
		parent.SetVM(&vm.VM{})
		parent.SetState(task.TaskQueued) // suspend(0), before physical handoff.
		s.scheduler.Enqueue(child)
		s.scheduler.RequeueYield(parent, time.Now())
		start, released := make(chan struct{}), make(chan struct{})
		go func() {
			<-start
			s.releaseTaskExecution(parent.ID)
			close(released)
		}()
		close(start)
		batch := s.scheduler.ReadyBatch(time.Now(), nil)
		<-released
		if len(batch) == 0 {
			batch = s.scheduler.ReadyBatch(time.Now(), nil)
		}
		if len(batch) != 1 || batch[0] != child {
			t.Fatalf("attempt %d: parent overtook its fork during execution handoff", attempt)
		}
		// This fixture selects tasks without dispatching them. Complete the
		// parent so the readiness scan drops its barrier and retained entry.
		parent.SetState(task.TaskCompleted)
		s.scheduler.Ready(time.Now(), nil)
	}
}

func TestProcessReadyBatchRetainsTasksBetweenSelections(t *testing.T) {
	s := newRuntimeWithWorkerCount(dbstore.NewStore(), config.Options{}, 1)
	defer s.Stop()
	program := compileTestProgram(t, s.registry, "return 1;")
	firstID := s.CreateBackgroundTask(types.ObjNothing, program, 0)
	secondID := s.CreateBackgroundTask(types.ObjNothing, program, 0)
	if got := s.ProcessReadyBatch(); got != 1 {
		t.Fatalf("first selection = %d, want 1", got)
	}
	if s.GetTask(firstID).GetState() != task.TaskCompleted || s.GetTask(secondID).GetState() != task.TaskQueued {
		t.Fatal("bounded selection did not leave its sibling queued")
	}
	// The all-ready API must also see pending work removed from the heap.
	if got := s.ProcessReadyTasks(); got != 1 {
		t.Fatalf("remaining selection = %d, want 1", got)
	}
	if s.GetTask(secondID).GetState() != task.TaskCompleted {
		t.Fatal("pending task was lost")
	}
	if got := s.ProcessReadyBatch(); got != 0 {
		t.Fatalf("completed tasks selected again: %d", got)
	}
}

// On the concurrent (MVCC) scheduler, a pass runs all ready optimistic tasks in
// one batch rather than one task per pass — so two ready background tasks both
// complete in a single ProcessReadyTasks call.
func TestProcessReadyTasksRunsAllReadyTasksInOnePass(t *testing.T) {
	s := NewRuntime(dbstore.NewStore())
	t.Cleanup(s.Stop)
	program, diagnostics := s.registry.Compiler().CompileMOO([]string{"return 1;"})
	if len(diagnostics) != 0 {
		t.Fatalf("compile task: %v", diagnostics)
	}

	firstID := s.CreateBackgroundTask(types.ObjNothing, program, 0)
	secondID := s.CreateBackgroundTask(types.ObjNothing, program, 0)

	if got := s.ProcessReadyTasks(); got != 2 {
		t.Fatalf("scheduler pass ran %d tasks, want 2", got)
	}
	if got := s.GetTask(firstID).GetState(); got != task.TaskCompleted {
		t.Fatalf("first task state = %v, want completed", got)
	}
	if got := s.GetTask(secondID).GetState(); got != task.TaskCompleted {
		t.Fatalf("second task state = %v, want completed", got)
	}
}
