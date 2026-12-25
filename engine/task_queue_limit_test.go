package engine

import (
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func taskQueueLimitStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := newConflictTestStore(t)
	limit := dbstore.NewProperty(types.NewInt(1), 0, dbstore.PropRead|dbstore.PropWrite, false, true)
	if code := store.DirectTxn().DefineProperty(0, "queued_task_limit", limit); code != types.E_NONE {
		t.Fatal(code)
	}
	return store
}

func TestForkQueueLimitSnapshotBoundary(t *testing.T) {
	m := NewTaskManager()
	tx := taskQueueLimitStore(t).DirectTxn()
	count := 0
	enqueue := func() {
		count++
		child := NewTask(int64(count), 0, 1000, 1)
		child.Kind = task.TaskForked
		child.SetState(task.TaskQueued)
		m.RegisterTask(child)
	}
	if !m.withBackgroundQueueSlot(tx, 0, enqueue) || m.withBackgroundQueueSlot(tx, 0, enqueue) || count != 1 {
		t.Fatalf("admitted %d tasks with quota one", count)
	}
}

func BenchmarkForkQueueSlot(b *testing.B) {
	s := dbstore.NewStore()
	if err := s.Add(dbstore.NewObject(0, 0)); err != nil {
		b.Fatal(err)
	}
	tx := s.DirectTxn()
	limit := dbstore.NewProperty(types.NewInt(5000), 0, dbstore.PropRead|dbstore.PropWrite, false, true)
	if code := tx.DefineProperty(0, "queued_task_limit", limit); code != types.E_NONE {
		b.Fatal(code)
	}
	m := NewTaskManager()
	// Two programmers, so the server as a whole is past the limit of each.
	for i := range 9000 {
		child := NewTask(int64(i+1), 0, 1000, 1)
		child.Kind = task.TaskForked
		child.Programmer = types.ObjID(i % 2)
		child.SetState(task.TaskQueued)
		m.RegisterTask(child)
	}
	b.ReportAllocs()
	for b.Loop() {
		if !m.withBackgroundQueueSlot(tx, 0, func() {}) {
			b.Fatal("quota unexpectedly full")
		}
	}
}

func TestConcurrentForkAndSuspendShareQueueLimit(t *testing.T) {
	rt := NewRuntime(taskQueueLimitStore(t))
	t.Cleanup(rt.Stop)
	fork := rt.GetTask(rt.CreateForegroundTask(0, compileTestProgram(t, rt.registry, `
		try fork id (60) endfork return id; except e (E_QUOTA) return e[1]; endtry
	`)))
	suspend := rt.GetTask(rt.CreateForegroundTask(0, compileTestProgram(t, rt.registry, "return `suspend(60) ! E_QUOTA';")))
	start := make(chan struct{})
	finished := make(chan error, 2)
	for _, queued := range []*Task{fork, suspend} {
		go func() {
			<-start
			finished <- rt.runTask(queued)
		}()
	}
	close(start)
	for range 2 {
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
	}
	quota := types.NewErr(types.E_QUOTA)
	if suspend.GetState() == task.TaskSuspended {
		if fork.Result.Flow != types.FlowReturn || !fork.Result.Val.Equal(quota) {
			t.Fatalf("fork result = %+v, want E_QUOTA beside admitted suspension", fork.Result)
		}
	} else if suspend.Result.Flow != types.FlowReturn || !suspend.Result.Val.Equal(quota) || fork.Result.Val.Type() != types.TYPE_INT {
		t.Fatalf("fork result = %+v and suspend result = %+v, want fork ID and E_QUOTA", fork.Result, suspend.Result)
	}
}

// Every fork and timed suspension in the world takes the quota lock. A fork
// waiting for the scheduler must not hold it, and its registered child must
// already count against the limit of one.
func TestForkReleasesQueueLimitBeforeWaitingForScheduler(t *testing.T) {
	store := taskQueueLimitStore(t)
	rt := NewRuntime(store)
	t.Cleanup(rt.Stop)
	parent := rt.GetTask(rt.CreateForegroundTask(0, compileTestProgram(t, rt.registry, `
		fork id (60) endfork return id;
	`)))

	rt.scheduler.mu.Lock()
	unlock := sync.OnceFunc(rt.scheduler.mu.Unlock)
	defer unlock()
	ran := make(chan error, 1)
	go func() { ran <- rt.runTask(parent) }()
	for deadline := time.Now().Add(10 * time.Second); len(rt.taskManager.Unfinished()) < 2; {
		if time.Now().After(deadline) {
			t.Fatal("fork did not register its child")
		}
		time.Sleep(time.Millisecond)
	}
	admitted := make(chan bool, 1)
	go func() {
		admitted <- rt.taskManager.withBackgroundQueueSlot(store.DirectTxn(), 0, func() {})
	}()
	select {
	case got := <-admitted:
		if got {
			t.Error("admitted a second background task with quota one")
		}
	case <-time.After(5 * time.Second):
		t.Error("the quota lock is held while a fork waits for the scheduler")
	}
	unlock()
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
	child := rt.GetTask(parent.Result.Val.Int())
	if child == nil {
		t.Fatalf("fork returned %v, want its child's ID", parent.Result.Val)
	}
	rt.scheduler.mu.Lock()
	defer rt.scheduler.mu.Unlock()
	rt.scheduler.receiveLocked()
	if !rt.scheduler.inWaitingLocked(child) {
		t.Error("the child was never queued")
	}
}

func TestForkQueueLimitFreesDiscardedAttempt(t *testing.T) {
	store := taskQueueLimitStore(t)
	attempts := 0
	conflict := builtins.BuiltinFunc(func(_ *builtins.Execution, _ []types.Value) types.Result {
		attempts++
		if attempts == 1 {
			if code := store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(1)); code != types.E_NONE {
				return types.Err(code)
			}
		}
		return types.Ok(types.NewInt(0))
	})
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("force_conflict_once", 0, 0, nil, &conflict))
	t.Cleanup(rt.Stop)
	parent := rt.GetTask(rt.CreateForegroundTask(0, compileTestProgram(t, rt.registry, `
		v = #0.v; fork id (60) endfork force_conflict_once(); return {v, id};
	`)))
	if err := rt.runTask(parent); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || parent.Result.Flow != types.FlowReturn || parent.Result.Val.Type() != types.TYPE_LIST {
		t.Fatalf("attempts = %d, result = %+v, want a retried successful fork", attempts, parent.Result)
	}
	id := parent.Result.Val.Get(2).Int()
	if got := parent.Result.Val.Get(1).Int(); got != 1 || id <= 0 {
		t.Fatalf("result = %v, want updated value and successful fork ID", parent.Result.Val)
	}
	count := 0
	for _, queued := range rt.taskManager.Unfinished() {
		if _, counted := queued.BackgroundQueueOwner(); counted {
			if queued.ID != id {
				t.Errorf("a discarded fork remained queued as task %d, want only %d", queued.ID, id)
			}
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%d background tasks remain queued, want 1", count)
	}
}

func TestForkQueueLimitCountsRestoredQueuedContinuation(t *testing.T) {
	rt := NewRuntime(taskQueueLimitStore(t))
	t.Cleanup(rt.Stop)
	// A native checkpoint restores a woken continuation in the runnable queue
	// without calling Resume on the newly constructed task state.
	restored := NewTask(9001, 7, 1000, 5)
	restored.Kind = task.TaskSuspendedTask
	restored.PushFrame(types.ActivationFrame{Programmer: 0})
	restored.SetState(task.TaskQueued)
	rt.taskManager.RegisterTask(restored)
	parent := rt.GetTask(rt.CreateForegroundTask(0, compileTestProgram(t, rt.registry, `
		try fork id (60) endfork return id; except e (E_QUOTA) return e[1]; endtry
	`)))
	if err := rt.runTask(parent); err != nil {
		t.Fatal(err)
	}
	if !parent.Result.Val.Equal(types.NewErr(types.E_QUOTA)) {
		t.Fatalf("fork result = %+v, want E_QUOTA beside restored continuation", parent.Result)
	}
}

// yin() that suspends and every builtin Toast runs through background_thread()
// check the limit as suspend() does. A yin() with budget to spare and inline
// calls do not suspend, so they do not.
func TestSuspendingBuiltinsObeyQueueLimit(t *testing.T) {
	for _, tc := range []struct{ code, want string }{
		{"yin(0, ticks_left() + 1)", "E_QUOTA"},
		{"yin()", "0"},
		{"sort({2, 1})", "E_QUOTA"},
		{"all_members(1, {1, 2, 1})", "E_QUOTA"},
		{`background_test("done", 1)`, "E_QUOTA"},
		{`curl("http://127.0.0.1:1/")`, "E_QUOTA"},
		{"set_thread_mode(0) || sort({2, 1})", "{1, 2}"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			rt := newTestRuntimeWithWorkersAndBuiltins(t, taskQueueLimitStore(t), config.Options{OutboundNetwork: true}, 1)
			t.Cleanup(rt.Stop)
			queued := newRowTask(t, rt, 9100, 0, "fork (60) endfork return `"+tc.code+" ! E_QUOTA';")
			if err := rt.runTask(queued); err != nil {
				t.Fatal(err)
			}
			if queued.GetState() != task.TaskCompleted || queued.Result.Val.String() != tc.want {
				t.Fatalf("state %v, result %+v; want %s", queued.GetState(), queued.Result, tc.want)
			}
		})
	}
}

// Toast charges suspend() to the programmer of the calling verb and a threaded
// builtin to the programmer of the task's first activation.
func TestThreadedBuiltinChargesFirstActivation(t *testing.T) {
	store := taskQueueLimitStore(t)
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1)
	t.Cleanup(rt.Stop)
	for _, tc := range []struct {
		root, caller types.ObjID
		want         string
	}{
		{0, 1, "E_QUOTA"},
		{1, 0, ""},
	} {
		queued := newRowTask(t, rt, 9200+int64(tc.root), tc.root, "return 0;")
		queued.PushFrame(types.ActivationFrame{Programmer: tc.root})
		queued.PushFrame(types.ActivationFrame{Programmer: tc.caller})
		queued.SetState(task.TaskRunning)
		ctx := queued.Context
		ctx.Programmer, ctx.StoreTxn = tc.caller, store.DirectTxn()
		// One queued task of #0 fills its limit of one; #1 has no limit.
		if tc.root == 0 {
			child := NewTask(9300, 0, 1000, 1)
			child.Kind = task.TaskForked
			child.SetState(task.TaskQueued)
			rt.taskManager.RegisterTask(child)
		}
		sort, _ := rt.registry.Get("sort")
		execution := rt.session.NewExecution(ctx, &queued.State)
		execution.CanSuspend = true
		result := sort(execution, []types.Value{types.NewList([]types.Value{types.NewInt(1)})})
		if tc.want == "" && result.Flow != types.FlowSuspend || tc.want != "" && result.Error != types.E_QUOTA {
			t.Errorf("sort() in a task of #%d called by a verb of #%d = %+v, want %q", tc.root, tc.caller, result, tc.want)
		}
	}
}

// Toast counts neither a task waiting for a background thread nor one whose
// yin() returned at once, which Barn requeues to commit.
func TestQueueLimitIgnoresThreadWaitsAndCommitYields(t *testing.T) {
	m := NewTaskManager()
	tx := taskQueueLimitStore(t).DirectTxn()
	waiter := NewTask(1, 0, 1000, 1)
	waiter.PushFrame(types.ActivationFrame{Programmer: 0})
	waiter.SetState(task.TaskRunning)
	m.RegisterTask(waiter)
	open := func(when string, want bool) {
		t.Helper()
		if got := m.withBackgroundQueueSlot(tx, 0, func() {}); got != want {
			t.Errorf("%s: slot free = %v, want %v", when, got, want)
		}
	}
	waiter.YieldToCommit()
	open("yielded to commit", true)
	waiter.SetState(task.TaskRunning)
	waiter.SuspendExec(task.ThreadWaitLabel, nil)
	open("waiting for a thread", true)
	waiter.CompleteExec(types.NewInt(0))
	open("thread finished", false)
	waiter.SetState(task.TaskRunning)
	waiter.SuspendSeconds(0)
	open("suspend(0)", false)
	waiter.SetState(task.TaskRunning)
	waiter.SuspendIndefinite()
	open("suspend()", false)
}
