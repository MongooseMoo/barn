package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"runtime/pprof"
	"runtime/trace"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/internal/flightrecorder"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// maxConflictRetryAttempts bounds how many times an unpublished task slice re-runs after an
// MVCC commit conflict. Conflicts only arise between tasks committing inside the same
// optimistic batch, and batches never exceed workerCount tasks, so retrying more than
// the worker count is enough to guarantee the loser eventually commits against every
// peer's writes. The bound exists only to prevent livelock under a pathological store.
const maxConflictRetryAttempts = 64

// escalateAfterAttempts is the optimistic-loss budget before a task stops
// gambling and re-executes under the store's exclusive commit gate (a
// guaranteed win against every commit-based writer). With the threshold below
// maxConflictRetryAttempts, cap exhaustion — which surfaces a conflict-only
// E_INVARG to the user as a phantom "coding error" no serial execution
// produces — becomes impossible: the final attempt cannot lose.
//
// Tuning data (16p real-mongoose mix, experiments/2026-07-27): at 8 the gate
// serialized the server (goodput -45%, p50 6ms → 117ms); at 48 it traded
// ~13% goodput for ~25% max-latency; at 63 (escalate only on the last
// attempt) throughput and tail match no-gate within noise while keeping the
// cannot-lose guarantee. Escalation is correctness insurance, not a second
// commit path.
//
// A second rule escalates sooner by wasted work instead of by count: see
// escalateAfterWastedTicks. Either rule (or a slice with no restorable state)
// takes the gate.
const escalateAfterAttempts = 63

// escalateAfterWastedTicks escalates a slice to the exclusive commit gate on
// its next attempt once a single lost attempt executed at least this many
// ticks (the same per-attempt count the conflict census sums as wasted ticks).
// An expensive slice therefore loses at most once to a hot writer, while
// short tasks keep retrying optimistically up to escalateAfterAttempts.
// Escalating every task at its second attempt serialized the 16p mix
// (experiments/2026-09-01-escalate-at-2.md), so the threshold sits above
// ordinary commands. Starting value: on the 1p real Mongoose workload,
// ordinary commands were seen around 141k ticks per slice and the long
// scheduled jobs that fall into abort storms around 240k-470k; 200k is between
// them. To be tuned against the real-workload gate.
const escalateAfterWastedTicks = 200_000

// A foreground command gets a larger cumulative retry budget. This leaves
// occasional expensive losses optimistic while bounding repeated full-slice
// replays before the regular attempt limit.
const escalateAfterCommandRetryTicks = 4_000_000
const escalateAfterCommandRetryWall = 2 * time.Second

var debugRetry = os.Getenv("BARN_DEBUG_RETRY") != ""

// runTask executes a task's code using the bytecode VM
func (s *Runtime) runTask(t *Task) (retErr error) {
	defer t.ReleaseAdmission()
	owner, background := t.BackgroundQueueOwner()
	var elapsed int64
	if background {
		s.scheduler.beginBackgroundQueueSlice(owner)
		defer func() { s.scheduler.finishBackgroundQueueSlice(owner, elapsed) }()
	}
	scope, _, cancel, err := s.enterBackground(t)
	defer cancel()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			// Kill has already published TaskKilled. Runtime shutdown merely
			// withdraws the unstarted request; preserve its queued continuation.
			return nil
		}
		return err
	}
	defer scope.Finish()
	if t.GetState() == task.TaskQueued && !t.TryClaimQueued() {
		return nil
	}
	var start int64
	if background {
		start = time.Now().Unix()
	}
	_, err = s.runTaskAdmitted(t, scope, true)
	if background {
		elapsed = max(int64(0), time.Now().Unix()-start)
	}
	return err
}

type taskCompletion struct {
	callback func(types.Result)
	roots    *admissionRoot
	// result is this invocation's outcome, read while it still held the
	// execution lease. Once the lease is released a suspended task may be
	// resumed by another worker, which overwrites t.Result.
	result types.Result
}

// runTaskAdmitted runs one slice of t and returns that slice's outcome. A
// caller that must decide on the slice's own result (a suspend is FlowSuspend)
// uses the returned value, never t.Result, which a worker resuming the task
// may already have replaced.
func (s *Runtime) runTaskAdmitted(t *Task, scope *admission.Scope, ownsScope bool) (sliceResult types.Result, retErr error) {
	defer func() {
		if state := t.GetState(); state == task.TaskCompleted || state == task.TaskKilled {
			if ctx := t.ContextValue(); ctx != nil {
				ctx.CommandDiagnostic.TaskFinished(t.ID, state.String())
			}
			s.finishTimeline(t, state.String())
		}
	}()
	var completion taskCompletion
	defer func() {
		if retErr != nil {
			if callback := t.TakeOnFailure(); callback != nil {
				callback(retErr)
			}
		}
	}()
	defer func() {
		if completion.roots != nil {
			completion.roots.release()
		}
	}()
	// The callback below has run or been dropped; the caller's settle may now
	// acknowledge Done (task.State.CloseDoneIfSettled).
	defer func() {
		if completion.callback != nil {
			t.ResultDelivered()
		}
	}()
	// Completion may synchronously start the login's next task. Its predecessor
	// must have relinquished both admission and physical ownership first.
	defer func() {
		if r := recover(); r != nil {
			s.noteRecoveredPanic()
			t.setMetricOutcome(metrics.TaskPanic)
			t.SetState(task.TaskKilled)
			retErr = fmt.Errorf("internal panic: %v", r)
			flightrecorder.RecoveredPanic()
		}
	}()
	if trace.IsEnabled() {
		trace.WithRegion(s.ctx, fmt.Sprintf("moo.slice task=%d this=%d verb=%s", t.ID, t.This, t.VerbName), func() {
			retErr = s.runTaskSliceAdmitted(t, scope, ownsScope, &completion)
		})
	} else {
		retErr = s.runTaskSliceAdmitted(t, scope, ownsScope, &completion)
	}
	// Explicit kills and runtime shutdown are lifecycle completion, not a Go
	// error message to send to the player's connection or an error hook to run.
	if errors.Is(retErr, context.Canceled) {
		return completion.result, nil
	}
	if retErr == nil && completion.callback != nil {
		completion.callback(completion.result)
	}
	return completion.result, retErr
}

func (s *Runtime) runTaskSliceAdmitted(t *Task, scope *admission.Scope, ownsScope bool, completion *taskCompletion) (retErr error) {
	if ownsScope {
		defer scope.Finish()
	}
	taskCtx, cancel := context.WithCancel(s.ctx)
	t.SetCancelFunc(cancel)
	defer cancel()
	started := time.Now()
	execReadyAt := t.TakeExecReadyTime()
	id := taskRuntimeIdentity(t)
	if !execReadyAt.IsZero() {
		metrics.ObserveRuntime(metrics.ResumeQueue, id, started.Sub(execReadyAt), 0)
	}
	var bcVM *vm.VM
	var retiredVM *vm.VM
	var sliceTicks int64
	var executedTicks int64
	// rerunTicks sums the ticks of the attempts this slice discarded and re-ran.
	var rerunTicks int64
	var rerunVMWall time.Duration
	// The task's timeline, while diagnostics tracking is on (task_timeline.go).
	tl := s.timelineFor(t)
	gate := sliceGatePool.Get().(*sliceGate)
	*gate = sliceGate{holds: &s.gateHolds, key: gateHolderKey{This: t.This, Verb: t.VerbName}, tracked: tl != nil}
	defer func() {
		// Later defers drop the grant, detach VM/context callbacks, and
		// finish diagnostics before the gate becomes available to another slice.
		*gate = sliceGate{}
		sliceGatePool.Put(gate)
	}()
	// The attempt's shared gate waits, for the timeline; nil (no allocation)
	// without one.
	var waits *attemptWaits
	if tl != nil {
		var queueWait time.Duration
		if !execReadyAt.IsZero() {
			queueWait = started.Sub(execReadyAt)
		}
		tl.beginSlice(started, queueWait)
		waits = new(attemptWaits)
	}
	defer tl.endSlice()
	defer func() {
		metrics.ObserveRuntime(metrics.Slice, id, time.Since(started), executedTicks)
		if elapsed := time.Since(started); elapsed >= 100*time.Millisecond {
			slog.Debug("slow task slice", slog.Int64("task_id", t.ID),
				slog.Int64("this", int64(t.This)), slog.String("verb", t.VerbName),
				slog.Int64("ticks", sliceTicks), slog.Bool("gate_held", gate.everHeld),
				slog.Duration("elapsed", elapsed), slog.Any("err", retErr))
		}
	}()
	s.beginFinalizationProducer()
	defer s.finishFinalizationProducer()
	// Logical TaskRunning ends as soon as a builtin records suspension, before
	// the VM has returned and before its resumable state is published. Keep a
	// runtime-owned physical execution lease across the entire invocation so
	// GC never walks or ignores a VM that this goroutine can still mutate.
	if !s.acquireTaskExecution(t) {
		return context.Canceled
	}
	if t.profileContext == nil {
		verb := "#" + strconv.FormatInt(int64(t.This), 10) + ":" + t.VerbName
		t.profileContext = pprof.WithLabels(s.ctx, pprof.Labels("moo.task", strconv.FormatInt(t.ID, 10), "moo.verb", verb))
	}
	pprof.SetGoroutineLabels(t.profileContext)
	defer pprof.SetGoroutineLabels(s.ctx)
	if ownsScope {
		scope.Start()
	}
	var executionCtx *task.Context
	defer func() {
		// This is the singular runTask lifecycle boundary for every caller:
		// publish all task/VM state first, release the physical execution lease,
		// then settle deferred GC while the just-finished VM is safe to inspect.
		// If another task remains active the flush fails closed and that task's
		// corresponding lifecycle boundary will retry it.
		if bcVM != nil {
			sliceTicks = bcVM.Ticks
			bcVM.Preempt = nil
		}
		if executionCtx != nil {
			executionCtx.BeforeIrreversibleEffect = nil
			executionCtx.ReplayTape = nil
			s.releaseExecutionContext(executionCtx, t.ID)
		}
		completion.result = t.Result
		s.releaseTaskExecution(t.ID)
		// The terminal path has copied finalization roots and detached the
		// VM. Releasing the lease also waits out scheduler inspections.
		vm.ReleaseVM(retiredVM)
		if ownsScope {
			scope.Finish()
		}
		s.flushDeferredGC()
	}()

	// Recover from panics to avoid crashing the server
	defer func() {
		if r := recover(); r != nil {
			s.noteRecoveredPanic()
			t.setMetricOutcome(metrics.TaskPanic)
			slog.Error("panic in task",
				slog.Int64("task_id", t.ID),
				slog.Int64("this", int64(t.This)),
				slog.String("verb", t.VerbName),
				slog.String("panic", fmt.Sprint(r)),
				slog.String("go_stack", string(debug.Stack())))
			s.discardCreatedForks(t)
			if ctx := t.ContextValue(); ctx != nil {
				builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
			}
			t.SetState(task.TaskKilled)
			retErr = fmt.Errorf("internal panic: %v", r)
			flightrecorder.RecoveredPanic()
		}
	}()

	// A fork takes its limits when it first runs, not when it was created:
	// Toast's run_interpreter reads bg_ticks and bg_seconds as the task starts.
	// Taken before the retry state so a re-run attempt keeps them.
	if machine := t.VM(); machine != nil && t.IsForked && !machine.IsYielded() {
		ticks, seconds := backgroundTaskLimits(s.store)
		t.ResetExecutionBudget(ticks, seconds, time.Now())
		machine.TickLimit = ticks
	}
	retryState := s.captureTaskRetryState(t)
	defer func() {
		if machine := t.VM(); machine != nil {
			machine.ReleaseRetryCheckpoint()
		}
		if ctx := t.ContextValue(); ctx != nil {
			ctx.StoreTxn.SetConflictSiteFunc(nil)
			ctx.StoreTxn.Release()
		}
		t.replayStart = nil
	}()
	attempt := 0
	var sliceEntryTicks int64
	// lostAttemptTicks is the ticks the previous attempt executed before it
	// lost, or 0 on the first attempt.
	var lostAttemptTicks int64
	// Backstop for every early return (suspend hand-off, deadline, panic): the
	// gate must never outlive this invocation. The common path releases it
	// explicitly right after the attempt's commit resolves.
	defer gate.drop()

retryAttempt:
	// A commit yield is the slice's ending; only the attempt that ends it says
	// whether it was one (builtinYin marks it).
	t.TakeCommitYield()
	if err := taskCtx.Err(); err != nil {
		t.SetState(task.TaskKilled)
		return err
	}
	// Take the exclusive commit gate when the optimistic-loss budget is spent
	// or the slice has no execution state that can be safely restored. A
	// slice that cannot retry has exactly one defence against a lost commit —
	// making the loss impossible — because the alternative is handing MOO code
	// a frameless E_INVARG no serial execution produces (issue #296).
	// A forked task's slice whose last attempt lost after wasting
	// escalateAfterWastedTicks takes the gate too, so it does not lose that
	// much work again. Commands keep retrying after individual losses, but a
	// sustained sequence of losses spends a larger cumulative budget.
	wastedWork := (t.IsForked && lostAttemptTicks >= escalateAfterWastedTicks) ||
		(t.FromCommand && (rerunTicks >= escalateAfterCommandRetryTicks || rerunVMWall >= escalateAfterCommandRetryWall))
	tl.beginAttempt(time.Now())
	if (attempt >= escalateAfterAttempts || !retryState.canRetry || wastedWork) && !gate.held() {
		cause := gateCauseRetryBudget
		switch {
		case !retryState.canRetry:
			cause = gateCauseNotRestorable
		case attempt < escalateAfterAttempts:
			cause = gateCauseWastedWork
		}
		// Taken before the attempt runs: its ticks count from the attempt's
		// start, which the launch records (sliceGate.attach).
		gateWait, err := gate.acquire(taskCtx, s.store, cause, "", gateTicksAtLaunch)
		metrics.ObserveRuntime(metrics.CommitGate, id, gateWait, 0)
		scope.Waited(gateWait)
		if err != nil {
			t.SetState(task.TaskKilled)
			return err
		}
		tl.noteGate(gate.detail, gateWait)
	}
	if attempt > 0 {
		// restore replaces the task's context, so the release below would not
		// reach the failed attempt's transaction.
		if failed := t.ContextValue(); failed != nil {
			failed.StoreTxn.SetConflictSiteFunc(nil)
			failed.StoreTxn.Release()
		}
		retryState.restore(t)
		// A failed attempt may have recorded a logical suspend before its
		// transaction conflict was detected. The physical lease remains held,
		// while the retry begins a fresh logical running slice.
		s.mu.Lock()
		started := t.StartExecution()
		s.mu.Unlock()
		if !started {
			return context.Canceled
		}
	}

	ctx := t.ContextValue()
	if ctx == nil {
		t.SetState(task.TaskKilled)
		return errors.New("task has no context")
	}
	if executionCtx != ctx {
		if executionCtx != nil {
			executionCtx.BeforeIrreversibleEffect = nil
			s.releaseExecutionContext(executionCtx, t.ID)
		}
		s.acquireExecutionContext(ctx, t.ID)
		executionCtx = ctx
	}

	ctx.TaskID = t.ID
	ctx.Admission = scope
	ctx.Store = s.store
	// Release any txn left on this context from a previous attempt/run before
	// beginning a fresh one, so its readTS deregisters from the history-GC floor
	// promptly.
	prev := ctx.StoreTxn
	prev.Release()
	if spent := ctx.SpentStoreTxn; spent != nil {
		ctx.SpentStoreTxn = nil
		if prev == nil || prev.IsDirect() {
			prev = spent
		}
	}
	ctx.StoreTxn = s.store.BeginSnapshotAfter(prev)
	ctx.StoreTxn.SetConflictLabel(t.This, t.VerbName)
	ctx.StoreTxn.SetConflictOrigin(t.VerbLoc, attempt+1)
	ctx.StoreTxn.SetCommitWaitObserver(sharedCommitWaitObserver(scope, id, waits))
	ctx.StoreTxn.SetCommitContext(taskCtx)
	ctx.SliceContext = taskCtx
	var capture *replayAttempt
	if s.replayDir != "" || t.playback != nil {
		capture = s.beginReplayAttempt(t, ctx)
	}
	// The task's own row: a kill that committed since the last slice stops it,
	// and a resume's value is what its suspend() returns. The attempt's commit
	// validates the version read here.
	ownRow, hasOwnRow := s.readOwnRow(t, ctx.StoreTxn)
	switch {
	case hasOwnRow && ownRow.Status == dbstore.TaskRowKilled:
		t.Kill()
		return context.Canceled
	case hasOwnRow && ownRow.Status == dbstore.TaskRowQueued:
		// A timer-woken task can observe the row before the commit's
		// observer applies it. Select coverage from the same row as its value.
		s.session.Coverage().Adopt(ownRow.By, t.ID, ownRow.CoverageSession)
		t.SetWakeValue(ownRow.Value)
	}
	if gate.held() {
		// Snapshot taken while holding the gate exclusively: no ordinary commit
		// can interleave before this attempt's own commit, so it cannot lose
		// validation to one. The txn must skip the shared gate or it would
		// deadlock against our own exclusive hold.
		gate.bind(ctx.StoreTxn)
	}
	ctx.LiveStoreMutated = false
	ctx.IrreversibleSideEffect = false
	ctx.ConflictRetryRequested = false
	ctx.Coverage = s.session.Coverage().Begin(t.ID)
	// An irreversible external effect selected by a builtin descriptor makes the
	// rest of the attempt un-retryable: a commit conflict after it can no longer be
	// answered by re-running the task and would surface as an uncatchable E_INVARG
	// no serial execution produces, with the attempt's pending output discarded (a
	// Mongoose login task lost exactly this way at its read() after
	// set_connection_option, to a $logger commit that landed between its snapshot
	// and that call). So the effect is where the attempt stops gambling. Take the
	// exclusive commit gate, then commit-and-renew: the reads made so far are
	// validated against the now-frozen store, the writes made so far are
	// published, and the attempt continues on a read view taken under the gate
	// (still carrying the validated reads, so the final commit checks them too),
	// so nothing it reads from here on can be stale either. If the validation
	// fails the effect has not happened yet, so the current slice is restored.
	// Once the renew succeeds no ordinary commit can interleave until this
	// attempt's own commit, so it cannot lose. Coarse builtins that mutate the
	// live store directly cross the same boundary first (beforeCoarse), so a
	// live-mutated attempt cannot lose either. Publishing at the boundary, and
	// each live mutation after it, exposes the slice's first half to snapshots
	// taken before its second half exists. The gate does not stop those
	// snapshots, so the store marks them (dbstore.StoreTxn.overlapsHold): each
	// one commits like a writer even if it staged nothing, waiting on the shared
	// gate for this attempt's commit and then losing validation if it read
	// anything this attempt wrote, so none of them commits on that view.
	canRetry := retryState.canRetry
	ctx.BeforeIrreversibleEffect = func(builtin string) bool {
		if t.playback != nil {
			t.playback.tape.Refuse("external effects")
			return true
		}
		if gate.held() {
			return false
		}
		// The running frame is the verb that called the irreversible builtin.
		gateWait, err := gate.acquire(taskCtx, s.store, fmt.Sprintf("#%d:%s", ctx.ThisObj, ctx.Verb), builtin, gateTicksFromVM)
		metrics.ObserveRuntime(metrics.CommitGate, id, gateWait, 0)
		if err != nil {
			ctx.ConflictRetryRequested = true
			return true
		}
		scope.Waited(gateWait)
		tl.noteGate(gate.detail, gateWait)
		// For the census: the wait sits between the attempt's reads and the
		// boundary's validation, and the boundary is where it validates next.
		ctx.StoreTxn.NoteCommitGateWait(gateWait)
		ctx.StoreTxn.NoteBoundary(builtin)
		canRerun := canRetry && !ctx.LiveStoreMutated && attempt < maxConflictRetryAttempts
		publishedWrites, errCode := s.renewUnderGate(ctx, &t.State, gate)
		slog.Debug("irreversible-effect boundary",
			slog.Int64("task_id", t.ID), slog.String("verb", t.VerbName),
			slog.Duration("gate_wait", gateWait),
			slog.String("renew", types.NewErr(errCode).String()),
			slog.Bool("published_writes", publishedWrites),
			slog.Bool("can_rerun", canRerun), slog.Int("attempt", attempt))
		if errCode != types.E_NONE {
			// A validation loss with the effect still ahead is answered by re-running;
			// any other failure (a terminal preflight error, or a loss this task cannot
			// re-run) is left for the final commit to surface exactly as before.
			if ctx.StoreTxn.ValidationFailed() && canRerun {
				ctx.ConflictRetryRequested = true
				return true
			}
			return false
		}
		return false
	}
	ctx.RuntimeOptions = s.options

	// A task resuming after suspend runs under background limits: Toast treats
	// resumed tasks as background tasks, and time spent suspended does not count
	// against the execution budget. Reset both limits for the background slice.
	if savedVM := t.VM(); attempt == 0 && savedVM != nil && savedVM.IsYielded() {
		bgTicks, bgSeconds := backgroundTaskLimits(s.store)
		t.ResetExecutionBudget(bgTicks, bgSeconds, time.Now())
		t.NoteResumedSlice()
		savedVM.TickLimit = bgTicks
		savedVM.Ticks = 0
	}
	if savedVM := t.VM(); attempt == 0 && savedVM != nil {
		sliceEntryTicks = savedVM.Ticks
	}

	// A root slice lends its reservation at tick checkpoints while others wait,
	// and parks there while a deferred sweep walks it (parkForGC). Never while
	// escalated: a readmission-waiting task holding the exclusive commit gate
	// would deadlock every admitted committer, and a sweep's :recycle hooks
	// commit. A borrowed scope is its owner's to lend.
	preempt := func(machine *vm.VM) {
		if gate.held() {
			return
		}
		s.parkForGC(t.ID, machine)
		if ownsScope {
			if wait := scope.Yield(t.PauseCPUExecution); wait > 0 {
				metrics.ObserveRuntime(metrics.Readmission, id, wait, 0)
				tl.noteReadmission(wait)
			}
		}
		// Count-only early-abort check for the conflict census; it does nothing
		// unless tracking is on. After the yield, so commits that landed during
		// a readmission wait are seen.
		if ctx.StoreTxn != nil {
			ctx.StoreTxn.NoteSupersededHotRead()
		}
	}

	var result types.Result
	anonGCFloor := s.store.NextAnonymousID()
	// Sample the global anon-creation counter at the SAME point as anonGCFloor so
	// the two are consistent. If it is unchanged at task end, no anonymous object
	// was created since the floor and the orphan-anon GC sweep can be skipped.
	anonFloor := s.store.AnonCreationCount()

	var launchErr error
	lagInfo := lagInvocation{definer: t.VerbLoc, verb: t.VerbName, invoked: t.VerbName,
		this: types.NewObj(t.This), player: ctx.Player, programmer: ctx.Programmer, receiver: t.This}
	vmStarted := time.Now()
	bcVM, result, launchErr = s.launchSlice(t, ctx, bcVM, preempt, attempt, sliceEntryTicks, started, execReadyAt, &lagInfo, gate)
	vmElapsed := time.Since(vmStarted)
	if launchErr == nil {
		t.Result = result
		// Handle fork yields: create child tasks and resume parent. The parent
		// runs on after each fork here, so the attempt's ticks are read after.
		result = s.drainForks(&t.State, bcVM, result)
		t.Result = result
	}
	var attemptTicks int64
	if bcVM != nil {
		attemptTicks = max(bcVM.Ticks-sliceEntryTicks, 0)
	}
	executedTicks += attemptTicks
	metrics.ObserveRuntime(metrics.VMAttempt, id, vmElapsed, attemptTicks)
	if launchErr != nil {
		return launchErr
	}
	if t.playback != nil {
		state := t.playback
		state.err = capture.reads.Err()
		if state.err == nil {
			state.err = state.tape.Err()
		}
		if state.err == nil && (capture.txn != ctx.StoreTxn || ctx.LiveStoreMutated ||
			ctx.IrreversibleSideEffect || len(ctx.PendingEffects) != 0 || capture.txn.ReplayReadWaif()) {
			state.err = fmt.Errorf("replay used state or effects outside a single isolated slice")
		}
		state.result, state.ticks = result, attemptTicks
		t.SetState(task.TaskCompleted)
		return nil
	}

	if ctx.ConflictRetryRequested {
		// Discard the unpublished attempt on cancellation. On validation loss
		// the first irreversible effect has not run, so retry. Release the gate
		// before any retry, which may commit before it reaches its own boundary.
		ctx.ConflictRetryRequested = false
		cancelErr := taskCtx.Err()
		if cancelErr != nil {
			tl.endAttempt("canceled-at-boundary", vmElapsed, attemptTicks, ctx.StoreTxn, waits)
		} else {
			metrics.ObserveRuntime(metrics.RetryWaste, id, vmElapsed, attemptTicks)
			tl.endAttempt("lost-at-boundary", vmElapsed, attemptTicks, ctx.StoreTxn, waits)
		}
		gate.release(ctx.StoreTxn)
		s.discardCreatedForks(t)
		builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
		if cancelErr != nil {
			t.SetState(task.TaskKilled)
			return cancelErr
		}
		rerunTicks += attemptTicks
		rerunVMWall += vmElapsed
		lostAttemptTicks = attemptTicks
		s.store.NoteCommitRetry()
		attempt++
		goto retryAttempt
	}

	if hasOwnRow {
		// Read the row again: a commit boundary inside the slice started a new
		// transaction, which has not read it. A kill_task() that committed since
		// the slice began stops the task here, publishing nothing.
		if row, ok := s.readOwnRow(t, ctx.StoreTxn); ok && row.Status == dbstore.TaskRowKilled {
			s.discardCreatedForks(t)
			builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
			t.Kill()
			return context.Canceled
		}
		ctx.StoreTxn.StageTaskRow(t.ID, ownEndRow(t, ownRow, result))
	}
	committed := true
	if ctx.StoreTxn.HasWrites() {
		if result.Flow == types.FlowSuspend {
			ctx.StoreTxn.SetConflictCommitPoint(dbstore.CommitSuspend)
		}
		if errCode := ctx.StoreTxn.Commit(); errCode != types.E_NONE {
			if hasOwnRow && ctx.StoreTxn.ValidationFailed() && s.ownRowKilled(t) {
				// kill_task() of this task committed during the slice: it stops
				// here, publishing nothing.
				s.discardCreatedForks(t)
				builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
				t.Kill()
				return context.Canceled
			}
			// A conflict surfaces as E_INVARG (a read-set version moved) OR E_INVIND (a
			// read-set object was recycled/renumbered out from under us since the
			// snapshot). Both set validationFail, and only the read-set validators set
			// it, so gating on ValidationFailed() plus these two codes retries exactly
			// the conflict cases — never a genuine execution-time E_INVIND (that never
			// sets validationFail). Re-running reproduces the correct builtin-level
			// error deterministically. Without the E_INVIND arm, a create-under-P racing
			// a recycle-of-P would surface a raw E_INVIND no serial ordering produces.
			if (errCode == types.E_INVARG || errCode == types.E_INVIND) && ctx.StoreTxn.ValidationFailed() && !ctx.LiveStoreMutated && !ctx.IrreversibleSideEffect && retryState.canRetry && attempt < maxConflictRetryAttempts {
				metrics.ObserveRuntime(metrics.RetryWaste, id, vmElapsed, attemptTicks)
				tl.endAttempt("lost", vmElapsed, attemptTicks, ctx.StoreTxn, waits)
				rerunTicks += attemptTicks
				rerunVMWall += vmElapsed
				lostAttemptTicks = attemptTicks
				s.discardCreatedForks(t)
				if isolationprobe.Fault("pending-effect-retry") {
					// Elle build only: publish the lost attempt's deferred effects
					// (the Jepsen effects lane's negative control).
					builtins.FlushPendingEffects(s.session.NewExecution(ctx, &t.State))
				} else {
					builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
				}
				s.store.NoteCommitRetry() // Phase A: count each actual conflict retry (observation-only)
				if debugRetry {
					slog.Warn("DEBUG-RETRY",
						slog.Int64("task_id", t.ID),
						slog.String("verb", t.VerbName),
						slog.Int64("this", int64(t.This)),
						slog.Int64("player", int64(t.Owner)),
						slog.Int("attempt", attempt),
						slog.String("error", types.NewErr(errCode).String()))
				}
				attempt++
				goto retryAttempt
			}
			if ctx.StoreTxn.ValidationFailed() {
				// A conflict this attempt cannot answer by re-running: the error
				// reaches the task as an uncatchable exception no serial execution
				// would produce, so leave a trail for whoever reads the traceback.
				slog.Warn("commit conflict not retryable; surfacing as task error",
					slog.Int64("task_id", t.ID),
					slog.Int64("this", int64(t.This)),
					slog.String("verb", t.VerbName),
					slog.String("error", types.NewErr(errCode).String()),
					slog.Bool("retryable_task", retryState.canRetry),
					slog.Bool("live_store_mutated", ctx.LiveStoreMutated),
					slog.Bool("irreversible_side_effect", ctx.IrreversibleSideEffect),
					slog.Int("attempt", attempt))
			}
			result = types.Err(errCode)
			t.Result = result
			committed = false
			isolationprobe.MarkFailed(ctx)
		}
	}
	if tl != nil {
		outcome := "commit"
		switch {
		case !committed && ctx.StoreTxn.ValidationFailed():
			outcome = "lost-final"
		case !committed:
			outcome = "error"
		case result.Flow == types.FlowSuspend:
			outcome = "suspend"
		case result.Flow == types.FlowException:
			outcome = "exception"
		}
		tl.endAttempt(outcome, vmElapsed, attemptTicks, ctx.StoreTxn, waits)
	}
	// Counted only with census tracking on.
	s.store.NoteSliceAttempts(dbstore.ConflictLabel{Obj: t.VerbLoc, Verb: t.VerbName}, attempt+1, executedTicks, rerunTicks)
	if s.replayDir != "" {
		s.captureReplay(t, ctx, capture, result, attemptTicks, committed, len(t.CreatedForks) != 0)
		ctx.ReplayTape = nil
		if capture != nil {
			capture.txn.StopTracingReplayReads()
		}
	}
	bcVM.ReleaseRetryCheckpoint()
	// Replay uses captured effect inputs, not this attempt's read cache. Release
	// its timestamp before blocked output can hold back the history floor.
	ctx.StoreTxn.Release()
	if committed {
		t.CreatedForks = nil
		builtins.FlushPendingEffects(s.session.NewExecution(ctx, &t.State))
	} else {
		s.discardCreatedForks(t)
		builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
	}
	// Completion hooks and finalizers own their transactions. A suspended VM
	// gets its next snapshot at the start of its next attempt.
	// A slice that yielded only to commit continues at once, and its next slice
	// takes over this one's maps; no other task keeps them (a suspended or
	// finished task would hold them, and the images they cache, for nothing).
	if committed && t.CommitYieldMarked() {
		ctx.SpentStoreTxn = ctx.StoreTxn
	}
	ctx.StoreTxn = s.store.DirectTxn()
	// The grant this attempt committed under, if any: values it published
	// under that grant may still be confined (types.FinalizerTag).
	commitGrantSeq := gate.heldSeq()
	// Every suspension yields the commit gate along with execution. Everything
	// after this point takes the gate normally. Checkpoint requests are handled
	// independently by the server loop.
	gate.drop()

	// Toast appends the finished_tasks() record after every interpreter run,
	// whatever its outcome.
	s.recordFinishedTask(t, result, vmElapsed, lagInfo)

	// Check context deadline
	select {
	case <-taskCtx.Done():
		s.settleCompletedTaskFinalizations(ctx, bcVM, anonGCFloor, s.store.AnonCreationCount() != anonFloor, committed, nil)
		t.SetState(task.TaskKilled)
		t.SetVM(nil)
		retiredVM = bcVM
		return taskCtx.Err()
	default:
	}

	if committed {
		s.reportLaggingTask(t, scope, result, vmElapsed, lagInfo)
	}

	// Handle suspend
	if result.Flow == types.FlowSuspend {
		isolationprobe.Note("suspend")
		s.handOffSuspended(t, ctx, bcVM, anonGCFloor, anonFloor, commitGrantSeq)
		return nil
	}

	if result.Flow == types.FlowException {
		if !result.Unreported {
			t.setMetricOutcome(metrics.TaskMOOError)
		}
		metrics.TerminalException(id, result.Error, result.Reason, t.IntrinsicEval, committed)
	}

	// Completion runs after releasing this VM and may itself wait for admission.
	// Its result remains a root throughout that gap and the callback invocation.
	// It is taken before the terminal state is published, so a settle racing
	// this execution sees the result pending and leaves Done open.
	if cb := t.TakeOnCompleteForDelivery(); cb != nil {
		completion.callback = cb
		completion.roots = s.pinAdmissionRoots(types.ObjNothing, []types.Value{result.Val})
	}

	// Intrinsic eval reports exceptions in its result record, without invoking
	// the database's uncaught-task handler or emitting a second traceback. An
	// unreported abort holds no error to report.
	if result.Flow == types.FlowException && (t.IntrinsicEval || result.Unreported) {
		t.SetState(task.TaskKilled)
		t.ClearCallStack()
	} else if result.Flow == types.FlowException {
		s.reportUncaughtException(t, scope, result, attemptTicks, executedTicks)
	} else {
		t.SetState(task.TaskCompleted)
	}

	// Match Toast lifecycle semantics at shutdown: transfer completed-task roots
	// only after an explicit shutdown request. Generic cancellation still runs
	// ordinary finalization rather than fabricating pending checkpoint roots.
	// A committed slice's confined garbage is recycled below, before the
	// task's completion is delivered (Toast runs the queued :recycle verbs
	// before the next task slice, the same player's next command included).
	var finalize *boundaryFinalization
	if committed {
		finalize = &boundaryFinalization{task: t, held: []types.Value{result.Val}, grantSeq: commitGrantSeq}
	}
	s.settleCompletedTaskFinalizations(ctx, bcVM, anonGCFloor, s.store.AnonCreationCount() != anonFloor, committed, finalize)
	s.recycleConfinedDead(ctx, finalize.deadValues())

	t.SetVM(nil)
	retiredVM = bcVM

	return nil
}

// launchSlice runs one attempt of a task slice on its VM: it resumes a
// suspended task, starts a forked child's pre-configured VM, or builds a VM
// for a fresh program. bcVM is the VM of the previous attempt, if any; the
// caller stores the returned VM back even when err is non-nil.
func (s *Runtime) launchSlice(t *Task, ctx *task.Context, bcVM *vm.VM, preempt func(*vm.VM), attempt int, sliceEntryTicks int64, started, execReadyAt time.Time, lagInfo *lagInvocation, gate *sliceGate) (_ *vm.VM, result types.Result, err error) {
	if savedVM := t.VM(); savedVM != nil {
		if attempt == 0 && !execReadyAt.IsZero() {
			metrics.ObserveRuntime(metrics.ResumeToVM, taskRuntimeIdentity(t), time.Since(execReadyAt), 0)
			slog.Debug("external task resumed", slog.Int64("task_id", t.ID),
				slog.Duration("queue_wait", started.Sub(execReadyAt)),
				slog.Duration("ready_to_vm", time.Since(execReadyAt)))
		}
		// Retrieve saved VM -- could be resuming after suspend or running a forked child
		bcVM = savedVM
		// Attach task context (may have been updated since VM was created)
		bcVM.Context = ctx
		bcVM.Task = &t.State
		bcVM.Preempt = preempt
		bcVM.Resumable = true
		s.installConflictSite(ctx, bcVM, sliceEntryTicks)
		if attempt > 0 {
			bcVM.TickLimit = t.TicksLimit
			// Failed attempts are unpublished. Replay the same logical instruction
			// budget, while the seconds deadline remains anchored to this slice.
			bcVM.Ticks = sliceEntryTicks
		}
		gate.attach(bcVM)
		lagInfo.capture(bcVM.CurrentFrame(), ctx.Programmer)
		lagInfo.resumed = bcVM.IsYielded()
		if bcVM.IsYielded() {
			// Deliver the pending value while the execution lease protects the handoff.
			if value, errorAsValue := t.TakeWakeValue(); !value.IsNone() {
				bcVM.SetResumeValue(value, errorAsValue)
			}
			// Resume after suspend
			result = bcVM.Resume()
		} else {
			// First run for forked child task (VM was pre-configured by CreateForkedTask)
			result = bcVM.ExecuteLoop()
		}
	} else {
		// First run - execute the program compiled at the source boundary.
		prog := t.Program
		if prog == nil {
			t.SetState(task.TaskKilled)
			return bcVM, result, errors.New("task has no compiled program")
		}

		launchVerb := t.launchVerb
		// Tasks created without a selected verb still use the legacy lookup.
		if !launchVerb.set && t.VerbName != "" && !t.IntrinsicEval {
			if verb, _, err := ctx.StoreTxn.FindVerb(t.This, t.VerbName); err == nil {
				launchVerb = launchMetadataFor(verb)
			}
		}

		// Update Context for permissions and builtins
		if t.VerbName != "" {
			ctx.Player = t.Owner
			ctx.Programmer = t.Programmer
			ctx.IsWizard = s.isWizard(t.Programmer)
			ctx.ThisObj = t.This
			ctx.Verb = t.VerbName

			// Push initial activation frame for traceback support
			t.PushFrame(types.ActivationFrame{
				This:            t.This,
				ThisValue:       types.None, // explicit None: zero Value{} is int 0 post-de-box; ToList would render this as 0
				Player:          t.Owner,
				Programmer:      t.Programmer,
				Caller:          t.Caller,
				Verb:            t.VerbName,
				StoredVerbNames: launchVerb.names,
				VerbLoc:         t.VerbLoc,
				LineNumber:      1,
			})
		}

		// Create bytecode VM
		bcVM = vm.AcquireVM(s.store, s.session)
		bcVM.Context = ctx
		bcVM.Task = &t.State
		bcVM.Preempt = preempt
		bcVM.Resumable = true
		bcVM.TickLimit = t.TicksLimit
		if attempt > 0 {
			bcVM.Ticks = sliceEntryTicks
		}
		gate.attach(bcVM)
		s.installConflictSite(ctx, bcVM, sliceEntryTicks)
		configureVMStackLimit(bcVM, s.session)

		if t.IntrinsicEval {
			prepareIntrinsicEval(bcVM, t)
			result = bcVM.ExecuteLoop()
		} else if t.VerbName != "" {
			// Command verbs derive args from raw words; server-initiated hooks can
			// provide fully-typed arguments directly.
			argList := append([]types.Value(nil), t.VerbArgsValues...)
			if argList == nil {
				argList = make([]types.Value, len(t.Args))
				for i, arg := range t.Args {
					argList[i] = types.NewStr(arg)
				}
			}

			// Prepare frame first, then set ALL variables before execution
			frame := bcVM.PrepareVerbFrame(prog, t.This, t.Owner, t.Caller, t.VerbName, t.VerbLoc, argList)

			if launchVerb.set {
				frame.VerbDebug = launchVerb.debug
				frame.StoredVerbNames = launchVerb.names
				frame.CodeInstall = launchVerb.install
			}

			// Set verb context variables
			vm.SetLocalByName(frame, prog, "this", types.NewObj(t.This))
			vm.SetLocalByName(frame, prog, "player", types.NewObj(t.Owner))
			vm.SetLocalByName(frame, prog, "caller", types.NewObj(t.Caller))
			vm.SetLocalByName(frame, prog, "verb", types.NewStr(t.VerbName))
			vm.SetLocalByName(frame, prog, "args", types.NewList(argList))

			// Set command-specific variables
			vm.SetLocalByName(frame, prog, "argstr", types.NewStr(t.Argstr))
			vm.SetLocalByName(frame, prog, "dobjstr", types.NewStr(t.Dobjstr))
			vm.SetLocalByName(frame, prog, "iobjstr", types.NewStr(t.Iobjstr))
			vm.SetLocalByName(frame, prog, "prepstr", types.NewStr(t.Prepstr))
			vm.SetLocalByName(frame, prog, "dobj", types.NewObj(t.Dobj))
			vm.SetLocalByName(frame, prog, "iobj", types.NewObj(t.Iobj))

			// Start execution
			lagInfo.capture(frame, ctx.Programmer)
			result = bcVM.ExecuteLoop()
		} else {
			// Simple eval task (no verb context)
			result = bcVM.Run(prog)
		}
	}
	return bcVM, result, nil
}

// handOffSuspended recycles the garbage only this task could hold
// (decideConfined), queues the rest for the next flush, and saves the VM for
// the scheduler to resume. The slice has already published its writes.
// grantSeq is the exclusive commit-gate grant the slice's main commit was made
// under, or 0.
func (s *Runtime) handOffSuspended(t *Task, ctx *task.Context, bcVM *vm.VM, anonGCFloor types.ObjID, anonFloor uint64, grantSeq uint64) {
	// A suspend is a waif liveness boundary as well as an anonymous-object
	// boundary. Values overwritten before the yield are no longer live in the
	// saved VM, so they are settled now; the flush-time scan of the registered
	// VM protects any waifs that remain reachable when execution resumes.
	releasedWaifs := bcVM.TakePendingWaifs()
	// Match Toast lifecycle semantics more closely: a scheduler yield/suspend
	// is a GC boundary for newly-created orphan anonymous objects. The sweep is
	// deferred to the next quiescent flush; the suspended task's VM is registered
	// below (SetVM), so the flush-time root scan still sees its locals.
	// Released references may belong to objects created before this slice.
	anonFloorID, anonNeeded := bcVM.AnonymousGCFloor(anonGCFloor, s.store.AnonCreationCount() != anonFloor)
	// Decide after the commit: a property the slice overwrote no longer counts
	// as a holder. Under shutdown the release ledger is the record of what the
	// slice let go, so nothing is decided or recycled here.
	var verdict confinedVerdict
	if s.ShutdownRequested() {
		verdict.sweepWaifs = releasedWaifs
	} else {
		verdict = s.decideConfined(t, bcVM, releasedWaifs, nil, grantSeq)
	}
	// verdict.undecided values released by this suspending slice are settled
	// by the batched sweep, unordered against this task's resume.
	s.deferPendingWaifs(ctx, verdict.sweepWaifs, nil)
	if anonNeeded {
		s.deferAnonGC(ctx, anonFloorID, nil)
	}
	// The task's own confined garbage: its :recycle verbs run before the task
	// can resume (its physical execution lease excludes it from readiness until
	// this invocation returns).
	s.recycleConfinedDead(ctx, verdict.dead)
	// Outside shutdown, the WAIFs queued or recycled above and the store's
	// committed anonymous objects cover the ledger, which otherwise grows on
	// every slice. ShutdownRequested never reverts, so false here means they
	// were handed off; under shutdown the ledger is their only record. Pruning
	// follows the commit so this slice's anonymous objects exist, and the
	// recycles so the ones recycled leave it.
	if !s.ShutdownRequested() {
		bcVM.PruneSuspendedPendingFinalizations()
	}
	// Toast do_command_task sends the output suffix after the command task's
	// first run returns or suspends, before any resumption can run. Once the
	// task is requeued and its lease released a worker may resume it, so a
	// suffix still pending is sent here, ahead of the resumed slice's output.
	s.flushTaskOutput(t, true)
	// Save VM state for later Resume() via the thread-safe setter, so a
	// concurrently running sibling scanning saved VMs for orphan GC never races
	// the write. Lock order is s.mu then the task lock taken inside SetVM,
	// matching collectSiblingGCRefs's read path.
	s.mu.Lock()
	t.SetVM(bcVM)
	queued := t.GetState() == task.TaskQueued
	s.mu.Unlock()
	// The physical execution lease still excludes this task from readiness.
	// Publish the heap entry before releasing that lease, without holding the
	// runtime mutex across a potentially long scheduler scan.
	if queued {
		// A suspend(0) re-queue carries no wake delay, so WakeTime is unset.
		// Stamp it with the suspend moment so the task's ready time reflects
		// when it yielded — otherwise it sorts by its original StartTime and
		// unfairly preempts tasks (e.g. a just-forked task) that became ready
		// while it was running.
		s.scheduler.RequeueYield(t, time.Now())
	}
	// The task manager has already been notified via builtinSuspend
	// Just return without setting state to Completed
}

// reportUncaughtException kills a task whose slice ended in an uncaught
// exception and reports it through the appropriate database hook and, if
// unhandled, the fallback traceback. The slice's own
// writes are already committed and the commit gate released by the time it
// runs.
func (s *Runtime) reportUncaughtException(t *Task, scope *admission.Scope, result types.Result, attemptTicks, executedTicks int64) {
	t.SetState(task.TaskKilled)
	handled := false
	var timeoutResource string
	switch result.Reason {
	case types.ExceptionReasonTickBudget:
		timeoutResource = "ticks"
	case types.ExceptionReasonSecondsBudget:
		timeoutResource = "seconds"
	}
	// Prefer the activation stack snapshotted at raise time (carried on the
	// result): the live call stack has already unwound, so it would report the
	// eval frame instead of the verb where the error occurred, and it carries
	// no source lines. The log and the player see the same stack.
	stack := result.CallStack
	if len(stack) == 0 {
		stack = types.ExpandBuiltinFrames(t.GetCallStack())
	}
	isDatabaseHandler := t.Context.ServerInitiated && t.This == 0 && (t.VerbName == "handle_uncaught_error" || t.VerbName == "handle_task_timeout")
	if !isDatabaseHandler && timeoutResource != "" {
		handled = s.callTaskTimeoutHook(t, scope, stack, timeoutResource)
	}

	// Toast gives #0:handle_uncaught_error the first opportunity to handle
	// every uncaught task exception. A truthy return or a suspended handler
	// suppresses the fallback traceback. The handler itself runs with database
	// traceback dispatch disabled, so an error there falls back to the original
	// task's traceback instead of recursively invoking the same hook.
	if !isDatabaseHandler && timeoutResource == "" {
		// Count every uncaught task exception here, before #0:handle_uncaught_error
		// gets its chance: a handled error is still an uncaught one, and on the real
		// Mongoose workload each one is a global write to $wiz_utils.traceback_log.
		s.uncaughtExceptions.Add(1)
		stackValues := make([]types.Value, 0, len(stack))
		for i := len(stack) - 1; i >= 0; i-- {
			stackValues = append(stackValues, stack[i].ToList(true, s.session.IncludeRTVars(t.Context)))
		}
		formattedLines := task.FormatTraceback(stack, result.ErrorMessage())
		formattedValues := make([]types.Value, 0, len(formattedLines))
		for _, line := range formattedLines {
			formattedValues = append(formattedValues, types.NewStr(line))
		}
		handlerMessage := types.NewStr(result.ErrorMessage())
		handlerCode := types.NewErr(result.Error)
		handlerValue := types.NewInt(0)
		if result.Val.Type() == types.TYPE_LIST && result.Val.Len() >= 3 {
			handlerCode = result.Val.Get(1)
			handlerValue = result.Val.Get(3)
		}
		handlerResult, handlerErr := s.runServerVerbTask(0, "handle_uncaught_error", []types.Value{
			handlerCode,
			handlerMessage,
			handlerValue,
			types.NewList(stackValues),
			types.NewList(formattedValues),
		}, t.Owner, "", func(id int64) { s.BindCommandDiagnostic(id, t.Context.CommandDiagnostic) }, scope, true)
		if handlerErr == nil {
			handled = handlerResult.Flow == types.FlowSuspend || (handlerResult.Flow != types.FlowException && handlerResult.Val.Truthy())
		}
	}

	// Every uncaught task exception gets one log record, forked or not, and
	// whether or not a database hook handled it (including a failure of the hook
	// task itself). This record is Barn's own; what the player sees is below.
	s.logTraceback(t, result, stack, handled, attemptTicks, executedTicks)
	if !handled {
		// When a database's eval verb catches the error itself — e.g. Test.db
		// wraps results as {status, result} — the task completes normally and
		// never reaches this branch. Tick exhaustion keeps its friendlier line.
		if t.VerbName == "eval" && result.Reason == types.ExceptionReasonTickBudget {
			s.sendTaskLine(t.Owner, "Task ran out of ticks", t.Context.CommandDiagnostic)
		} else {
			result.CallStack = stack
			s.SendTracebackToPlayer(t.Owner, result, t.Context.CommandDiagnostic)
		}
	}
	// Clean up call stack after traceback has been sent
	t.ClearCallStack()
}

var sliceGatePool = sync.Pool{New: func() any { return new(sliceGate) }}

// sliceGate is one task slice's hold on the store's exclusive commit gate. A
// slice takes it when it can no longer afford to lose a commit and gives it
// back once that attempt's commit is decided.
type sliceGate struct {
	grant *commitgate.Grant // nil while the gate is not held
	// seq is the store's number for grant (Store.ExclusiveGrantSeq), valid
	// while grant is held.
	seq uint64
	// everHeld records that the slice held the gate at some point, for the
	// slow-slice log.
	everHeld bool
	// holds, when set, records each hold under key (the task verb and the
	// hold's cause), timed from heldSince.
	holds     *gateHoldStats
	key       gateHolderKey
	heldSince time.Time
	// tracked: diagnostics tracking was on when the slice began. Only then
	// does a hold take the tracked gate and record detail, whose key adds
	// the builtin.
	tracked bool
	// machine is the slice's VM, set at launch while tracked, so a hold can
	// count the ticks run under it.
	machine *vm.VM
	// detail is the current tracked hold's record; never set when untracked.
	detail *holdDetail
}

// holdDetail is what tracking records of one exclusive hold: its holder (the
// commitgate label requests queued behind it see; never written after the
// acquire), the VM's tick count when it was taken (or the attempt's starting
// ticks for a gate taken before the attempt ran), the acquire wait and what
// was in front of it.
type holdDetail struct {
	key            GateHolder
	ticksAtAcquire int64
	wait           time.Duration
	ahead          commitgate.Ahead
}

// GateHolder names the task verb that held the exclusive commit gate and why
// the slice took it: the verb that called an irreversible builtin
// ("#123:verb") and, for a tracked hold, that builtin, or one of the
// escalation causes below with no builtin.
type GateHolder struct {
	This    types.ObjID
	Verb    string
	Cause   string
	Builtin string
}

// label is how a holder appears to the requests queued behind it.
func (h GateHolder) label() string {
	if h.Builtin != "" {
		return fmt.Sprintf("#%d:%s by %s %s()", h.This, h.Verb, h.Cause, h.Builtin)
	}
	return fmt.Sprintf("#%d:%s by %s", h.This, h.Verb, h.Cause)
}

const (
	gateCauseRetryBudget   = "retry budget spent"
	gateCauseNotRestorable = "no restorable state"
	gateCauseWastedWork    = "wasted work"
)

// GateHold is the cumulative exclusive commit gate hold of one task verb and
// cause. Count, Total and Max are the holds and their durations, always
// counted. Holds of slices that began with diagnostics tracking on are rows of
// their own, also keyed by Builtin, and count the rest (Tracked is their
// number): Ticks sums the VM ticks the slices ran while holding.
// Wait, WaitMax and WaitHist (buckets bounded by dbstore.WallBoundsNS) are the
// acquire waits before each hold; DepthSum and DepthMax the queued requests
// ahead at each acquire; Ahead names who was in front (the exclusive owner and
// exclusive requests queued ahead, by label, "(unlabeled)" for an untracked
// one or the store's own checkpoint snapshot, plus "shared" for shared owners
// or requests), the first maxGateAhead labels, the rest (and requests past
// the gate's bounded look at its queue) counted in OtherAhead.
type GateHold struct {
	GateHolder
	Count      int64
	Total, Max time.Duration
	Tracked    int64
	Ticks      int64
	Wait       time.Duration
	WaitMax    time.Duration
	WaitHist   dbstore.WallHist
	DepthSum   int64
	DepthMax   int
	Ahead      []GateAheadCount
	OtherAhead int64
	// ahead is what Ahead is made from when reported, so recording a hold
	// formats nothing.
	ahead []gateAheadCount
}

// GateAheadCount counts the acquires that found Label in front of them.
type GateAheadCount struct {
	Label string
	N     int64
}

// gateAheadKind says what a gateAheadKey names.
type gateAheadKind uint8

const (
	aheadHolder gateAheadKind = iota
	aheadUnlabeled
	aheadShared
)

// gateAheadKey is who was in front of an acquire, unrendered: a labelled
// exclusive holder or request, an unlabeled one, or shared ones.
type gateAheadKey struct {
	kind   gateAheadKind
	holder GateHolder
}

func (k gateAheadKey) label() string {
	switch k.kind {
	case aheadHolder:
		return k.holder.label()
	case aheadShared:
		return "shared"
	default:
		return "(unlabeled)"
	}
}

type gateAheadCount struct {
	key gateAheadKey
	n   int64
}

// aheadKeyFor names an exclusive requester from its commitgate label: a
// tracked task slice's *GateHolder (its holdDetail's key, never written after
// the acquire), or nil for an untracked slice or the store's own.
func aheadKeyFor(label any) gateAheadKey {
	if h, ok := label.(*GateHolder); ok && h != nil {
		return gateAheadKey{kind: aheadHolder, holder: *h}
	}
	return gateAheadKey{kind: aheadUnlabeled}
}

// maxGateAhead bounds the labels GateHold.Ahead names; maxGateHolders bounds
// the holders counted separately, the rest counting into one overflow holder.
const (
	maxGateAhead   = 8
	maxGateHolders = 512
)

// gateHoldStats accumulates exclusive gate holds. It is touched only when a
// slice releases a gate it held. Untracked holds are keyed by task verb and
// cause only (holds), as they were before tracking existed: a fourth key
// field costs every release a string hash and compare. Tracked holds are also
// split by builtin (tracked).
type gateHoldStats struct {
	mu      sync.Mutex
	holds   map[gateHolderKey]*GateHold
	tracked map[GateHolder]*GateHold
}

// gateHolderKey is GateHolder without its builtin.
type gateHolderKey struct {
	This  types.ObjID
	Verb  string
	Cause string
}

// observe records an untracked hold under its task verb and cause.
func (h *gateHoldStats) observe(key gateHolderKey, held time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := h.holds[key]
	if entry == nil {
		entry = holdEntryLocked(&h.holds, key, gateHolderKey{This: types.ObjNothing, Verb: "(other holders)"}, func(k gateHolderKey) GateHolder {
			return GateHolder{This: k.This, Verb: k.Verb, Cause: k.Cause}
		})
	}
	entry.count(held)
}

// observeTracked records a tracked hold with its detail. Who was ahead is
// collected before the lock and rendered only when reported.
func (h *gateHoldStats) observeTracked(held time.Duration, d *holdDetail, ticks int64) {
	// The owner, at most MaxAheadLabels queued exclusive requests, and shared.
	var keys [commitgate.MaxAheadLabels + 2]gateAheadKey
	n := 0
	a := &d.ahead
	if a.HolderExclusive {
		keys[n], n = aheadKeyFor(a.Holder), n+1
	} else if a.SharedOwners > 0 {
		keys[n], n = gateAheadKey{kind: aheadShared}, n+1
	}
	for _, label := range a.Exclusive {
		keys[n], n = aheadKeyFor(label), n+1
	}
	if a.Shared > 0 {
		keys[n], n = gateAheadKey{kind: aheadShared}, n+1
	}
	other := int64(a.ExclusiveMore + a.Unscanned)
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := holdEntryLocked(&h.tracked, d.key, GateHolder{This: types.ObjNothing, Verb: "(other holders)"}, func(k GateHolder) GateHolder { return k })
	entry.count(held)
	entry.Tracked++
	entry.Ticks += max(ticks, 0)
	entry.Wait += d.wait
	entry.WaitMax = max(entry.WaitMax, d.wait)
	entry.WaitHist.Add(int64(d.wait))
	entry.DepthSum += int64(a.Depth)
	entry.DepthMax = max(entry.DepthMax, a.Depth)
	entry.OtherAhead += other
	for _, k := range keys[:n] {
		entry.addAhead(k)
	}
}

// holdEntryLocked returns key's entry in *m, or overflow's once
// maxGateHolders holders are counted there; holder names a new entry. The
// caller holds gateHoldStats.mu.
func holdEntryLocked[K comparable](m *map[K]*GateHold, key, overflow K, holder func(K) GateHolder) *GateHold {
	entry := (*m)[key]
	if entry != nil {
		return entry
	}
	if len(*m) >= maxGateHolders {
		key = overflow
		if entry = (*m)[key]; entry != nil {
			return entry
		}
	}
	entry = &GateHold{GateHolder: holder(key)}
	if *m == nil {
		*m = make(map[K]*GateHold)
	}
	(*m)[key] = entry
	return entry
}

func (g *GateHold) count(held time.Duration) {
	g.Count++
	g.Total += held
	g.Max = max(g.Max, held)
}

func (g *GateHold) addAhead(key gateAheadKey) {
	for i := range g.ahead {
		if g.ahead[i].key == key {
			g.ahead[i].n++
			return
		}
	}
	if len(g.ahead) >= maxGateAhead {
		g.OtherAhead++
		return
	}
	g.ahead = append(g.ahead, gateAheadCount{key: key, n: 1})
}

// ResetGateHolds forgets the holds recorded so far, starting a new window.
func (s *Runtime) ResetGateHolds() {
	s.gateHolds.mu.Lock()
	s.gateHolds.holds, s.gateHolds.tracked = nil, nil
	s.gateHolds.mu.Unlock()
}

// GateHolds returns the cumulative exclusive commit gate holds taken by task
// slices, one entry per task verb and cause (and builtin, for tracked holds),
// largest total first.
func (s *Runtime) GateHolds() []GateHold {
	s.gateHolds.mu.Lock()
	out := make([]GateHold, 0, len(s.gateHolds.holds)+len(s.gateHolds.tracked))
	for _, entry := range s.gateHolds.holds {
		out = append(out, *entry)
	}
	for _, entry := range s.gateHolds.tracked {
		copied := *entry
		copied.ahead = slices.Clone(entry.ahead)
		out = append(out, copied)
	}
	s.gateHolds.mu.Unlock()
	for i := range out {
		h := &out[i]
		h.Ahead = nil
		for _, a := range h.ahead {
			h.Ahead = append(h.Ahead, GateAheadCount{Label: a.key.label(), N: a.n})
		}
		h.ahead = nil
		slices.SortFunc(h.Ahead, func(a, b GateAheadCount) int {
			return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Label, b.Label))
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		if out[i].This != out[j].This {
			return out[i].This < out[j].This
		}
		if out[i].Verb != out[j].Verb {
			return out[i].Verb < out[j].Verb
		}
		if out[i].Cause != out[j].Cause {
			return out[i].Cause < out[j].Cause
		}
		return out[i].Builtin < out[j].Builtin
	})
	return out
}

func (g *sliceGate) held() bool { return g.grant != nil }

// heldSeq is the number of the grant held now, or 0.
func (g *sliceGate) heldSeq() uint64 {
	if g.grant == nil {
		return 0
	}
	return g.seq
}

// Tick bases for acquire: gateTicksFromVM counts a hold's ticks from the slice
// VM's ticks at the acquire; gateTicksAtLaunch from the VM's ticks when the
// attempt launches (attach), for a gate taken before the attempt runs.
const (
	gateTicksFromVM   = -1
	gateTicksAtLaunch = -2
)

// attach records, while tracked, the VM an attempt runs on, after its ticks
// are set for the attempt, so a hold can count the ticks run under it.
func (g *sliceGate) attach(machine *vm.VM) {
	if !g.tracked {
		return
	}
	g.machine = machine
	if g.detail != nil && g.detail.ticksAtAcquire == gateTicksAtLaunch {
		g.detail.ticksAtAcquire = machine.Ticks
	}
}

// acquire takes the gate and reports how long that took, whether or not it
// succeeded. The hold is recorded under cause and, while tracked, builtin (the
// irreversible builtin that made the slice take it, or empty), with its ticks
// counted from the slice VM's ticks now (gateTicksFromVM) or at the attempt's
// launch (gateTicksAtLaunch).
func (g *sliceGate) acquire(ctx context.Context, store *dbstore.Store, cause, builtin string, baseTicks int64) (time.Duration, error) {
	var detail *holdDetail
	var grant *commitgate.Grant
	var err error
	waitStart := time.Now()
	if g.tracked {
		// The record is the commitgate label too: requests queued behind this
		// one see the hold as it was taken, rendered only if reported.
		detail = &holdDetail{key: GateHolder{This: g.key.This, Verb: g.key.Verb, Cause: cause, Builtin: builtin}, ticksAtAcquire: baseTicks}
		grant, err = store.AcquireExclusiveTracked(ctx, &detail.key)
	} else {
		grant, err = store.AcquireExclusive(ctx)
	}
	wait := time.Since(waitStart)
	if err != nil {
		return wait, err
	}
	g.key.Cause = cause
	g.grant = grant
	g.seq = store.ExclusiveGrantSeq()
	g.everHeld = true
	g.heldSince = time.Now()
	if detail != nil {
		g.detail = detail
		detail.wait, detail.ahead = wait, grant.Ahead()
		if baseTicks == gateTicksFromVM {
			detail.ticksAtAcquire = 0
			if g.machine != nil {
				detail.ticksAtAcquire = g.machine.Ticks
			}
		}
	}
	return wait, nil
}

// renewUnderGate is the irreversible-effect boundary once gate is held: it
// binds ctx's transaction to the hold, validates every read so far, publishes
// the writes so far and moves ctx onto a fresh transaction under the hold
// (StoreTxn.CommitAndRenewCarryingReads). On failure ctx keeps its
// transaction. A write publication hands off created forks. Even a read-only
// success releases earlier effects before the irreversible operation proceeds.
func (s *Runtime) renewUnderGate(ctx *task.Context, st *task.State, gate *sliceGate) (publishedWrites bool, errCode types.ErrorCode) {
	gate.bind(ctx.StoreTxn)
	next, publishedWrites, errCode := ctx.StoreTxn.CommitAndRenewCarryingReads()
	if errCode != types.E_NONE {
		return false, errCode
	}
	ctx.StoreTxn = next
	if publishedWrites {
		st.CreatedForks = nil
	}
	builtins.FlushPendingEffects(s.session.NewExecution(ctx, st))
	return publishedWrites, types.E_NONE
}

// bind lets txn commit under this slice's own exclusive hold, where taking
// the shared gate would deadlock.
func (g *sliceGate) bind(txn *dbstore.StoreTxn) {
	txn.BindExclusiveGrant(g.grant)
}

// release hands the gate back and re-arms the shared gate on txn. It does
// nothing when the gate is not held.
func (g *sliceGate) release(txn *dbstore.StoreTxn) {
	if g.grant == nil {
		return
	}
	txn.ClearCommitGateExemption()
	g.drop()
}

// drop hands the gate back without touching any transaction.
func (g *sliceGate) drop() {
	if g.grant == nil {
		return
	}
	g.grant.Release()
	g.grant = nil
	d := g.detail
	if d == nil {
		// Untracked: detail was never set, so nothing to clear.
		if g.holds != nil {
			g.holds.observe(g.key, time.Since(g.heldSince))
		}
		return
	}
	g.detail = nil
	if g.holds == nil {
		return
	}
	var ticks int64
	if g.machine != nil && d.ticksAtAcquire >= 0 {
		ticks = g.machine.Ticks - d.ticksAtAcquire
	}
	g.holds.observeTracked(time.Since(g.heldSince), d, ticks)
}

type taskRetryState struct {
	canRetry bool
	// rebuildVM restores a continuation or reconstructs a fork's first run.
	// A fresh task simply reruns its immutable Program.
	rebuildVM  func() *vm.VM
	saved      task.RetrySnapshot
	context    task.Context
	hasContext bool
}

// taskIsConflictRetryable admits fresh programs and yielded continuations to
// optimistic batches. A continuation's checkpoint restores only the current,
// unpublished slice against the winner's committed writes.
//
// The runtime's own retry decision is wider than this scheduling predicate: a
// forked task that has not yet run is also re-executable (forkFirstRunRebuilder),
// but it keeps its solo batch here so co-scheduling behaviour is unchanged.
func taskIsConflictRetryable(t *Task) bool {
	if t == nil {
		return false
	}
	if saved := t.VM(); saved != nil {
		return saved.IsYielded()
	}
	return !t.IsForked && t.ForkInfo == nil && t.Program != nil
}

// forkLane identifies the forks of one verb on one object.
type forkLane struct {
	this types.ObjID
	verb string
}

// forkFirstRunLane narrows the solo batch of a fork's first run. Forks of one
// verb on one object contend on that object's state (a scheduler's worker pool
// all rewrite its queue), so running them together only repeats their slices,
// and they run one at a time. Forks of unrelated verbs are as independent as
// the commands that made them, and a first run that does lose a commit is
// rebuilt (forkFirstRunRebuilder).
//
// A fork that a player's unfinished command made runs in a lane of its own.
// That command's next slice waits for the fork's first one
// (task.State.PendingReadier), as Toast runs a task forked with no delay
// before the slice that forked it resumes; in a shared lane it also waited for
// every sibling queued ahead. Toast runs each forked task when its time comes,
// whatever its siblings do. Mongoose's $events:_enqueue forks one delivery per
// announcing task and every say announces, so at 16 players one delivery that
// kept losing commits held the lane for seconds while the waiting says timed
// out. Background forks keep the shared lane: Mongoose #9655:arm timers firing
// side by side raised 1-player aborts from 1% to 8-10% and wasted seconds of
// slot time.
//
// The scheduler asks this for every ready task on every scan, so it must not
// extract the fork body: CreateForkedTask already refused a fork without one.
func forkFirstRunLane(t *Task) any {
	if t == nil || !t.IsForked || t.ForkInfo == nil {
		return nil
	}
	if saved := t.VM(); saved == nil || saved.IsYielded() {
		return nil
	}
	if readier := t.Readier(); readier != nil && readier.FromCommand {
		if state := readier.GetState(); state != task.TaskCompleted && state != task.TaskKilled {
			return t
		}
	}
	return forkLane{this: t.ForkInfo.ThisObj, verb: t.ForkInfo.Verb}
}

// forkFirstRunRebuilder returns a constructor for the pre-configured VM of a
// forked task that has not yet run, or nil when t is not such a task. A forked
// first run is as re-executable as a fresh task: its VM is a pure function of
// t.ForkInfo, and nothing it does before a lost commit is published. Yielded
// children instead use an in-memory continuation checkpoint. Without this,
// every `fork (0) ... endfork` body that lost a
// commit surfaced a frameless E_INVARG to MOO code (issue #296).
func (s *Runtime) forkFirstRunRebuilder(t *Task, ticks int64) func() *vm.VM {
	if t == nil || !t.IsForked || t.ForkInfo == nil {
		return nil
	}
	saved := t.VM()
	if saved == nil || saved.IsYielded() {
		return nil
	}
	forkProg := vm.ForkBodyProgram(t.ForkInfo)
	if forkProg == nil {
		return nil
	}
	forkInfo := t.ForkInfo
	taskID := t.ID
	return func() *vm.VM {
		child := vm.NewForkVM(s.store, s.session, taskID, forkInfo, forkProg, ticks)
		child.Task = &t.State
		return child
	}
}

func (s *Runtime) captureTaskRetryState(t *Task) taskRetryState {
	if t == nil {
		return taskRetryState{}
	}
	saved := t.RetryStateSnapshot()
	state := taskRetryState{
		canRetry: taskIsConflictRetryable(t),
		saved:    saved,
	}
	if saved.Context != nil {
		state.context = *saved.Context
		state.hasContext = true
		state.context.StoreTxn = state.context.Store.DirectTxn()
		state.context.PendingEffects = nil
		// The boundary callback belongs to the original attempt.
		state.context.BeforeIrreversibleEffect = nil
		state.saved.Context = nil
	}
	if machine := t.VM(); machine != nil && machine.IsYielded() {
		checkpoint := machine.CheckpointForRetry()
		checkpoint.RetainWakeValue(saved.WakeValue)
		state.rebuildVM = func() *vm.VM { checkpoint.Restore(machine); return machine }
	} else if rebuild := s.forkFirstRunRebuilder(t, saved.TicksLimit); rebuild != nil {
		state.canRetry = true
		state.rebuildVM = rebuild
	}
	return state
}

func (state *taskRetryState) restore(t *Task) {
	if t == nil || !state.canRetry {
		return
	}
	if state.rebuildVM != nil {
		t.SetVM(state.rebuildVM())
	} else {
		t.SetVM(nil)
	}
	saved := state.saved
	if state.hasContext {
		ctx := state.context
		ctx.TaskID = t.ID
		saved.Context = &ctx
	}
	t.RestoreRetryState(saved)
}

func (s *Runtime) callTaskTimeoutHook(t *Task, scope *admission.Scope, stack []types.ActivationFrame, resource string) bool {
	stackValues := make([]types.Value, 0, len(stack))
	for i := len(stack) - 1; i >= 0; i-- {
		stackValues = append(stackValues, stack[i].ToList(true, s.session.IncludeRTVars(t.Context)))
	}
	traceLines := task.FormatTraceback(stack, "Task ran out of "+resource)
	traceValues := make([]types.Value, 0, len(traceLines))
	for _, line := range traceLines {
		traceValues = append(traceValues, types.NewStr(line))
	}
	result, err := s.runServerVerbTask(0, "handle_task_timeout", []types.Value{
		types.NewStr(resource),
		types.NewList(stackValues),
		types.NewList(traceValues),
	}, t.Owner, "", func(id int64) { s.BindCommandDiagnostic(id, t.Context.CommandDiagnostic) }, scope, true)
	return err == nil && (result.Flow == types.FlowSuspend || (result.Flow != types.FlowException && result.Val.Truthy()))
}

func (s *Runtime) sendTaskLine(player types.ObjID, line string, diagnostic *metrics.Command) {
	if s.taskLineSender != nil {
		s.taskLineSender(player, line, diagnostic)
	}
}

func (s *Runtime) discardCreatedForks(parent *Task) {
	if parent == nil || len(parent.CreatedForks) == 0 {
		return
	}
	created := append([]int64(nil), parent.CreatedForks...)
	parent.CreatedForks = nil

	for _, id := range created {
		// Recovery can interrupt the slice after its store commit but before
		// the runtime clears CreatedForks. The published row owns the child.
		if _, published := s.store.TaskRow(id); published {
			continue
		}
		if child := s.taskManager.GetTask(id); child != nil {
			child.Kill()
			s.taskManager.RemoveTaskIf(id, child)
		}
	}
}

// drainForks handles FlowFork yields from the VM by creating child tasks
// and resuming the parent until no more forks are pending.
func (s *Runtime) drainForks(t *task.State, bcVM *vm.VM, result types.Result) types.Result {
	for result.Flow == types.FlowFork {
		if tape := bcVM.Context.ReplayTape; tape != nil {
			tape.Refuse("forked child")
			if tape.Playback {
				return types.Err(types.E_INVARG)
			}
		}
		var childID int64
		if result.ForkInfo != nil {
			ctx := bcVM.Context
			if !s.taskManager.withBackgroundQueueSlot(ctx.StoreTxn, ctx.Programmer, func() {
				childID = s.CreateForkedTask(t, result.ForkInfo)
			}) {
				bcVM.RejectFork(types.E_QUOTA)
				result = bcVM.Resume()
				continue
			}
		}
		bcVM.SetForkResult(childID)
		result = bcVM.Resume()
	}
	return result
}

// ExecuteVerbTaskSync creates and immediately runs a command verb task on the runtime goroutine.
func (s *Runtime) ExecuteVerbTaskSync(player types.ObjID, match *command.VerbMatch, cmd *command.ParsedCommand, outputSuffix string) error {
	return s.ExecuteVerbTaskSyncWithStart(player, match, cmd, outputSuffix, nil)
}

// ExecuteVerbTaskSyncWithStart is ExecuteVerbTaskSync with a hook invoked after
// the task is registered and before any of its code runs.
func (s *Runtime) ExecuteVerbTaskSyncWithStart(player types.ObjID, match *command.VerbMatch, cmd *command.ParsedCommand, outputSuffix string, onStart func(int64)) error {
	scope, admissionErr := s.enterInput(player, false)
	if admissionErr != nil {
		return admissionErr
	}
	defer scope.Finish()
	program, diagnostics := s.registry.Compiler().CompileMOOWithKey(match.Verb.Code, match.Verb.CodeKey)
	if len(diagnostics) > 0 {
		return fmt.Errorf("verb compile error: %s", diagnostics[0].Error())
	}
	taskID := s.newTaskID()
	ticks, seconds := foregroundTaskLimits(s.store)
	t := NewTaskFull(taskID, player, program, ticks, seconds)
	s.populateContextDependencies(t.Context)
	t.StartTime = time.Now()
	t.Programmer = match.Verb.Owner
	t.Context.Programmer = match.Verb.Owner
	t.Context.IsWizard = s.isWizard(match.Verb.Owner)

	t.VerbName = cmd.Verb
	t.launchVerb = launchMetadataFor(match.Verb)
	t.VerbLoc = match.VerbLoc
	t.This = match.This
	t.Caller = player
	t.Argstr = cmd.Argstr
	t.Args = cmd.Args
	t.Dobjstr = cmd.Dobjstr
	t.Dobj = cmd.Dobj
	t.Prepstr = cmd.Prepstr
	t.Iobjstr = cmd.Iobjstr
	t.Iobj = cmd.Iobj
	t.SetCommandOutputSuffix(outputSuffix)
	t.FromCommand = true
	t.ForkCreator = s
	if s.replayDir != "" {
		t.replayStart = &replayStart{
			ID: taskID, Ticks: ticks, Player: player, Programmer: t.Programmer, This: t.This,
			VerbLoc: t.VerbLoc, Caller: t.Caller, Dobj: t.Dobj, Iobj: t.Iobj, Verb: t.VerbName,
			Argstr: t.Argstr, Dobjstr: t.Dobjstr, Prepstr: t.Prepstr, Iobjstr: t.Iobjstr, Args: t.Args,
			Source: match.Verb.Code, Names: match.Verb.Names, Wizard: t.Context.IsWizard, Debug: t.launchVerb.debug,
		}
	}

	// Register task
	t.SetState(task.TaskQueued)
	s.taskManager.RegisterTask(t)
	if onStart != nil {
		onStart(t.ID)
	}

	// Run synchronously on the runtime goroutine.
	_, err := s.runTaskAdmitted(t, scope, true)
	s.settleTaskResult(t, err)
	return err
}
