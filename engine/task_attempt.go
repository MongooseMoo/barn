package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// taskSliceExecution carries the execution lease's state across attempts.
// The slice owns the cleanup; an attempt can replace its context and VM.
type taskSliceExecution struct {
	taskCtx              context.Context
	scope                *admission.Scope
	ownsScope            bool
	completion           *taskCompletion
	started, execReadyAt time.Time
	id                   metrics.Identity
	timeline             *taskTimeline
	waits                *attemptWaits
	gate                 *sliceGate
	retryState           taskRetryState

	executionCtx *task.Context
	bcVM         *vm.VM
	// retiredVM is released once the execution lease is.
	retiredVM                      *vm.VM
	sliceEntryTicks, executedTicks int64
	// rerunTicks counts discarded work; lostAttemptTicks counts the last loss.
	rerunTicks, lostAttemptTicks int64
	rerunVMWall                  time.Duration
}

// runSliceAttempt evaluates, validates, and either finishes this slice or
// discards an attempt before the caller starts the next one.
func (s *Runtime) runSliceAttempt(t *Task, slice *taskSliceExecution, attempt int) (retry bool, err error) {
	taskCtx, scope, ownsScope := slice.taskCtx, slice.scope, slice.ownsScope
	started, execReadyAt := slice.started, slice.execReadyAt
	id, tl, waits, gate := slice.id, slice.timeline, slice.waits, slice.gate
	retryState, completion := slice.retryState, slice.completion
	// A commit yield is the slice's ending; only the attempt that ends it says
	// whether it was one (builtinYin marks it).
	t.TakeCommitYield()
	if err := taskCtx.Err(); err != nil {
		t.SetState(task.TaskKilled)
		return false, err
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
	wastedWork := (t.IsForked && slice.lostAttemptTicks >= escalateAfterWastedTicks) ||
		(t.FromCommand && (slice.rerunTicks >= escalateAfterCommandRetryTicks || slice.rerunVMWall >= escalateAfterCommandRetryWall))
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
			return false, err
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
		slice.retryState.restore(t)
		// A failed attempt may have recorded a logical suspend before its
		// transaction conflict was detected. The physical lease remains held,
		// while the retry begins a fresh logical running slice.
		s.mu.Lock()
		started := t.StartExecution()
		s.mu.Unlock()
		if !started {
			return false, context.Canceled
		}
	}

	ctx := t.ContextValue()
	if ctx == nil {
		t.SetState(task.TaskKilled)
		return false, errors.New("task has no context")
	}
	if slice.executionCtx != ctx {
		if slice.executionCtx != nil {
			slice.executionCtx.BeforeIrreversibleEffect = nil
			s.releaseExecutionContext(slice.executionCtx, t.ID)
		}
		s.acquireExecutionContext(ctx, t.ID)
		slice.executionCtx = ctx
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
		return false, context.Canceled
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
		slice.sliceEntryTicks = savedVM.Ticks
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
	slice.bcVM, result, launchErr = s.launchSlice(t, ctx, slice.bcVM, preempt, attempt, slice.sliceEntryTicks, started, execReadyAt, &lagInfo, gate)
	vmElapsed := time.Since(vmStarted)
	if launchErr == nil {
		t.Result = result
		// Handle fork yields: create child tasks and resume parent. The parent
		// runs on after each fork here, so the attempt's ticks are read after.
		result = s.drainForks(&t.State, slice.bcVM, result)
		t.Result = result
	}
	var attemptTicks int64
	if slice.bcVM != nil {
		attemptTicks = max(slice.bcVM.Ticks-slice.sliceEntryTicks, 0)
	}
	slice.executedTicks += attemptTicks
	metrics.ObserveRuntime(metrics.VMAttempt, id, vmElapsed, attemptTicks)
	if launchErr != nil {
		return false, launchErr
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
		return false, nil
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
			return false, cancelErr
		}
		slice.rerunTicks += attemptTicks
		slice.rerunVMWall += vmElapsed
		slice.lostAttemptTicks = attemptTicks
		s.store.NoteCommitRetry()
		return true, nil
	}

	if hasOwnRow {
		// Read the row again: a commit boundary inside the slice started a new
		// transaction, which has not read it. A kill_task() that committed since
		// the slice began stops the task here, publishing nothing.
		if row, ok := s.readOwnRow(t, ctx.StoreTxn); ok && row.Status == dbstore.TaskRowKilled {
			s.discardCreatedForks(t)
			builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
			t.Kill()
			return false, context.Canceled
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
				return false, context.Canceled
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
				slice.rerunTicks += attemptTicks
				slice.rerunVMWall += vmElapsed
				slice.lostAttemptTicks = attemptTicks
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
				return true, nil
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
	s.store.NoteSliceAttempts(dbstore.ConflictLabel{Obj: t.VerbLoc, Verb: t.VerbName}, attempt+1, slice.executedTicks, slice.rerunTicks)
	if s.replayDir != "" {
		s.captureReplay(t, ctx, capture, result, attemptTicks, committed, len(t.CreatedForks) != 0)
		ctx.ReplayTape = nil
		if capture != nil {
			capture.txn.StopTracingReplayReads()
		}
	}
	slice.bcVM.ReleaseRetryCheckpoint()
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
		s.settleCompletedTaskFinalizations(ctx, slice.bcVM, anonGCFloor, s.store.AnonCreationCount() != anonFloor, committed, nil)
		t.SetState(task.TaskKilled)
		t.SetVM(nil)
		slice.retiredVM = slice.bcVM
		return false, taskCtx.Err()
	default:
	}

	if committed {
		s.reportLaggingTask(t, scope, result, vmElapsed, lagInfo)
	}

	// Handle suspend
	if result.Flow == types.FlowSuspend {
		isolationprobe.Note("suspend")
		s.handOffSuspended(t, ctx, slice.bcVM, anonGCFloor, anonFloor, commitGrantSeq)
		return false, nil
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
		s.reportUncaughtException(t, scope, result, attemptTicks, slice.executedTicks)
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
	s.settleCompletedTaskFinalizations(ctx, slice.bcVM, anonGCFloor, s.store.AnonCreationCount() != anonFloor, committed, finalize)
	s.recycleConfinedDead(ctx, finalize.deadValues())

	t.SetVM(nil)
	slice.retiredVM = slice.bcVM

	return false, nil
}
