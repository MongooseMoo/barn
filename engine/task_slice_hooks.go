package engine

import (
	"fmt"
	"log/slog"

	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

func (slice *taskSliceExecution) releaseRetry() {
	slice.commitControl.Retry.Release()
	slice.commitControl.Retry = nil
}

func (slice *taskSliceExecution) beforeIrreversibleEffect(builtin string) bool {
	slice.releaseRetry()
	s, t, ctx, gate := slice.runtime, slice.task, slice.executionCtx, &slice.gate
	if t.playback != nil {
		t.playback.tape.Refuse("external effects")
		return true
	}
	if gate.held() {
		return false
	}
	if ctx.StoreTxn.RequireReadTracking() {
		ctx.ConflictRetryRequested = true
		return true
	}
	// The running frame is the verb that called the irreversible builtin.
	t.doing.Store(doingWaitGate)
	defer t.doing.Store(doingRun)
	gateWait, err := gate.acquire(slice.taskCtx, s.store, fmt.Sprintf("#%d:%s", ctx.ThisObj, ctx.Verb), builtin, gateTicksFromVM)
	metrics.ObserveRuntime(metrics.CommitGate, slice.id, gateWait, 0)
	if err != nil {
		ctx.ConflictRetryRequested = true
		return true
	}
	slice.scope.Waited(gateWait)
	slice.timeline.noteGate(gate.detail, gateWait)
	// For the census: the wait sits between the attempt's reads and the
	// boundary's validation, and the boundary is where it validates next.
	ctx.StoreTxn.NoteCommitGateWait(gateWait)
	ctx.StoreTxn.NoteBoundary(builtin)
	canRerun := slice.retryState.canRetry && !ctx.LiveStoreMutated && slice.attempt < maxConflictRetryAttempts
	t.doing.Store(doingCommit)
	publishedWrites, errCode := s.renewUnderGate(ctx, &t.State, gate)
	slog.Debug("irreversible-effect boundary",
		slog.Int64("task_id", t.ID), slog.String("verb", t.VerbName),
		slog.Duration("gate_wait", gateWait),
		slog.String("renew", types.NewErr(errCode).String()),
		slog.Bool("published_writes", publishedWrites),
		slog.Bool("can_rerun", canRerun), slog.Int("attempt", slice.attempt))
	// A validation loss with the effect still ahead is answered by re-running;
	// any other failure is left for the final commit to surface.
	if errCode != types.E_NONE && ctx.StoreTxn.ValidationFailed() && canRerun {
		ctx.ConflictRetryRequested = true
		return true
	}
	return false
}

// A root slice lends its reservation at tick checkpoints while others wait,
// and parks there while a deferred sweep walks it (parkForGC). Never while
// escalated: a readmission-waiting task holding the exclusive commit gate
// would deadlock every admitted committer, and a sweep's :recycle hooks
// commit. A borrowed scope is its owner's to lend.
func (slice *taskSliceExecution) preemptVM(machine *vm.VM) {
	if slice.gate.held() {
		return
	}
	if slice.commitControl.Retry != nil {
		if !slice.runtime.gcHandshake.Load() || !slice.runtime.sweepMayInterruptRetry() {
			return
		}
		// An expensive retry can outlast the handshake. Let writers that
		// wait on its keys reach their own checkpoints before we park.
		// This only drops priority. The attempt still validates every read.
		slice.releaseRetry()
	}
	t := slice.task
	if parked := slice.runtime.parkForGC(t.ID, machine); parked > 0 {
		slice.scope.ExcludeWait(parked)
	}
	if slice.ownsScope {
		t.doing.Store(doingWaitTurn)
		wait := slice.scope.Yield(func() func() {
			resumeClock := t.PauseCPUExecution()
			resumeGC := slice.runtime.yieldForGC(t.ID, machine)
			return func() {
				resumeGC()
				resumeClock()
			}
		})
		t.doing.Store(doingRun)
		if wait > 0 {
			metrics.ObserveRuntime(metrics.Readmission, slice.id, wait, 0)
			slice.timeline.noteReadmission(wait)
		}
	}
	// The census checks after the yield so it sees commits that landed there.
	if tx := slice.executionCtx.StoreTxn; tx != nil {
		tx.NoteSupersededHotRead()
	}
}
