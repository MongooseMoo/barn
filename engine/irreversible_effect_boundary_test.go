package engine

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// The irreversible-effect boundary: a task whose reads went stale before its
// first irreversible builtin is re-run from the top instead of performing the
// effect and then losing its commit as an uncatchable E_INVARG. This is the
// shape of the Mongoose login task that died at its read() after
// set_connection_option when a concurrent writer moved a property it had read.

func newBoundaryTestStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetName("Root")
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard)
	root.SetProperty("read_value", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	root.SetProperty("write_value", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("store.Add failed: %v", err)
	}
	if err := store.Add(dbstore.NewObject(1, 0)); err != nil {
		t.Fatalf("store.Add failed: %v", err)
	}
	return store
}

// newCoarseBoundaryTestStore adds #9, which the coarse renumber(#9) moves to #2.
func newCoarseBoundaryTestStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := newBoundaryTestStore(t)
	if err := store.Add(dbstore.NewObject(9, 0)); err != nil {
		t.Fatalf("store.Add failed: %v", err)
	}
	return store
}

// bumpReadValueLiveOnce describes a builtin standing in for a concurrent
// writer: the first call moves #0.read_value in the live store (bypassing the
// task's transaction, like another task's commit landing between this task's
// snapshot and its irreversible effect); later calls do nothing.
func bumpReadValueLiveOnce(t *testing.T, store *dbstore.Store) (builtins.Descriptor, *int) {
	t.Helper()
	calls := 0
	var callback builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
		calls++
		if calls > 1 {
			return types.Ok(types.NewInt(0))
		}
		value, errCode := store.DirectTxn().PropertyValue(0, "read_value")
		if errCode != types.E_NONE {
			return types.Err(errCode)
		}
		if errCode := store.DirectTxn().SetPropertyValue(0, "read_value", types.NewInt(value.Int()+1)); errCode != types.E_NONE {
			return types.Err(errCode)
		}
		return types.Ok(types.NewInt(0))
	}
	return testBuiltinSlot("bump_read_value_live_once", 0, 0, []int64{}, &callback), &calls
}

func assertCommitGateReleased(t *testing.T, store *dbstore.Store) {
	t.Helper()
	acquired := make(chan struct{})
	go func() {
		grant, _ := store.AcquireExclusive(context.Background())
		grant.Release()
		close(acquired)
	}()
	select {
	case <-acquired:
	case <-time.After(5 * time.Second):
		t.Fatal("commit gate still held after the task finished its slice")
	}
}

func TestTaskCanceledAtIrreversibleBoundaryDoesNotRetry(t *testing.T) {
	store := newCoarseBoundaryTestStore(t)
	var cancelAtBoundary builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		before := ctx.BeforeIrreversibleEffect
		ctx.BeforeIrreversibleEffect = func(builtin string) bool {
			ctx.Task.Kill()
			return before(builtin)
		}
		return types.Ok(types.NewInt(0))
	}
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("cancel_at_boundary", 0, 0, nil, &cancelAtBoundary))
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3105, 0, compileTestProgram(t, rt.registry, `
#0.write_value = 42;
cancel_at_boundary();
renumber(#9);
`), ticks, seconds)
	held, err := store.AcquireExclusive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	if err := rt.runTask(queued); err != nil || queued.GetState() != task.TaskKilled {
		t.Fatalf("task state = %v, error = %v, want killed without a Go error", queued.GetState(), err)
	}
	if retries := store.CommitRetries(); retries != 0 {
		t.Fatalf("canceled boundary counted %d retries", retries)
	}
	assertCanceledBoundaryUnpublished(t, store)
}

func TestStandaloneHookCanceledAtIrreversibleBoundary(t *testing.T) {
	store := newCoarseBoundaryTestStore(t)
	var rt *Runtime
	var createdForks []int64
	var cancelAtBoundary builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		createdForks = slices.Clone(ctx.Task.CreatedForks)
		before := ctx.BeforeIrreversibleEffect
		ctx.BeforeIrreversibleEffect = func(builtin string) bool {
			rt.cancel() // Runtime.Stop begins by canceling this context.
			return before(builtin)
		}
		return types.Ok(types.NewInt(0))
	}
	rt = newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("cancel_at_boundary", 0, 0, nil, &cancelAtBoundary))
	admissionVerb(t, store, "canceling_hook", `
#0.write_value = 42;
fork (60)
  return 0;
endfork
cancel_at_boundary();
renumber(#9);
`)
	held, err := store.AcquireExclusive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	done := make(chan types.Result, 1)
	go func() { done <- rt.CallVerbWithArgstr(0, "canceling_hook", nil, 0, "") }()
	select {
	case result := <-done:
		if result.Error != types.E_INTRPT {
			t.Fatalf("hook result = %+v, want E_INTRPT", result)
		}
	case <-time.After(3 * time.Second):
		held.Release()
		<-done
		t.Fatal("canceled hook still waited on another owner's gate")
	}
	if len(createdForks) != 1 || rt.GetTask(createdForks[0]) != nil {
		t.Fatalf("canceled hook did not discard its staged fork: %v", createdForks)
	}
	assertCanceledBoundaryUnpublished(t, store)
}

func assertCanceledBoundaryUnpublished(t *testing.T, store *dbstore.Store) {
	t.Helper()
	if got, code := store.DirectTxn().PropertyValue(0, "write_value"); code != types.E_NONE || got.Int() != 0 {
		t.Fatalf("canceled boundary published write_value = %v (%v)", got, code)
	}
	if store.DirectTxn().Valid(2) {
		t.Fatal("canceled boundary performed its irreversible effect")
	}
}

func TestStandaloneHookHoldsCommitGateAfterCoarseBuiltin(t *testing.T) {
	for _, entry := range []string{"CallVerb", "CallVerbWithArgstr"} {
		t.Run(entry, func(t *testing.T) {
			store := newCoarseBoundaryTestStore(t)
			var hookOwnsGate, snapshotSawMove, snapshotMustValidate bool
			observe := builtins.BuiltinFunc(func(ctx *builtins.Execution, _ []types.Value) types.Result {
				hookOwnsGate = ctx.StoreTxn.IsCommitGateExempt()
				snapshot := store.BeginSnapshot(0)
				defer snapshot.Release()
				snapshotSawMove = snapshot.Valid(2)
				snapshotMustValidate = snapshot.HasWrites()
				return types.Ok(types.NewInt(0))
			})
			rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("observe_coarse_hook", 0, 0, nil, &observe))
			defer rt.Stop()
			admissionVerb(t, store, "coarse_hook", `
renumber(#9);
observe_coarse_hook();
#0.write_value = 42;
return #0.write_value;
`)

			var result types.Result
			if entry == "CallVerb" {
				result = rt.CallVerb(0, "coarse_hook", nil, 0)
			} else {
				result = rt.CallVerbWithArgstr(0, "coarse_hook", nil, 0, "probe")
			}
			if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_INT || result.Val.Int() != 42 {
				t.Fatalf("hook result = %+v, want return 42", result)
			}
			if !snapshotSawMove || !hookOwnsGate || !snapshotMustValidate {
				t.Fatalf("snapshot saw the renumbered object = %v, hook owns gate = %v, snapshot must validate = %v, want all true",
					snapshotSawMove, hookOwnsGate, snapshotMustValidate)
			}
			value, errCode := store.DirectTxn().PropertyValue(0, "write_value")
			if errCode != types.E_NONE || value.Int() != 42 {
				t.Fatalf("published write_value = %v (%v), want 42", value, errCode)
			}
			assertCommitGateReleased(t, store)
		})
	}
}

func TestRunTaskRetriesStaleReadsBeforeFirstIrreversibleEffect(t *testing.T) {
	store := newBoundaryTestStore(t)
	descriptor, _ := bumpReadValueLiveOnce(t, store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptor)
	defer s.Stop()

	var logs bytes.Buffer
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3101, 0, compileTestProgram(t, s.registry, `
before = #0.read_value;
bump_read_value_live_once();
verb_cache_stats();
server_log("irreversible-once");
#0.write_value = before + 10;
return before;
`), ticks, seconds)
	queued.Context.Log = slog.New(slog.NewTextHandler(&logs, nil))
	makeTestWizard(queued.Context, store)

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if queued.Result.Flow != types.FlowReturn || queued.Result.Val.Int() != 1 {
		t.Fatalf("result = flow %v val %v, want return of the re-read value 1", queued.Result.Flow, queued.Result.Val)
	}
	if got := strings.Count(logs.String(), "irreversible-once"); got != 1 {
		t.Fatalf("server_log executions = %d, want exactly 1 (none on the aborted attempt)", got)
	}
	if got := store.CommitRetries(); got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
	if got := store.CommitEscalations(); got == 0 {
		t.Fatal("commit escalations = 0, want the boundary to have taken the gate")
	}
	written, errCode := store.DirectTxn().PropertyValue(0, "write_value")
	if errCode != types.E_NONE || written.Int() != 11 {
		t.Fatalf("write_value = %v (%v), want 11 committed from the re-run", written, errCode)
	}
	assertCommitGateReleased(t, store)
}

// A slice that takes the exclusive gate at its irreversible-effect boundary
// records the hold under its task verb, timed until the gate is released.
func TestRunTaskRecordsExclusiveGateHoldByVerb(t *testing.T) {
	store := newBoundaryTestStore(t)
	const held = 30 * time.Millisecond
	var sleep builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
		time.Sleep(held)
		return types.Ok(types.NewInt(0))
	}
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, testBuiltinSlot("hold_gate_sleep", 0, 0, []int64{}, &sleep))
	defer s.Stop()
	// The irreversible builtin is called from a nested verb, so the hold's
	// cause (#0:caller) differs from the task's root verb (#7:hold).
	if _, e := store.AddVerb(0, dbstore.NewVerb([]string{"caller"}, 0, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "none"}, []string{`verb_cache_stats();`, "hold_gate_sleep();"})); e != types.E_NONE {
		t.Fatalf("AddVerb: %v", e)
	}
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3103, 0, compileTestProgram(t, s.registry, `
#0:caller();
#0.write_value = 1;
`), ticks, seconds)
	queued.Context.Log = slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	queued.This, queued.VerbName = 7, "hold"
	makeTestWizard(queued.Context, store)
	if holds := s.GateHolds(); len(holds) != 0 {
		t.Fatalf("holds before the task = %+v", holds)
	}
	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	holds := s.GateHolds()
	if len(holds) != 1 || holds[0].This != 7 || holds[0].Verb != "hold" || holds[0].Cause != "#0:caller" ||
		holds[0].Count != 1 || holds[0].Total < held || holds[0].Max != holds[0].Total {
		t.Fatalf("holds = %+v, want one #7:hold hold by #0:caller of at least %s", holds, held)
	}
	// Without tracking nothing more: no builtin, ticks or queue.
	if holds[0].Builtin != "" || holds[0].Tracked != 0 || holds[0].Ticks != 0 {
		t.Fatalf("hold builtin %q tracked %d ticks %d, want no tracked detail",
			holds[0].Builtin, holds[0].Tracked, holds[0].Ticks)
	}
	assertCommitGateReleased(t, store)
	s.ResetGateHolds()
	if holds := s.GateHolds(); len(holds) != 0 {
		t.Fatalf("holds after reset = %+v", holds)
	}

	// With tracking on, the hold also names the builtin that opened the
	// boundary and counts the ticks run under the gate from it to the commit
	// (the sleep call and the property write at least) and the empty queue it
	// found.
	store.SetConflictCensusTracking(true)
	tracked := NewTaskFull(3104, 0, compileTestProgram(t, s.registry, `
#0:caller();
#0.write_value = 2;
`), ticks, seconds)
	tracked.Context.Log = slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	tracked.This, tracked.VerbName = 7, "hold"
	makeTestWizard(tracked.Context, store)
	if err := s.runTask(tracked); err != nil {
		t.Fatalf("tracked runTask failed: %v", err)
	}
	holds = s.GateHolds()
	if len(holds) != 1 || holds[0].Builtin != "verb_cache_stats" || holds[0].Tracked != 1 || holds[0].Ticks <= 0 || holds[0].DepthMax != 0 {
		t.Fatalf("tracked holds = %+v, want one verb_cache_stats hold with positive ticks and an empty queue", holds)
	}
	assertCommitGateReleased(t, store)
}

func TestRunTaskSuspendWithDeferredLogRetriesWithoutGate(t *testing.T) {
	store := newBoundaryTestStore(t)
	descriptor, _ := bumpReadValueLiveOnce(t, store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptor)
	defer s.Stop()

	var logs bytes.Buffer
	ticks, seconds := foregroundTaskLimits(nil)
	owner := types.ObjID(7711)
	queued := NewTaskFull(3102, owner, compileTestProgram(t, s.registry, `
before = #0.read_value;
bump_read_value_live_once();
server_log("irreversible-once");
#0.write_value = before + 10;
suspend(0);
return before;
`), ticks, seconds)
	queued.Context.Log = slog.New(slog.NewTextHandler(&logs, nil))
	makeTestWizard(queued.Context, store)
	defer removeTasksForOwner(s, owner)

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if queued.Result.Flow != types.FlowSuspend {
		t.Fatalf("result = flow %v err %v, want the slice to end in a suspend, not an exception", queued.Result.Flow, queued.Result.Error)
	}
	if got := strings.Count(logs.String(), "irreversible-once"); got != 1 {
		t.Fatalf("server_log executions = %d, want exactly 1", got)
	}
	if got := store.CommitRetries(); got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
	written, errCode := store.DirectTxn().PropertyValue(0, "write_value")
	if errCode != types.E_NONE || written.Int() != 11 {
		t.Fatalf("write_value = %v (%v), want 11 committed at the suspend", written, errCode)
	}
	if got := store.CommitEscalations(); got != 0 {
		t.Fatalf("deferred log escalated %d times", got)
	}
	assertCommitGateReleased(t, store)
}

func TestRunTaskIrreversibleEffectWithFreshReadsRunsOnce(t *testing.T) {
	store := newBoundaryTestStore(t)
	s := newRuntimeWithWorkerCount(store, config.Options{}, 1)
	defer s.Stop()

	var logs bytes.Buffer
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3103, 0, compileTestProgram(t, s.registry, `
before = #0.read_value;
server_log("irreversible-once");
#0.write_value = before + 10;
return before;
`), ticks, seconds)
	queued.Context.Log = slog.New(slog.NewTextHandler(&logs, nil))
	makeTestWizard(queued.Context, store)

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if queued.Result.Flow != types.FlowReturn || queued.Result.Val.Int() != 0 {
		t.Fatalf("result = flow %v val %v, want return 0", queued.Result.Flow, queued.Result.Val)
	}
	if got := strings.Count(logs.String(), "irreversible-once"); got != 1 {
		t.Fatalf("server_log executions = %d, want 1", got)
	}
	if got := store.CommitRetries(); got != 0 {
		t.Fatalf("commit retries = %d, want 0", got)
	}
	assertCommitGateReleased(t, store)
}

// A coarse builtin mutates the live store directly, which a whole-task re-run
// could not undo either, so it crosses the same boundary before touching
// anything: stale reads are answered by re-running, the object is renumbered
// once, and no E_INVARG reaches the task.
func TestRunTaskRetriesStaleReadsBeforeFirstCoarseBuiltin(t *testing.T) {
	store := newCoarseBoundaryTestStore(t)
	descriptor, _ := bumpReadValueLiveOnce(t, store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptor)
	defer s.Stop()

	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3104, 0, compileTestProgram(t, s.registry, `
before = #0.read_value;
bump_read_value_live_once();
renumber(#9);
#0.write_value = before + 10;
return {before, valid(#2)};
`), ticks, seconds)
	makeTestWizard(queued.Context, store)

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if queued.Result.Flow != types.FlowReturn || queued.Result.Val.String() != `{1, 1}` {
		t.Fatalf("result = flow %v val %v err %v, want return {1, 1} (re-read value; object moved)", queued.Result.Flow, queued.Result.Val, queued.Result.Error)
	}
	if got := store.CommitRetries(); got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
	if got := store.CommitEscalations(); got == 0 {
		t.Fatal("commit escalations = 0, want the boundary to have taken the gate")
	}
	written, errCode := store.DirectTxn().PropertyValue(0, "write_value")
	if errCode != types.E_NONE || written.Int() != 11 {
		t.Fatalf("write_value = %v (%v), want 11 committed from the re-run", written, errCode)
	}
	assertCommitGateReleased(t, store)
}

// The boundary also stops an attempt from inside a nested verb-call VM (a
// create() running :initialize here): the nested VM's result goes back to the
// builtin that ran it, so the stop is carried by the context flag and the
// outer VM unwinds at its next builtin boundary. The effect runs exactly once.
func TestRunTaskRetriesStaleReadsAtIrreversibleEffectInsideNestedVM(t *testing.T) {
	store := newBoundaryTestStore(t)
	initialize := dbstore.NewVerb([]string{"initialize"}, 0, dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"verb_cache_stats();", `server_log("nested-once");`, "return 1;"})
	if _, ec := store.AddVerb(0, initialize); ec != types.E_NONE {
		t.Fatalf("AddVerb initialize: %v", ec)
	}
	descriptor, _ := bumpReadValueLiveOnce(t, store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptor)
	defer s.Stop()

	var logs bytes.Buffer
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3105, 0, compileTestProgram(t, s.registry, `
before = #0.read_value;
bump_read_value_live_once();
c = create(#0);
#0.write_value = before + 10;
return {before, valid(c)};
`), ticks, seconds)
	queued.Context.Log = slog.New(slog.NewTextHandler(&logs, nil))
	makeTestWizard(queued.Context, store)

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if queued.Result.Flow != types.FlowReturn || queued.Result.Val.String() != "{1, 1}" {
		t.Fatalf("result = flow %v val %v err %v, want return {1, 1}", queued.Result.Flow, queued.Result.Val, queued.Result.Error)
	}
	if got := strings.Count(logs.String(), "nested-once"); got != 1 {
		t.Fatalf("server_log executions = %d, want exactly 1 (none on the aborted attempt)", got)
	}
	if got := store.CommitRetries(); got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
	written, errCode := store.DirectTxn().PropertyValue(0, "write_value")
	if errCode != types.E_NONE || written.Int() != 11 {
		t.Fatalf("write_value = %v (%v), want 11 committed from the re-run", written, errCode)
	}
	assertCommitGateReleased(t, store)
}

// kill_task is only irreversible when it kills. LambdaCore's
// $code_utils:task_valid probes task existence as $no_one via
// `kill_task(id) ! ANY`, which can only be refused: E_INVARG or E_PERM. A refused
// kill has no effect, so it must leave the attempt retryable instead of taking
// the exclusive commit gate for the rest of the slice.
func TestRefusedKillTaskKeepsAttemptRetryable(t *testing.T) {
	store := newBoundaryTestStore(t)
	descriptor, _ := bumpReadValueLiveOnce(t, store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptor)
	defer s.Stop()

	ticks, seconds := foregroundTaskLimits(nil)
	other := NewTaskFull(4201, 77, compileTestProgram(t, s.registry, "return 0;"), ticks, seconds)
	other.SetState(task.TaskSuspended)
	s.taskManager.RegisterTask(other)
	defer s.taskManager.RemoveTaskIf(other.ID, other)

	queued := NewTaskFull(4202, 5, compileTestProgram(t, s.registry, `
before = #0.read_value;
bump_read_value_live_once();
missing = `+"`kill_task(999999) ! ANY'"+`;
foreign = `+"`kill_task(4201) ! ANY'"+`;
#0.write_value = before + 10;
return {before, missing, foreign};
`), ticks, seconds)
	queued.Context.Programmer = 5

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if got := queued.Result.Val.String(); queued.Result.Flow != types.FlowReturn || got != "{1, E_INVARG, E_PERM}" {
		t.Fatalf("result = flow %v val %s, want {1, E_INVARG, E_PERM} from the re-run attempt", queued.Result.Flow, got)
	}
	if got := store.CommitRetries(); got != 1 {
		t.Fatalf("commit retries = %d, want 1 (the stale attempt re-ran optimistically)", got)
	}
	if got := store.CommitEscalations(); got != 0 {
		t.Fatalf("commit escalations = %d, want 0: a refused kill_task has no effect to protect", got)
	}
	if other.GetState() == task.TaskKilled {
		t.Fatal("refused kill_task killed the other owner's task")
	}
}

// A kill stages the victim's row in the killer's transaction, so it takes no
// gate: a lost commit re-runs the killer like any other write.
func TestKillTaskTakesNoGate(t *testing.T) {
	store := newBoundaryTestStore(t)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1)
	defer s.Stop()

	ticks, seconds := foregroundTaskLimits(nil)
	victim := NewTaskFull(4301, 5, compileTestProgram(t, s.registry, "return 0;"), ticks, seconds)
	victim.SetState(task.TaskSuspended)
	s.taskManager.RegisterTask(victim)
	defer s.taskManager.RemoveTaskIf(victim.ID, victim)

	killer := NewTaskFull(4302, 5, compileTestProgram(t, s.registry, "return kill_task(4301);"), ticks, seconds)
	killer.Context.Programmer = 5
	if err := s.runTask(killer); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	if killer.Result.Flow != types.FlowReturn || killer.Result.Val.Int() != 0 {
		t.Fatalf("kill_task result = flow %v val %v", killer.Result.Flow, killer.Result.Val)
	}
	if victim.GetState() != task.TaskKilled {
		t.Fatalf("victim state = %v, want killed", victim.GetState())
	}
	if got := store.CommitEscalations(); got != 0 {
		t.Fatalf("commit escalations = %d, want 0: a kill takes no gate", got)
	}
}

func TestRejectedSystemEffectsKeepSliceRetryable(t *testing.T) {
	for _, tc := range []struct {
		call      string
		wizard    bool
		recording bool
		want      string
	}{
		{call: `server_log("refused log")`, want: "E_PERM"},
		{call: `shutdown()`, want: "E_PERM"},
		{call: `coverage_start()`, want: "E_PERM"},
		{call: `coverage_stop()`, want: "E_PERM"},
		{call: `coverage_start()`, wizard: true, recording: true, want: "E_INVARG"},
		{call: `coverage_stop()`, wizard: true, want: "E_INVARG"},
	} {
		t.Run(tc.call+"/"+tc.want, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			bump, calls := bumpReadValueLiveOnce(t, store)
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, bump)
			defer rt.Stop()

			const taskID = 4203
			ticks, seconds := foregroundTaskLimits(nil)
			code := "before = #0.read_value; bump_read_value_live_once(); denied = `" + tc.call + " ! ANY'; #0.write_value = before + 10; return {before, denied};"
			probe := NewTaskFull(taskID, 0, compileTestProgram(t, rt.registry, code), ticks, seconds)
			if !tc.wizard {
				probe.Context.Programmer = 5 // #0, the task owner, is a wizard in this store
			}
			if tc.recording {
				if _, ec := rt.Session().Coverage().Start(taskID); ec != types.E_NONE {
					t.Fatalf("fixture coverage_start: %v", ec)
				}
			}
			if err := rt.runTask(probe); err != nil {
				t.Fatalf("run task: %v", err)
			}
			if got, want := probe.Result.Val.String(), "{1, "+tc.want+"}"; probe.Result.Flow != types.FlowReturn || got != want {
				t.Fatalf("task returned %v, want %s", probe.Result, want)
			}
			if retries, escalations := store.CommitRetries(), store.CommitEscalations(); *calls != 2 || retries != 1 || escalations != 0 {
				t.Errorf("attempts = %d, retries = %d, escalations = %d; want 2, 1, 0", *calls, retries, escalations)
			}
		})
	}
}
