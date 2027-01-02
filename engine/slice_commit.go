package engine

import (
	"log/slog"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Every execution that commits, a task slice (runSliceAttempt) or a server hook
// (callVerbAttempt), runs each attempt through the methods here, in this order:
// takeGate when the attempt may not lose, openAttempt, the VM, publish, deliver,
// returnAttempt, and the gate's release.

// attemptOutcome is how an attempt ended.
type attemptOutcome uint8

const (
	// attemptCommitted: the attempt's work is published.
	attemptCommitted attemptOutcome = iota
	// attemptFailed: nothing more is published and the result is the error.
	attemptFailed
	// attemptLost: nothing is published and the attempt can run again.
	attemptLost
	// attemptCanceled: the runtime or a kill stopped the attempt at a boundary.
	attemptCanceled
	// attemptKilled: kill_task() of this task committed during the attempt.
	attemptKilled
)

// takeGate takes the exclusive commit gate before an attempt's snapshot, so
// nothing the attempt reads can be stale and its commit cannot lose.
func (slice *taskSliceExecution) takeGate(cause string) error {
	t := slice.task
	t.doing.Store(doingWaitGate)
	wait, err := slice.gate.acquire(slice.taskCtx, slice.runtime.store, cause, "", gateTicksAtLaunch)
	t.doing.Store(doingRun)
	metrics.ObserveRuntime(metrics.CommitGate, slice.id, wait, 0)
	slice.scope.Waited(wait)
	if err != nil {
		return err
	}
	slice.timeline.noteGate(slice.gate.detail, wait)
	return nil
}

// openAttempt begins the attempt's snapshot on ctx. readOnly predicts that the
// attempt writes nothing.
func (slice *taskSliceExecution) openAttempt(ctx *task.Context, readOnly bool) {
	s, t := slice.runtime, slice.task
	slice.executionCtx = ctx
	slice.startTxn = s.store.BeginRuntimeSnapshot(readOnly)
	ctx.StoreTxn = slice.startTxn
	ctx.StoreTxn.BindCommitControl(&slice.commitControl)
	ctx.StoreTxn.SetConflictOrigin(t.VerbLoc, slice.attempt+1)
	ctx.StoreTxn.SetConflictTask(t.ID)
	if slice.gate.held() {
		// Snapshot taken while holding the gate exclusively: no ordinary commit
		// can interleave before this attempt's own commit, so it cannot lose
		// validation to one. The txn must skip the shared gate or it would
		// deadlock against our own exclusive hold.
		slice.gate.bind(ctx.StoreTxn)
	}
	ctx.LiveStoreMutated = false
	ctx.IrreversibleSideEffect = false
	ctx.ConflictRetryRequested = false
	ctx.RuntimeOptions = s.options
}

// discard drops what an attempt that did not commit would have published.
func (slice *taskSliceExecution) discard() {
	s, t := slice.runtime, slice.task
	s.discardCreatedForks(t)
	builtins.DiscardPendingEffects(s.session.NewExecution(slice.executionCtx, &t.State))
}

func (slice *taskSliceExecution) noteLoss(elapsed time.Duration, ticks int64) {
	slice.rerunTicks += ticks
	slice.rerunVMWall += elapsed
	slice.lostAttemptTicks = ticks
	// Phase A: count each actual conflict retry (observation-only).
	slice.runtime.store.NoteCommitRetry()
}

// publish commits the attempt's transaction with the task's own row, when it
// has one, and answers a lost commit. *result becomes the error of an attempt
// that failed; on attemptLost, attemptCanceled and attemptKilled its forks and
// deferred effects are already dropped.
func (slice *taskSliceExecution) publish(result *types.Result, ownRow dbstore.TaskRow, hasOwnRow bool, elapsed time.Duration, ticks int64) attemptOutcome {
	s, t, ctx := slice.runtime, slice.task, slice.executionCtx
	gate, tl, waits, id := &slice.gate, slice.timeline, slice.waits, slice.id
	if ctx.ConflictRetryRequested {
		// Discard the unpublished attempt on cancellation. On validation loss
		// the first irreversible effect has not run, so retry. Release the gate
		// before any retry, which may commit before it reaches its own boundary.
		ctx.ConflictRetryRequested = false
		canceled := slice.taskCtx.Err() != nil
		if canceled {
			tl.endAttempt("canceled-at-boundary", elapsed, ticks, ctx.StoreTxn, waits)
		} else {
			metrics.ObserveRuntime(metrics.RetryWaste, id, elapsed, ticks)
			ctx.StoreTxn.NoteDiscardedAttempt(ticks)
			tl.endAttempt("lost-at-boundary", elapsed, ticks, ctx.StoreTxn, waits)
		}
		gate.release(ctx.StoreTxn)
		slice.discard()
		if canceled {
			return attemptCanceled
		}
		if !ctx.StoreTxn.ReadOnlyFallback() {
			slice.noteLoss(elapsed, ticks)
		}
		return attemptLost
	}

	if hasOwnRow {
		// Only a renewal can need a new published observation. The original
		// transaction already validates its first read at commit.
		row, staged := ctx.StoreTxn.StagedTaskRow(t.ID)
		if ctx.StoreTxn != slice.startTxn && !staged {
			row, _ = s.readOwnRow(t, ctx.StoreTxn)
		}
		if row.Status == dbstore.TaskRowKilled {
			slice.discard()
			return attemptKilled
		}
		ctx.StoreTxn.StageTaskRow(t.ID, ownEndRow(t, ownRow, *result))
		if result.Flow == types.FlowSuspend {
			s.stageSuspended(t, ctx.StoreTxn, slice.bcVM)
		}
	}
	if !ctx.StoreTxn.HasWrites() && result.Flow != types.FlowAbortAttempt {
		return attemptCommitted
	}
	if result.Flow == types.FlowSuspend {
		ctx.StoreTxn.SetConflictCommitPoint(dbstore.CommitSuspend)
	}
	t.doing.Store(doingCommit)
	errCode := ctx.StoreTxn.Commit()
	t.doing.Store(doingRun)
	if errCode != types.E_NONE {
		if ctx.StoreTxn.ReadOnlyFallback() {
			slice.discard()
			return attemptLost
		}
		if hasOwnRow && ctx.StoreTxn.ValidationFailed() && s.ownRowKilled(t) {
			// kill_task() of this task committed during the slice: it stops
			// here, publishing nothing.
			slice.discard()
			return attemptKilled
		}
		// A conflict surfaces as E_INVARG (a read-set version moved) OR E_INVIND (a
		// read-set object was recycled/renumbered out from under us since the
		// snapshot). Both set validationFail, and only the read-set validators set
		// it, so gating on ValidationFailed() plus these two codes retries exactly
		// the conflict cases — never a genuine execution-time E_INVIND (that never
		// sets validationFail). Re-running reproduces the correct builtin-level
		// error deterministically. Without the E_INVIND arm, a create-under-P racing
		// a recycle-of-P would surface a raw E_INVIND no serial ordering produces.
		if (errCode == types.E_INVARG || errCode == types.E_INVIND) && ctx.StoreTxn.ValidationFailed() && !ctx.LiveStoreMutated && !ctx.IrreversibleSideEffect && slice.retryState.canRetry && slice.attempt < maxConflictRetryAttempts {
			metrics.ObserveRuntime(metrics.RetryWaste, id, elapsed, ticks)
			ctx.StoreTxn.NoteDiscardedAttempt(ticks)
			tl.endAttempt("lost", elapsed, ticks, ctx.StoreTxn, waits)
			slice.noteLoss(elapsed, ticks)
			if isolationprobe.Fault("pending-effect-retry") {
				// Elle build only: publish the lost attempt's deferred effects
				// (the Jepsen effects lane's negative control).
				s.discardCreatedForks(t)
				builtins.FlushPendingEffects(s.session.NewExecution(ctx, &t.State))
			} else {
				slice.discard()
			}
			if debugRetry {
				slog.Warn("DEBUG-RETRY",
					slog.Int64("task_id", t.ID),
					slog.String("verb", t.VerbName),
					slog.Int64("this", int64(t.This)),
					slog.Int64("player", int64(t.Owner)),
					slog.Int("attempt", slice.attempt),
					slog.String("error", types.NewErr(errCode).String()))
			}
			return attemptLost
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
				slog.Bool("retryable_task", slice.retryState.canRetry),
				slog.Bool("live_store_mutated", ctx.LiveStoreMutated),
				slog.Bool("irreversible_side_effect", ctx.IrreversibleSideEffect),
				slog.Int("attempt", slice.attempt),
				slog.String("stale_reads", ctx.StoreTxn.StaleReads(8)))
		}
		*result = types.Err(errCode)
		isolationprobe.MarkFailed(ctx)
		return attemptFailed
	}
	if hasOwnRow && result.Flow != types.FlowSuspend {
		t.rowFinished.Store(true)
	}
	return attemptCommitted
}

// deliver ends the attempt's transaction and hands on, or drops, its forks and
// deferred effects.
func (slice *taskSliceExecution) deliver(committed bool) {
	s, t, ctx := slice.runtime, slice.task, slice.executionCtx
	if committed {
		ctx.StoreTxn.RecordStaged()
	}
	// Replay uses captured effect inputs, not this attempt's read cache. Release
	// its timestamp before blocked output can hold back the history floor.
	ctx.StoreTxn.Release()
	slice.releaseRetry()
	if !committed {
		slice.discard()
		return
	}
	t.CreatedForks = nil
	builtins.FlushPendingEffects(s.session.NewExecution(ctx, &t.State))
}
