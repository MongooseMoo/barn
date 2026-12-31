package engine

import (
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

func (slice *taskSliceExecution) bindVM(machine *vm.VM) {
	machine.Preempt = slice.preempt
	slice.machine = machine
	if slice.retryState.canRetry && slice.task.playback == nil && slice.attempt < maxConflictRetryAttempts {
		machine.ExternalIO = slice
	}
}

// BeginExternalIO runs only on a checkpointable VM, before the first
// irreversible operation in a builtin. Like a suspend, this publishes the
// entire prefix and hands off its forks. A failed prefix never enters I/O.
func (slice *taskSliceExecution) BeginExternalIO(builtin string) bool {
	ctx, s, t := slice.executionCtx, slice.runtime, slice.task
	slice.releaseRetry()
	tx := ctx.StoreTxn
	if builtin == "sqlite_execute" || builtin == "sqlite_query" {
		t.doing.Store(doingWaitRetry)
		err := tx.WaitForDatabaseRetries()
		t.doing.Store(doingRun)
		if err != nil {
			ctx.ConflictRetryRequested = true
			return false
		}
	}
	// A kill could have landed during the preceding I/O. Register the
	// task's row in each new prefix, just as we do at slice entry.
	row, ok := s.readOwnRow(t, tx)
	if slice.taskCtx.Err() != nil || ok && row.Status == dbstore.TaskRowKilled {
		ctx.ConflictRetryRequested = true
		return false
	}
	tx.NoteBoundary(builtin)
	if ok {
		s.stageInterrupted(t, tx, slice.machine)
	}
	if ec := tx.CommitPrefix(); ec != types.E_NONE {
		ctx.ConflictRetryRequested = tx.ValidationFailed() || slice.taskCtx.Err() != nil
		return false
	}
	slice.gate.release(tx)
	tx.SetConflictSiteFunc(nil)
	tx.Release()
	ctx.StoreTxn = s.store.DirectTxn()
	t.CreatedForks = nil
	builtins.FlushPendingEffects(s.session.NewExecution(ctx, &t.State))
	return true
}

// EndExternalIO takes the first snapshot after the operation returns. Do
// this even for a suspend or an uncaught error: the task still owns its row.
func (slice *taskSliceExecution) EndExternalIO(machine *vm.VM) {
	ctx, s := slice.executionCtx, slice.runtime
	ctx.StoreTxn = slice.startTxn.BeginSliceRenewal()
	ctx.StoreTxn.BindCommitControl(&slice.commitControl)
	ctx.StoreTxn.SetConflictOrigin(slice.task.VerbLoc, slice.attempt+1)
	ctx.StoreTxn.SetConflictTask(slice.task.ID)
	s.installConflictSite(ctx, machine, machine.Ticks)
}

// CheckpointExternalIO runs only if the VM continues, after builtin result
// delivery and exception handling. The checkpoint owns the old stack and
// locals, including the returned value, but never a wake event or new budget.
func (slice *taskSliceExecution) CheckpointExternalIO(machine *vm.VM) {
	slice.executionCtx.IrreversibleSideEffect = false
	state := captureRetryContext(slice.task)
	cp := machine.CheckpointAfterIO()
	state.rebuildVM = func() *vm.VM { cp.Restore(machine); return machine }
	slice.retryState = state
	slice.sliceEntryTicks = machine.Ticks
	slice.sliceEntryCPU = slice.task.CPUSpent()
	slice.suffixStart = time.Now()
}
