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

// wastedWorkTicksLimit is far above escalateAfterWastedTicks so the long
// attempt below is never stopped by its own tick budget.
const wastedWorkTicksLimit = 10_000_000

// wastedWorkBody spins loops iterations, reads #0.v, calls conflict(), and
// writes #0.v.
func wastedWorkBody(loops int) string {
	return fmt.Sprintf(`
for i in [1..%d]
endfor
before = #0.v;
conflict();
#0.v = before + 1;
`, loops)
}

// wastedWorkFixture is a runtime whose conflict() builtin moves #0.v in the
// live store (a concurrent writer's commit landing after the read) whenever
// bump reports true for that call, so the attempt loses its commit. used holds
// the ticks each conflict() call saw used by its attempt.
type wastedWorkFixture struct {
	s     *Runtime
	store *dbstore.Store
	used  []int64
}

func newWastedWorkFixture(t *testing.T, bump func(call int, ctx *builtins.Execution) bool) *wastedWorkFixture {
	t.Helper()
	return newWastedWorkFixtureWithWorkers(t, 1, bump)
}

func newWastedWorkFixtureWithWorkers(t *testing.T, workers int, bump func(call int, ctx *builtins.Execution) bool) *wastedWorkFixture {
	t.Helper()
	f := &wastedWorkFixture{store: newConflictTestStore(t)}
	// $server_options is #0 itself: forked tasks get bg_ticks, which must cover
	// the long attempt.
	for name, value := range map[string]types.Value{
		"server_options": types.NewObj(0),
		"bg_ticks":       types.NewInt(wastedWorkTicksLimit),
		"bg_seconds":     types.NewInt(120),
	} {
		if code := f.store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(value, 0, dbstore.PropRead, false, true)); code != types.E_NONE {
			t.Fatalf("DefineProperty(%s) failed: %s", name, code)
		}
	}
	conflict := builtins.BuiltinFunc(func(ctx *builtins.Execution, _ []types.Value) types.Result {
		f.used = append(f.used, wastedWorkTicksLimit-ctx.TicksRemaining)
		if bump(len(f.used), ctx) {
			if code := f.store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(int64(len(f.used)*10))); code != types.E_NONE {
				return types.Err(code)
			}
		}
		return types.Ok(types.NewInt(0))
	})
	f.s = newTestRuntimeWithWorkersAndBuiltins(t, f.store, config.Options{}, workers, testBuiltinSlot("conflict", 0, 0, nil, &conflict))
	t.Cleanup(f.s.Stop)
	// Mirror server boot: the session loads the options its tasks run under.
	f.s.Session().LoadServerOptionsFromStore(f.store)
	if ticks, _ := backgroundTaskLimits(f.s.store); ticks != wastedWorkTicksLimit {
		t.Fatalf("bg_ticks=%d, want %d", ticks, wastedWorkTicksLimit)
	}
	return f
}

// runForked runs a parent that forks the wasted-work body and returns the
// forked child after it finishes; the child's first run is the attempt under
// test.
func (f *wastedWorkFixture) runForked(t *testing.T, loops int) *Task {
	t.Helper()
	owner := types.ObjID(8120)
	ticks, seconds := foregroundTaskLimits(f.s.store)
	parent := NewTaskFull(3120, owner, compileTestProgram(t, f.s.registry, "fork (0)\n"+wastedWorkBody(loops)+"endfork\nreturn 0;\n"), ticks, seconds)
	makeTestWizard(parent.Context, f.store)
	t.Cleanup(func() { removeTasksForOwner(f.s, owner) })
	if err := f.s.runTask(parent); err != nil {
		t.Fatalf("runTask(parent) failed: %v", err)
	}
	child := findForkedChild(f.s, owner)
	if child == nil {
		t.Fatal("fork did not create a child task")
	}
	runUntilTerminal(t, f.s, child)
	if child.GetState() != task.TaskCompleted || child.Result.Flow == types.FlowException {
		t.Fatalf("forked child = state %v flow %v err %v, want completed without exception", child.GetState(), child.Result.Flow, child.Result.Error)
	}
	return child
}

// A forked task's first run that loses once after executing at least
// escalateAfterWastedTicks re-runs holding the exclusive commit gate, so it
// cannot lose again, and the hold is recorded under the wasted-work cause.
func TestForkedRunEscalatesAfterExpensiveLostAttempt(t *testing.T) {
	// Every optimistic attempt is beaten by the writer; only a gate-exempt
	// (escalated) attempt can commit.
	f := newWastedWorkFixture(t, func(_ int, ctx *builtins.Execution) bool {
		return !ctx.StoreTxn.IsCommitGateExempt()
	})
	child := f.runForked(t, 2*escalateAfterWastedTicks)
	if len(f.used) != 2 || f.used[0] < escalateAfterWastedTicks {
		t.Fatalf("conflict() calls=%d ticks used=%v, want 2 calls with the first at >= %d ticks", len(f.used), f.used, escalateAfterWastedTicks)
	}
	if f.store.CommitRetries() != 1 || f.store.CommitEscalations() != 1 {
		t.Fatalf("retries=%d escalations=%d, want 1 and 1", f.store.CommitRetries(), f.store.CommitEscalations())
	}
	if got := readRootV(t, f.store); got != 11 {
		t.Fatalf("#0.v = %d, want 11 (retry read the competing write)", got)
	}
	holds := f.s.GateHolds()
	if len(holds) != 1 || holds[0].This != child.This || holds[0].Verb != child.VerbName || holds[0].Cause != gateCauseWastedWork || holds[0].Count != 1 {
		t.Fatalf("holds=%+v, want one #%d:%s hold with cause %q", holds, child.This, child.VerbName, gateCauseWastedWork)
	}
	assertCommitGateReleased(t, f.store)
}

// A forked task's first run that loses after executing fewer than
// escalateAfterWastedTicks keeps retrying optimistically: its next attempt
// does not take the gate.
func TestForkedRunCheapLostAttemptRetriesOptimistically(t *testing.T) {
	f := newWastedWorkFixture(t, func(call int, _ *builtins.Execution) bool {
		return call == 1
	})
	f.runForked(t, 100)
	if f.store.CommitRetries() != 1 || f.store.CommitEscalations() != 0 {
		t.Fatalf("retries=%d escalations=%d, want 1 and 0", f.store.CommitRetries(), f.store.CommitEscalations())
	}
	if len(f.used) != 2 || f.used[0] >= escalateAfterWastedTicks {
		t.Fatalf("conflict() calls=%d ticks used=%v, want 2 calls with the first under %d ticks", len(f.used), f.used, escalateAfterWastedTicks)
	}
	if got := readRootV(t, f.store); got != 11 {
		t.Fatalf("#0.v = %d, want 11", got)
	}
	if holds := f.s.GateHolds(); len(holds) != 0 {
		t.Fatalf("holds=%+v, want none", holds)
	}
}

// A task the server started itself (#0:server_started resuming after a
// suspend) is neither a fork nor a command. It escalates like a fork: nobody
// waits for it, and optimistic reruns would repeat its whole slice up to
// escalateAfterAttempts times.
func TestServerTaskEscalatesAfterExpensiveLostAttempt(t *testing.T) {
	f := newWastedWorkFixture(t, func(_ int, ctx *builtins.Execution) bool {
		return !ctx.StoreTxn.IsCommitGateExempt()
	})
	queued := NewTaskFull(8122, 0, compileTestProgram(t, f.s.registry, "suspend(0);\n"+wastedWorkBody(2*escalateAfterWastedTicks)+"return before;\n"), wastedWorkTicksLimit, 120)
	queued.This, queued.VerbName = 0, "server_started"
	makeTestWizard(queued.Context, f.store)
	runSQLiteTaskToCompletion(t, f.s, queued)
	if len(f.used) != 2 || f.store.CommitRetries() != 1 || f.store.CommitEscalations() != 1 {
		t.Fatalf("attempts=%d retries=%d escalations=%d, want 2, 1 and 1", len(f.used), f.store.CommitRetries(), f.store.CommitEscalations())
	}
	if queued.Result.Flow != types.FlowReturn || queued.Result.Val.Int() != 10 || readRootV(t, f.store) != 11 {
		t.Fatalf("result=%+v v=%d, want return 10 and v=11", queued.Result, readRootV(t, f.store))
	}
	assertCommitGateReleased(t, f.store)
}

// A player command that loses after executing at least
// escalateAfterWastedTicks retries optimistically: escalating heavy commands
// serialized the server at 16 players.
func TestCommandExpensiveLostAttemptRetriesOptimistically(t *testing.T) {
	f := newWastedWorkFixture(t, func(call int, _ *builtins.Execution) bool {
		return call == 1
	})
	queued := NewTaskFull(8121, 0, compileTestProgram(t, f.s.registry, wastedWorkBody(2*escalateAfterWastedTicks)+"return before;\n"), wastedWorkTicksLimit, 120)
	queued.FromCommand = true
	queued.This, queued.VerbName = 7, "long_job"
	makeTestWizard(queued.Context, f.store)
	runSQLiteTaskToCompletion(t, f.s, queued)
	if len(f.used) != 2 || f.used[0] < escalateAfterWastedTicks {
		t.Fatalf("conflict() calls=%d ticks used=%v, want 2 calls with the first at >= %d ticks", len(f.used), f.used, escalateAfterWastedTicks)
	}
	if f.store.CommitRetries() != 1 || f.store.CommitEscalations() != 0 {
		t.Fatalf("retries=%d escalations=%d, want 1 and 0", f.store.CommitRetries(), f.store.CommitEscalations())
	}
	if queued.Result.Flow != types.FlowReturn || queued.Result.Val.Int() != 10 || readRootV(t, f.store) != 11 {
		t.Fatalf("result=%+v v=%d, want return 10 and v=11", queued.Result, readRootV(t, f.store))
	}
	if holds := f.s.GateHolds(); len(holds) != 0 {
		t.Fatalf("holds=%+v, want none", holds)
	}
}

func TestQueuedCommandEscalatesAfterMillionTickLoss(t *testing.T) {
	f := newWastedWorkFixture(t, func(call int, _ *builtins.Execution) bool {
		return call == 1
	})
	f.s.options.AdmissionCommandYieldMS = 10000
	prog := compileTestProgram(t, f.s.registry, wastedWorkBody(escalateAfterQueuedCommandTicks)+"return before;\n")
	command := NewTaskFull(8123, 0, prog, wastedWorkTicksLimit, 120)
	command.FromCommand = true
	makeTestWizard(command.Context, f.store)
	runSQLiteTaskToCompletion(t, f.s, command)
	if f.store.CommitEscalations() != 1 || len(f.used) != 2 || command.Result.Flow != types.FlowReturn || command.Result.Val.Int() != 10 || readRootV(t, f.store) != 11 {
		t.Fatalf("attempts=%v escalations=%d result=%+v", f.used, f.store.CommitEscalations(), command.Result)
	}
}

// Mongoose's settle_heat yields before retrying expensive work when the
// remaining slice budget is low. An expensive loss can leave only that
// yield in the successful retry, repeating the loss on every fresh slice.
func TestCommandExpensiveLossFollowedByImmediateYield(t *testing.T) {
	var protected []bool
	f := newWastedWorkFixtureWithWorkers(t, 4, func(_ int, ctx *builtins.Execution) bool {
		gated := ctx.StoreTxn.IsCommitGateExempt()
		protected = append(protected, gated)
		return !gated && len(protected) <= 2
	})
	f.s.options.AdmissionCommandYieldMS = 10000
	// The competing writer changes #0.v to 10. On retry the command
	// reaches suspend(0) before repeating the million-tick body.
	src := "if (#0.v == 10) suspend(0); endif\n" +
		wastedWorkBody(escalateAfterQueuedCommandTicks) +
		"suspend(0); conflict(); return #0.v;"
	command := NewTaskFull(8124, 0, compileTestProgram(t, f.s.registry, src), wastedWorkTicksLimit, 120)
	command.FromCommand = true
	makeTestWizard(command.Context, f.store)
	command.TrackInputHandoff()
	runSQLiteTaskToCompletion(t, f.s, command)
	if len(protected) != 3 || protected[0] || !protected[1] || protected[2] || f.store.CommitRetries() != 1 {
		t.Fatalf("protected=%v retries=%d ticks=%v, want one loss and only the next resume protected", protected, f.store.CommitRetries(), f.used)
	}
	if command.Result.Flow != types.FlowReturn || command.Result.Val.Int() != 11 || readRootV(t, f.store) != 11 {
		t.Fatalf("result=%+v v=%d, want return 11 and v=11", command.Result, readRootV(t, f.store))
	}
	assertCommitGateReleased(t, f.store)
}

func TestCommandSustainedRetryWorkEscalates(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			checkCommandRetryBudget(t, workers, func(queued *Task) { queued.FromCommand = true })
		})
	}
}

// The rest of a login hook that suspended has a command's budget: a visitor waits
// for it. As background work it stood in line behind each retry it met, holding a
// permit, and Mongoose's web server left most of its permits idle that way.
func TestLoginHookSustainedRetryWorkEscalates(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			checkCommandRetryBudget(t, workers, func(queued *Task) { queued.LoginHook = true })
		})
	}
}

func checkCommandRetryBudget(t *testing.T, workers int, mark func(*Task)) {
	t.Helper()
	var f *wastedWorkFixture
	var previousTicks int64
	f = newWastedWorkFixtureWithWorkers(t, workers, func(call int, _ *builtins.Execution) bool {
		if previousTicks >= escalateAfterCommandRetryTicks {
			return false
		}
		previousTicks += f.used[call-1]
		return true
	})
	queued := NewTaskFull(8121, 0, compileTestProgram(t, f.s.registry, wastedWorkBody(500_000)+"return before;\n"), wastedWorkTicksLimit, 120)
	mark(queued)
	makeTestWizard(queued.Context, f.store)
	runSQLiteTaskToCompletion(t, f.s, queued)
	if f.store.CommitRetries() < 2 || f.store.CommitEscalations() != 1 || queued.Result.Flow != types.FlowReturn {
		t.Fatalf("retries=%d escalations=%d result=%+v", f.store.CommitRetries(), f.store.CommitEscalations(), queued.Result)
	}
}

func TestInputHookSustainedRetryWorkEscalates(t *testing.T) {
	var f *wastedWorkFixture
	var wasted int64
	f = newWastedWorkFixture(t, func(call int, _ *builtins.Execution) bool {
		if wasted >= escalateAfterCommandRetryTicks {
			return false
		}
		wasted += f.used[call-1]
		return true
	})
	hook := NewTaskFull(8122, 0, compileTestProgram(t, f.s.registry, wastedWorkBody(500_000)+"return before;\n"), wastedWorkTicksLimit, 120)
	hook.VerbName = "user_connected"
	makeTestWizard(hook.Context, f.store)
	hook.SetState(task.TaskQueued)
	f.s.taskManager.registerForeground(hook)
	scope, err := f.s.enterInput(0, false)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.s.runTaskAdmitted(hook, scope, true)
	if err != nil || f.store.CommitEscalations() != 1 || result.Flow != types.FlowReturn {
		t.Fatalf("retries=%d escalations=%d result=%+v err=%v", f.store.CommitRetries(), f.store.CommitEscalations(), result, err)
	}
}

func TestCommandSlowLowTickRetriesEscalate(t *testing.T) {
	f := newWastedWorkFixture(t, func(call int, _ *builtins.Execution) bool {
		if call == 1 {
			time.Sleep(escalateAfterCommandRetryWall + 10*time.Millisecond)
			return true
		}
		return false
	})
	// The slow call occurs after a fork, when the VM has already returned
	// once to have the engine queue the child.
	queued := NewTaskFull(8121, 0, compileTestProgram(t, f.s.registry, "fork (0) return; endfork\n"+wastedWorkBody(1)+"return before;\n"), wastedWorkTicksLimit, 120)
	queued.FromCommand = true
	makeTestWizard(queued.Context, f.store)
	runSQLiteTaskToCompletion(t, f.s, queued)
	if f.store.CommitRetries() != 1 || f.store.CommitEscalations() != 1 || readRootV(t, f.store) != 11 {
		t.Fatalf("retries=%d escalations=%d v=%d", f.store.CommitRetries(), f.store.CommitEscalations(), readRootV(t, f.store))
	}
}

// A forked run that loses its work on a database read keeps database writers
// out of its next attempt and leaves every other commit alone.
func TestForkedRunReservesDatabaseRetries(t *testing.T) {
	var f *wastedWorkFixture
	f = newWastedWorkFixtureWithWorkers(t, 2, func(call int, ctx *builtins.Execution) bool {
		if call == 1 {
			ctx.StoreTxn.NoteExternalRead(f.store.ExternalWrites())
			f.store.BumpExternalWrites()
		}
		return false
	})
	f.runForked(t, 2*escalateAfterWastedTicks)
	if len(f.used) != 2 || f.store.CommitRetries() != 1 || f.store.CommitEscalations() != 0 {
		t.Fatalf("attempts=%d retries=%d escalations=%d, want 2, 1 and 0", len(f.used), f.store.CommitRetries(), f.store.CommitEscalations())
	}
	if holds := f.s.GateHolds(); len(holds) != 0 {
		t.Fatalf("holds=%+v, want none", holds)
	}
}
