package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// These tests cover commit at yin(): a yin() on a command task's root VM after
// at least yinCommitTicks (10000) ticks in the current slice yields for 0
// seconds even though the tick and second budgets are far from yin()'s
// thresholds. Loops of 10000 iterations pass that; 300 do not.

func newYinCommitStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetName("Root")
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard)
	for _, name := range []string{"read_value", "write_value", "yield_order", "after_yin"} {
		root.SetProperty(name, dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	}
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("store.Add failed: %v", err)
	}
	return store
}

func newYinCommitRuntime(t *testing.T, store *dbstore.Store, descriptors ...builtins.Descriptor) *Runtime {
	t.Helper()
	return newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptors...)
}

// runYinTaskToCompletion runs the task's first slice, then drives the queue
// until it completes, and returns the first slice's end state.
func runYinTaskToCompletion(t *testing.T, s *Runtime, queued *Task) task.TaskState {
	t.Helper()
	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	firstSlice := queued.GetState()
	deadline := time.Now().Add(2 * time.Second)
	for queued.GetState() != task.TaskCompleted && time.Now().Before(deadline) {
		s.ProcessReadyTasks()
	}
	if state := queued.GetState(); state != task.TaskCompleted {
		t.Fatalf("task state = %v, want completed (result %+v)", state, queued.Result)
	}
	return firstSlice
}

// yinOrderProgram burns iterations of a loop, then calls yin() with no
// arguments, far from its 2000-tick and 2-second thresholds, so only commit at
// yin can make it yield.
func yinOrderProgram(iterations int) string {
	return fmt.Sprintf(`
#0.yield_order = {"main-before"};
fork (0)
  #0.yield_order = listappend(#0.yield_order, "fork");
endfork
for i in [1..%d]
endfor
yin();
#0.yield_order = listappend(#0.yield_order, "main-after");
return #0.yield_order;
`, iterations)
}

func runYinOrder(t *testing.T, iterations int, taskID int64, kind task.TaskKind) (string, task.TaskState) {
	t.Helper()
	store := newYinCommitStore(t)
	s := newYinCommitRuntime(t, store)
	defer s.Stop()
	owner := types.ObjID(7800 + taskID%100)
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(taskID, owner, compileTestProgram(t, s.registry, yinOrderProgram(iterations)), ticks, seconds)
	queued.Kind = kind
	makeTestWizard(queued.Context, store)
	defer removeTasksForOwner(s, owner)
	firstSlice := runYinTaskToCompletion(t, s, queued)
	return queued.Result.Val.String(), firstSlice
}

func TestInputHandoffFollowsImmediateYields(t *testing.T) {
	for _, tc := range []struct {
		name, first    string
		wait, injected bool
	}{
		{"budget", "yin();", true, false},
		{"injected input", "yin();", false, true},
		{"explicit yield", "suspend(0);", true, false},
		{"timer", "yin(1);", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newYinCommitStore(t)
			s := newYinCommitRuntime(t, store)
			defer s.Stop()
			prog := compileTestProgram(t, s.registry, tc.first+`
#0.after_yin = 1;
suspend(0);
for i in [1..10000]
endfor
yin();
#0.after_yin = 2;
suspend(1);
`)
			command := NewTaskFull(3209, 0, prog, 1000, 10)
			command.FromCommand = true
			makeTestWizard(command.Context, store)
			handoff := command.TrackInputHandoff()
			command.SetState(task.TaskQueued)
			s.taskManager.registerForeground(command)
			if tc.injected {
				defer command.NewInputReceipt()()
			}
			scope, err := s.enterInput(0, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.runTaskAdmitted(command, scope, true); err != nil {
				t.Fatal(err)
			}
			check := func(wait bool) {
				t.Helper()
				select {
				case <-handoff:
					if wait {
						t.Fatal("released worker during immediate yield")
					}
				default:
					if !wait {
						t.Fatalf("worker blocked in state %v", command.GetState())
					}
				}
			}
			check(tc.wait)
			if !tc.wait {
				return
			}
			s.ProcessReadyTasks()
			check(true)
			s.ProcessReadyTasks()
			check(false)
			if got, ec := store.DirectTxn().PropertyValue(0, "after_yin"); ec != types.E_NONE || got.Int() != 2 {
				t.Fatalf("after_yin = %v (%v), want 2", got, ec)
			}
		})
	}
}

func TestYinDoesNotReleaseForkAfterThreshold(t *testing.T) {
	got, firstSlice := runYinOrder(t, 10000, 3201, task.TaskInput)
	if firstSlice != task.TaskCompleted {
		t.Fatalf("first slice ended in %v before a real suspension", firstSlice)
	}
	if want := `{"main-before", "main-after"}`; got != want {
		t.Fatalf("order = %s, want %s (fork waits for the parent)", got, want)
	}
}

func TestYinCommitDoesNotYieldBelowThreshold(t *testing.T) {
	got, firstSlice := runYinOrder(t, 300, 3202, task.TaskInput)
	if firstSlice != task.TaskCompleted {
		t.Fatalf("first slice ended in %v; want the task to complete without yielding", firstSlice)
	}
	if want := `{"main-before", "main-after"}`; got != want {
		t.Fatalf("order = %s, want %s (no yield)", got, want)
	}
}

// A forked task never commits at yin: the database's background jobs (cron
// workers, power follow-ups) write the same few hot properties and, split
// into many slices, overlap and keep losing to each other.
func TestYinCommitForkedTaskDoesNotYield(t *testing.T) {
	got, firstSlice := runYinOrder(t, 10000, 3204, task.TaskForked)
	if firstSlice != task.TaskCompleted {
		t.Fatalf("first slice ended in %v; want the forked task to complete without yielding", firstSlice)
	}
	if want := `{"main-before", "main-after"}`; got != want {
		t.Fatalf("order = %s, want %s (no yield)", got, want)
	}
}

// A builtin-started verb runs on a nested VM, where a suspend is not honored,
// so yin() there must not yield: the rest of the nested verb runs and the task
// finishes in one slice.
func TestYinCommitDoesNotYieldInNestedVM(t *testing.T) {
	store := newYinCommitStore(t)
	nested := dbstore.NewVerb([]string{"nested"}, 0, dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"for i in [1..10000]", "endfor", "yin();", `#0.after_yin = "ran";`, "return 1;"})
	if _, ec := store.AddVerb(0, nested); ec != types.E_NONE {
		t.Fatalf("AddVerb nested: %v", ec)
	}
	var callNested builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
		return ctx.Session.CallVerb(0, "nested", nil, ctx)
	}
	s := newYinCommitRuntime(t, store, testBuiltinSlot("call_nested", 0, 0, []int64{}, &callNested))
	defer s.Stop()

	owner := types.ObjID(7804)
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3203, owner, compileTestProgram(t, s.registry, `
for i in [1..10000]
endfor
r = call_nested();
return {r, #0.after_yin};
`), ticks, seconds)
	makeTestWizard(queued.Context, store)
	defer removeTasksForOwner(s, owner)
	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if state := queued.GetState(); state != task.TaskCompleted {
		t.Fatalf("task state after one slice = %v, want completed", state)
	}
	if got, want := queued.Result.Val.String(), `{1, "ran"}`; got != want {
		t.Fatalf("result = %s (flow %v err %v), want %s", got, queued.Result.Flow, queued.Result.Error, want)
	}
}

// The yield commits the slice: its write is visible to another transaction
// while the yielder is still queued.
func TestYinCommitPublishesWritesBeforeResume(t *testing.T) {
	store := newYinCommitStore(t)
	s := newYinCommitRuntime(t, store)
	defer s.Stop()

	owner := types.ObjID(7805)
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3205, owner, compileTestProgram(t, s.registry, `
#0.write_value = 42;
for i in [1..10000]
endfor
yin();
#0.write_value = 43;
return 1;
`), ticks, seconds)
	makeTestWizard(queued.Context, store)
	defer removeTasksForOwner(s, owner)
	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if state := queued.GetState(); state == task.TaskCompleted {
		t.Fatal("task completed in its first slice; want it queued at the yin")
	}
	if got, ec := store.DirectTxn().PropertyValue(0, "write_value"); ec != types.E_NONE || got.Int() != 42 {
		t.Fatalf("write_value while yielder queued = %v (%v), want 42", got, ec)
	}
}

// A conflict after the yin re-runs the slice that began at the yin, not the
// task: the counting builtin before the yin runs once.
func TestYinCommitConflictRerunsFromTheYin(t *testing.T) {
	store := newYinCommitStore(t)
	bump, _ := bumpReadValueLiveOnce(t, store)
	countCalls := 0
	var count builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
		countCalls++
		return types.Ok(types.NewInt(0))
	}
	s := newYinCommitRuntime(t, store, bump, testBuiltinSlot("count_before_yin", 0, 0, []int64{}, &count))
	defer s.Stop()

	owner := types.ObjID(7806)
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3206, owner, compileTestProgram(t, s.registry, `
count_before_yin();
for i in [1..10000]
endfor
yin();
before = #0.read_value;
bump_read_value_live_once();
#0.write_value = before + 10;
return before;
`), ticks, seconds)
	makeTestWizard(queued.Context, store)
	defer removeTasksForOwner(s, owner)
	runYinTaskToCompletion(t, s, queued)

	if store.CommitRetries() == 0 {
		t.Fatal("no commit retry; the test did not produce a conflict after the yin")
	}
	if countCalls != 1 {
		t.Fatalf("builtin before the yin ran %d times, want 1", countCalls)
	}
	if got := queued.Result.Val; got.Type() != types.TYPE_INT || got.Int() != 1 {
		t.Fatalf("result = %v, want 1 from the re-run", got)
	}
	if written, ec := store.DirectTxn().PropertyValue(0, "write_value"); ec != types.E_NONE || written.Int() != 11 {
		t.Fatalf("write_value = %v (%v), want 11", written, ec)
	}
}

// A commit at yin() is not a MOO suspension: Toast's yin() returns at once
// there and the task runs on. So the worker that ran the slice before the yin
// runs the slice after it, and ready work queued meanwhile does not run in
// between: with one worker, a task queued during the command's second slice
// runs only after the command returns. Requeued at each commit, the command
// waited behind such work for a worker every time, and a command with
// hundreds of commits (Mongoose's look in a crowded room) took seconds to
// finish on a busy server.
func TestYinCommitKeepsItsWorker(t *testing.T) {
	if got := runYinCommitAroundQueuedTask(t, true); got != 0 {
		t.Fatalf("command returned %d; want 0: the task queued during its second slice ran before its third", got)
	}
}

// A background task's commit yields still requeue it: kept running, a yin()
// loop commits far more often, and each commit that changes property slots
// fails every concurrent commit that used the property memo.
func TestYinCommitRequeuesBackgroundTask(t *testing.T) {
	if got := runYinCommitAroundQueuedTask(t, false); got != 1 {
		t.Fatalf("task returned %d; want 1: the task queued during its second slice runs before its third", got)
	}
}

// runYinCommitAroundQueuedTask runs a task that commits at two yin()s with one
// worker, queuing another task during its second slice, and returns what the
// other task's write looked like to the third slice. The other task is queued
// after the loop, a few ticks before the yin: a slice that has used its
// admission quantum lends its permit to waiting work at the next 1024-tick
// checkpoint, so queued before the loop, the other task ran during the second
// slice whenever that took 10 ms.
func runYinCommitAroundQueuedTask(t *testing.T, fromCommand bool) int64 {
	t.Helper()
	store := newYinCommitStore(t)
	var s *Runtime
	var other *Task
	var queueOther builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
		s.QueueTask(other)
		s.DispatchReady() // puts other in line for the permit this slice holds
		return types.Ok(types.NewInt(0))
	}
	s = newYinCommitRuntime(t, store, testBuiltinSlot("queue_other", 0, 0, []int64{}, &queueOther))
	defer s.Stop()

	owner, otherOwner := types.ObjID(7807), types.ObjID(7808)
	ticks, seconds := foregroundTaskLimits(nil)
	command := NewTaskFull(3207, owner, compileTestProgram(t, s.registry, `
for i in [1..10000]
endfor
yin();
for i in [1..10000]
endfor
queue_other();
yin();
return #0.write_value;
`), ticks, seconds)
	command.FromCommand = fromCommand
	makeTestWizard(command.Context, store)
	other = NewTaskFull(3208, otherOwner, compileTestProgram(t, s.registry, `#0.write_value = 1;`), ticks, seconds)
	makeTestWizard(other.Context, store)
	defer removeTasksForOwner(s, owner)
	defer removeTasksForOwner(s, otherOwner)

	if err := s.runTask(command); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if state := command.GetState(); state == task.TaskCompleted {
		t.Fatal("first slice completed; want it to end at the first yin")
	}
	for deadline := time.Now().Add(5 * time.Second); command.GetState() != task.TaskCompleted || other.GetState() != task.TaskCompleted; {
		if time.Now().After(deadline) {
			t.Fatalf("command %v, other %v; want both completed", command.GetState(), other.GetState())
		}
		if s.DispatchReady() == 0 {
			select {
			case <-s.ScheduleChanged():
			case <-time.After(time.Millisecond):
			}
		}
	}
	got := command.Result.Val
	if got.Type() != types.TYPE_INT {
		t.Fatalf("task returned %v; want an integer", got)
	}
	return got.Int()
}
