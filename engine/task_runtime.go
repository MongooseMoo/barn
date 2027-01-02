package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"runtime/pprof"
	"runtime/trace"
	"strconv"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/internal/flightrecorder"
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
// escalateAfterWastedTicks. A retry with known property conflicts can
// reserve those keys first. Non-restorable slices always take the gate.
const escalateAfterAttempts = 63

// escalateAfterWastedTicks escalates a slice that no player is waiting for on
// its next attempt once a single lost attempt executed at least this many
// ticks (the same per-attempt count the conflict census sums as wasted ticks).
// The retry gets priority over writers of the lost properties, while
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

// With input waiting through immediate yields, losing a million-tick
// attempt four times can also stall every following command.
const escalateAfterQueuedCommandTicks = 1_000_000
const escalateAfterCommandRetryWall = 2 * time.Second

var debugRetry = os.Getenv("BARN_DEBUG_RETRY") != ""

// runTask executes a task's code using the bytecode VM
func (s *Runtime) runTask(t *Task) error {
	return s.runTaskOnWorker(t, nil)
}

func (s *Runtime) runTaskOnWorker(t *Task, cpu *task.CPUWorker) error {
	return s.runTaskWithGrant(t, cpu, nil, 0)
}

func (s *Runtime) runTaskWithGrant(t *Task, cpu *task.CPUWorker, scope *admission.Scope, wait time.Duration) error {
	defer t.ReleaseAdmission()
	owner, background := t.BackgroundQueueOwner()
	var elapsed int64
	if background {
		s.scheduler.beginBackgroundQueueSlice(owner)
		defer func() { s.scheduler.finishBackgroundQueueSlice(owner, elapsed, t) }()
	}
	var taskCtx context.Context
	var cancel context.CancelFunc
	var err error
	if scope == nil {
		scope, taskCtx, cancel, err = s.enterBackground(t)
	} else {
		taskCtx, cancel = s.sliceContext(t)
		err = taskCtx.Err()
		metrics.ObserveRuntime(metrics.BackgroundAdmission, taskRuntimeIdentity(t), wait, 0)
		s.timelineFor(t).noteAdmissionWait(wait)
	}
	defer cancel()
	defer scope.Finish()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			// Kill has already published TaskKilled. Runtime shutdown merely
			// withdraws the unstarted request; preserve its queued continuation.
			return nil
		}
		return err
	}
	if t.GetState() == task.TaskQueued && !t.TryClaimQueued() {
		return nil
	}
	var start int64
	if background {
		start = time.Now().Unix()
	}
	_, err = s.runTaskAdmittedWithContext(t, scope, true, taskCtx, cancel, cpu)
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
func (s *Runtime) runTaskAdmitted(t *Task, scope *admission.Scope, ownsScope bool) (types.Result, error) {
	return s.runTaskAdmittedWithContext(t, scope, ownsScope, nil, nil, nil)
}

func (s *Runtime) runTaskAdmittedWithContext(t *Task, scope *admission.Scope, ownsScope bool, taskCtx context.Context, cancel context.CancelFunc, cpu *task.CPUWorker) (sliceResult types.Result, retErr error) {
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
		s.releaseFinishedTask(t, completion.result.Val)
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
			retErr = s.runTaskSliceAdmitted(t, scope, ownsScope, &completion, taskCtx, cancel, cpu)
		})
	} else {
		retErr = s.runTaskSliceAdmitted(t, scope, ownsScope, &completion, taskCtx, cancel, cpu)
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

func (s *Runtime) runTaskSliceAdmitted(t *Task, scope *admission.Scope, ownsScope bool, completion *taskCompletion, taskCtx context.Context, cancel context.CancelFunc, cpu *task.CPUWorker) (retErr error) {
	if ownsScope {
		defer scope.Finish()
	}
	// Background admission has already installed a kill-linked child.
	if taskCtx == nil {
		taskCtx, cancel = s.sliceContext(t)
	}
	defer cancel()
	started := time.Now()
	execReadyAt := t.TakeExecReadyTime()
	id := taskRuntimeIdentity(t)
	if !execReadyAt.IsZero() {
		metrics.ObserveRuntime(metrics.ResumeQueue, id, started.Sub(execReadyAt), 0)
	}
	var sliceTicks int64
	// The task's timeline, while diagnostics tracking is on (task_timeline.go).
	tl := s.timelineFor(t)
	slice := taskSlicePool.Get().(*taskSliceExecution)
	gate := &slice.gate
	*gate = sliceGate{holds: &s.gateHolds, key: gateHolderKey{This: t.This, Verb: t.VerbName}, tracked: tl != nil}
	defer func() {
		// Later defers release the grant and transaction, detach VM callbacks,
		// and finish diagnostics before these methods are reused.
		*slice = taskSliceExecution{beforeEffect: slice.beforeEffect, preempt: slice.preempt, observeSharedWait: slice.observeSharedWait}
		taskSlicePool.Put(slice)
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
	slice.runtime, slice.task = s, t
	slice.taskCtx, slice.scope, slice.ownsScope, slice.completion = taskCtx, scope, ownsScope, completion
	slice.started, slice.execReadyAt, slice.id, slice.timeline, slice.waits = started, execReadyAt, id, tl, waits
	slice.commitControl = dbstore.CommitControl{
		Foreground: t.FromCommand || t.LoginHook || scope.IsInput() || holdsCommand(t),
		Context:    taskCtx,
		Waited:     slice.observeSharedWait,
		Idle:       scope.Idle,
		Label:      dbstore.ConflictLabel{Obj: t.This, Verb: t.VerbName},
	}
	defer tl.endSlice()
	defer func() {
		metrics.ObserveRuntime(metrics.Slice, id, time.Since(started), slice.executedTicks)
		if elapsed := time.Since(started); elapsed >= 100*time.Millisecond {
			slog.Debug("slow task slice", slog.Int64("task_id", t.ID),
				slog.Int64("this", int64(t.This)), slog.String("verb", t.VerbName),
				slog.Int64("ticks", sliceTicks), slog.Bool("gate_held", gate.everHeld),
				slog.Duration("elapsed", elapsed), slog.Any("err", retErr))
		}
	}()
	if s.beginFinalizationProducer() {
		defer s.finishFinalizationProducer()
	}
	// Logical TaskRunning ends as soon as a builtin records suspension, before
	// the VM has returned and before its resumable state is published. Keep a
	// runtime-owned physical execution lease across the entire invocation so
	// GC never walks or ignores a VM that this goroutine can still mutate.
	if !s.acquireTaskExecution(t) {
		return context.Canceled
	}
	if tl != nil || flightrecorder.CPUProfileActive() {
		if t.profileContext == nil {
			verb := "#" + strconv.FormatInt(int64(t.This), 10) + ":" + t.VerbName
			t.profileContext = pprof.WithLabels(s.ctx, pprof.Labels("moo.task", strconv.FormatInt(t.ID, 10), "moo.verb", verb))
		}
		pprof.SetGoroutineLabels(t.profileContext)
		defer pprof.SetGoroutineLabels(s.ctx)
	}
	if ownsScope {
		scope.Start()
	}
	entryVM := t.VM()
	defer func() {
		// This is the singular runTask lifecycle boundary for every caller:
		// publish all task/VM state first, release the physical execution lease,
		// then settle deferred GC while the just-finished VM is safe to inspect.
		// If another task remains active the flush fails closed and that task's
		// corresponding lifecycle boundary will retry it.
		slice.dropUnpublished()
		if slice.bcVM != nil {
			sliceTicks = slice.bcVM.Ticks
			slice.bcVM.DetachSlice()
		}
		if machine := t.VM(); machine != nil && machine != slice.bcVM {
			machine.DetachSlice()
		}
		if slice.executionCtx != nil {
			slice.executionCtx.BeforeIrreversibleEffect = nil
			slice.executionCtx.ReplayTape = nil
			s.releaseExecutionContext(slice.executionCtx, t.ID)
		}
		completion.result = t.Result
		// Releasing the lease can wait for a dispatch pass. The slice needs its
		// permit no longer, so let its programmer's next task have it. A
		// command that only committed at a yin() goes on at once and keeps it.
		if ownsScope {
			if retErr == nil && t.FromCommand && t.CommitYieldMarked() {
				scope.Carry()
			} else {
				scope.Finish()
			}
		}
		s.releaseSliceExecution(t, entryVM == nil)
		// The terminal path has copied finalization roots and detached the
		// VM. Releasing the lease also waits out scheduler inspections.
		vm.ReleaseVM(slice.retiredVM)
		s.flushDeferredGC()
	}()

	// Never let clock ownership escape through a suspended VM. This defer
	// runs before the execution lease is released above.
	if cpu != nil {
		t.SetCPUWorker(cpu)
		defer t.SetCPUWorker(nil)
	}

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
	if t.IsForked && t.ForkInfo != nil && (entryVM == nil || !entryVM.IsYielded()) {
		ticks, seconds := backgroundTaskLimits(s.store)
		t.ResetExecutionBudget(ticks, seconds, time.Now())
		if entryVM != nil {
			entryVM.TickLimit = ticks
		}
	}
	slice.retryState = s.captureTaskRetryState(t)
	// The first attempt uses the same constructor as a lost commit. Until
	// this lease the queued child needs only its captured environment.
	if entryVM == nil && slice.retryState.rebuildVM != nil {
		entryVM = slice.retryState.rebuildVM()
		t.SetVM(entryVM)
	}
	defer func() {
		if machine := t.VM(); machine != nil {
			machine.ReleaseRetryCheckpoint()
		}
		if slice.startTxn != nil {
			slice.returnAttempt()
		} else if ctx := t.ContextValue(); ctx != nil {
			ctx.StoreTxn.SetConflictSiteFunc(nil)
			ctx.StoreTxn.Release()
		}
		t.replayStart = nil
	}()
	// Backstop for every early return (suspend hand-off, deadline, panic): the
	// gate must never outlive this invocation. The common path releases it
	// explicitly right after the attempt's commit resolves.
	defer gate.drop()

	for attempt := 0; ; attempt++ {
		retry, err := s.runSliceAttempt(t, slice, attempt)
		if !retry {
			return err
		}
	}
}

// launchSlice runs one attempt of a task slice on its VM: it resumes a
// suspended task, starts a forked child's pre-configured VM, or builds a VM
// for a fresh program. bcVM is the VM of the previous attempt, if any; the
// caller stores the returned VM back even when err is non-nil.
func (s *Runtime) launchSlice(t *Task, ctx *task.Context, bcVM *vm.VM, slice *taskSliceExecution, attempt int, sliceEntryTicks int64, started, execReadyAt time.Time, lagInfo *lagInvocation, gate *sliceGate) (_ *vm.VM, result types.Result, err error) {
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
		slice.bindVM(bcVM)
		bcVM.Resumable = true
		s.installConflictSite(ctx, bcVM, sliceEntryTicks)
		if attempt > 0 {
			bcVM.TickLimit = t.TicksLimit
			// Failed attempts are unpublished. Replay the same logical instruction
			// budget; runSliceAttempt replays the CPU budget the same way.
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
			// First run for a forked child.
			result = bcVM.ExecuteLoop()
		}
	} else {
		// First run - execute the program compiled at the source boundary.
		if err := s.resolveLaunchVerb(t, ctx.StoreTxn); err != nil {
			t.SetState(task.TaskKilled)
			return bcVM, result, err
		}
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
		slice.bindVM(bcVM)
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

// ErrVerbGone reports that the verb chosen for a task does not exist, or does
// not compile, in the task's own transaction. The task ran nothing.
var ErrVerbGone = errors.New("the verb is gone")

// resolveLaunchVerb makes t run the verb tx sees. The verb was chosen before
// the task waited for admission and began tx, and a lost attempt reruns on a
// later snapshot, so another commit may have changed it since. Finding it
// again in tx also makes the commit validate the lookup.
func (s *Runtime) resolveLaunchVerb(t *Task, tx *dbstore.StoreTxn) error {
	if t.resolveVerb == nil {
		return nil
	}
	match, found := t.resolveVerb(tx)
	if !found {
		return ErrVerbGone
	}
	program, diagnostics := s.registry.Compiler().CompileMOOWithKey(match.Verb.Code, match.Verb.CodeKey)
	if len(diagnostics) > 0 {
		// The caller's next lookup finds the same code and reports why.
		return ErrVerbGone
	}
	t.Mu.Lock()
	t.Program = program
	t.Programmer = match.Verb.Owner
	t.This = match.This
	t.VerbLoc = match.VerbLoc
	t.Mu.Unlock()
	t.launchVerb = launchMetadataFor(match.Verb)
	if start := t.replayStart; start != nil {
		start.Programmer, start.This, start.VerbLoc = match.Verb.Owner, match.This, match.VerbLoc
		start.Source, start.Names, start.Debug = match.Verb.Code, match.Verb.Names, t.launchVerb.debug
		start.Wizard = tx.IsWizard(match.Verb.Owner)
	}
	return nil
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
	bcVM.ReleaseDeadTemporaries()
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
		verdict = s.decideConfined(t, bcVM, releasedWaifs, types.None, grantSeq)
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

// The #0 verbs Toast calls for a run that ended in an error or ran out of
// ticks or seconds, and for one that took too long.
const (
	uncaughtErrorHook = "handle_uncaught_error"
	taskTimeoutHook   = "handle_task_timeout"
	laggingTaskHook   = "handle_lagging_task"
)

// isErrorHookRun reports whether this run of t is the first of a server hook
// whose own failure Toast reports to the player only (do_server_verb_task
// without database tracebacks). Once the hook has suspended it is a task like
// any other (execute.cc resume_from_previous_vm).
func isErrorHookRun(t *Task, resumed bool) bool {
	return !resumed && t.Context.ServerInitiated && t.This == 0 &&
		(t.VerbName == uncaughtErrorHook || t.VerbName == taskTimeoutHook || t.VerbName == laggingTaskHook)
}

// reportUncaughtException kills a task whose slice ended in an uncaught
// exception and reports it through the appropriate database hook and, if
// unhandled, the fallback traceback. The slice's own
// writes are already committed and the commit gate released by the time it
// runs. lag says whether #0:handle_lagging_task ran for the slice, and resumed
// whether the slice continued a suspended task.
func (s *Runtime) reportUncaughtException(t *Task, scope *admission.Scope, result types.Result, attemptTicks, executedTicks int64, lag lagReport, resumed bool) {
	t.SetState(task.TaskKilled)
	hook, message := uncaughtErrorHook, result.ErrorMessage()
	var resource string
	switch result.Reason {
	case types.ExceptionReasonTickBudget:
		resource = "ticks"
	case types.ExceptionReasonSecondsBudget:
		resource = "seconds"
	}
	if resource != "" {
		hook, message = taskTimeoutHook, "Task ran out of "+resource
	}
	// Toast keeps the name of the hook to call in one variable, which the run of
	// #0:handle_lagging_task replaces with its own: none unless it failed too
	// (execute.cc run_interpreter). Without one the failure is not reported.
	if lag.hookRan {
		hook = lag.hook
	}
	t.errorHook = hook
	// Prefer the activation stack snapshotted at raise time (carried on the
	// result): the live call stack has already unwound, so it would report the
	// eval frame instead of the verb where the error occurred, and it carries
	// no source lines. The log and the player see the same stack.
	stack := result.CallStack
	if len(stack) == 0 {
		stack = types.ExpandBuiltinFrames(t.GetCallStack())
	}

	// The hook gets the first opportunity to handle the failure. A truthy return
	// or a suspended hook suppresses the fallback traceback. The hook itself runs
	// with database traceback dispatch disabled, so an error there falls back to
	// the original task's traceback instead of recursively invoking the same hook.
	handled := false
	if !isErrorHookRun(t, resumed) {
		if resource == "" {
			// Count every uncaught task exception here, before #0:handle_uncaught_error
			// gets its chance: a handled error is still an uncaught one, and on the real
			// Mongoose workload each one is a global write to $wiz_utils.traceback_log.
			s.uncaughtExceptions.Add(1)
		}
		if hook != "" {
			handled = s.callErrorHook(t, scope, hook, result, stack, resource, message)
		}
	}

	// Every uncaught task exception gets one log record, forked or not, and
	// whether or not a database hook handled it (including a failure of the hook
	// task itself). This record is Barn's own; what the player sees is below.
	s.logTraceback(t, result, stack, handled, attemptTicks, executedTicks)
	if !handled && hook != "" {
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

// callErrorHook runs #0:hook on t's failure and reports whether it handled it.
// The arguments are those of the failure: the resource t ran out of, or its
// error, then the stack and the traceback.
func (s *Runtime) callErrorHook(t *Task, scope *admission.Scope, hook string, result types.Result, stack []types.ActivationFrame, resource, message string) bool {
	args := []types.Value{types.NewStr(resource)}
	if resource == "" {
		args = []types.Value{types.NewErr(result.Error), types.NewStr(message), types.NewInt(0)}
		if result.Val.Type() == types.TYPE_LIST && result.Val.Len() >= 3 {
			args[0], args[2] = result.Val.Get(1), result.Val.Get(3)
		}
	}
	frames := make([]types.Value, 0, len(stack))
	for i := len(stack) - 1; i >= 0; i-- {
		frames = append(frames, stack[i].ToList(true, s.session.IncludeRTVars(t.Context)))
	}
	var traceback []types.Value
	for _, line := range task.FormatTraceback(stack, message) {
		traceback = append(traceback, types.NewStr(line))
	}
	_, answer, err := s.launchServerVerbTask(0, hook, append(args, types.NewList(frames), types.NewList(traceback)), t.Owner, "",
		serverHookOptions{scope: scope, system: true, reports: t, onStart: func(id int64) { s.BindCommandDiagnostic(id, t.Context.CommandDiagnostic) }})
	return err == nil && (answer.Flow == types.FlowSuspend || answer.Flow != types.FlowException && answer.Val.Truthy())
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

// taskIsConflictRetryable admits fresh programs, forks that have not run and
// yielded continuations to optimistic batches. A continuation's checkpoint
// restores only the current, unpublished slice against the winner's committed
// writes, and a fork's first run is rebuilt (forkFirstRunRebuilder).
func taskIsConflictRetryable(t *Task) bool {
	if t == nil {
		return false
	}
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.machine != nil {
		// Only the worker that holds the execution lease may look at the VM
		// while it runs. The task comes back from that slice yielded.
		return t.ExecutionActiveLocked() || t.machine.IsYielded() || t.IsForked && t.ForkInfo != nil
	}
	return t.hasForkBody() || !t.IsForked && t.ForkInfo == nil && t.Program != nil
}

func holdsCommand(t *Task) bool {
	readier := t.Readier()
	if readier == nil || !answersPlayer(readier) {
		return false
	}
	state := readier.GetState()
	return state != task.TaskCompleted && state != task.TaskKilled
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
	if saved != nil && saved.IsYielded() {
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

func captureRetryContext(t *Task) taskRetryState {
	saved := t.RetryStateSnapshot()
	// Until this slice commits, other tasks see the stack as it stands here.
	t.PublishSliceStack(saved.CallStack)
	state := taskRetryState{
		canRetry: true,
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
	return state
}

func (s *Runtime) captureTaskRetryState(t *Task) taskRetryState {
	if t == nil {
		return taskRetryState{}
	}
	state := captureRetryContext(t)
	state.canRetry = taskIsConflictRetryable(t)
	if machine := t.VM(); machine != nil && machine.IsYielded() {
		checkpoint := machine.CheckpointForRetry()
		checkpoint.RetainWakeValue(state.saved.WakeValue)
		state.rebuildVM = func() *vm.VM { checkpoint.Restore(machine); return machine }
	} else if rebuild := s.forkFirstRunRebuilder(t, state.saved.TicksLimit); rebuild != nil {
		state.canRetry = true
		state.rebuildVM = rebuild
	} else if t.IsForked {
		state.canRetry = false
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

// canDropUnpublished reports that the last attempt published nothing and that
// the task's state from before it can be restored.
func (slice *taskSliceExecution) canDropUnpublished() bool {
	ctx := slice.executionCtx
	return slice.unpublished && slice.retryState.canRetry && ctx != nil && !ctx.LiveStoreMutated && !ctx.IrreversibleSideEffect
}

// dropUnpublished puts back what a killed task held before an attempt that did
// not commit. The values the attempt made never existed, so the end of the task
// must not release them.
func (slice *taskSliceExecution) dropUnpublished() {
	t, state := slice.task, &slice.retryState
	if t.GetState() != task.TaskKilled || !slice.canDropUnpublished() {
		return
	}
	var machine *vm.VM
	if state.rebuildVM != nil {
		machine = state.rebuildVM()
	}
	t.SetVM(machine)
	t.SetTaskLocal(state.saved.TaskLocal)
	t.SetWakeValue(state.saved.WakeValue)
	t.Result.Val = types.None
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
			var child *Task
			if !s.taskManager.withBackgroundQueueSlot(ctx.StoreTxn, ctx.Programmer, func() {
				child = s.registerForkedTask(t, result.ForkInfo)
			}) {
				bcVM.RejectFork(types.E_QUOTA)
				result = bcVM.Resume()
				continue
			}
			// The registered child already counts against the quota. Every
			// other fork and suspension waits on the quota lock, so do not
			// hold it while waiting for the scheduler.
			if child != nil {
				s.publishQueuedTask(child)
				childID = child.ID
			}
		}
		bcVM.SetForkResult(childID)
		result = bcVM.Resume()
	}
	return result
}

// ExecuteVerbTaskSync creates a command verb task and waits for its first slice.
func (s *Runtime) ExecuteVerbTaskSync(player types.ObjID, match *command.VerbMatch, cmd *command.ParsedCommand, outputSuffix string) error {
	return s.ExecuteVerbTaskSyncWithStart(player, match, cmd, outputSuffix, nil)
}

// ExecuteVerbTaskSyncWithStart is ExecuteVerbTaskSync with a hook invoked after
// the task is registered and before any of its code runs.
func (s *Runtime) ExecuteVerbTaskSyncWithStart(player types.ObjID, match *command.VerbMatch, cmd *command.ParsedCommand, outputSuffix string, onStart func(int64)) error {
	return s.executeVerbTaskSync(player, match, cmd, outputSuffix, onStart, nil)
}

func (w *CommandWorker) ExecuteVerbTaskSyncWithStart(player types.ObjID, match *command.VerbMatch, cmd *command.ParsedCommand, outputSuffix string, onStart func(int64)) error {
	return w.runtime.executeVerbTaskSync(player, match, cmd, outputSuffix, onStart, w)
}

func (s *Runtime) executeVerbTaskSync(player types.ObjID, match *command.VerbMatch, cmd *command.ParsedCommand, outputSuffix string, onStart func(int64), worker *CommandWorker) error {
	scope, admissionErr := s.enterInput(player, false)
	if admissionErr != nil {
		return admissionErr
	}
	defer scope.Finish()
	program, diagnostics := s.registry.Compiler().CompileMOOWithKey(match.Verb.Code, match.Verb.CodeKey)
	if len(diagnostics) > 0 {
		return fmt.Errorf("verb compile error: %s", diagnostics[0].Error())
	}
	var hook declinedHook
	if worker != nil {
		hook, worker.declined = worker.declined, declinedHook{}
		defer hook.drop()
	}
	taskID := hook.id
	if taskID == 0 {
		taskID = s.newTaskID()
	}
	ticks, seconds := foregroundTaskLimits(s.store)
	t := NewTaskFull(taskID, player, program, ticks, seconds)
	if hook.id != 0 {
		t.SetTaskLocal(hook.local)
	}
	s.populateContextDependencies(t.Context)
	t.StartTime = time.Now()
	t.Programmer = match.Verb.Owner
	t.Context.Programmer = match.Verb.Owner

	t.VerbName = cmd.Verb
	t.launchVerb = launchMetadataFor(match.Verb)
	t.resolveVerb = match.Resolve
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
	t.SetOrder(task.ConnectionOrder(player))
	var handoff <-chan struct{}
	if worker != nil && s.options.AdmissionCommandYieldMS > 0 {
		handoff = t.TrackInputHandoff()
	}
	t.ForkCreator = s
	if s.replayDir != "" {
		t.replayStart = &replayStart{
			ID: taskID, Ticks: ticks, Player: player, Programmer: t.Programmer, This: t.This,
			VerbLoc: t.VerbLoc, Caller: t.Caller, Dobj: t.Dobj, Iobj: t.Iobj, Verb: t.VerbName,
			Argstr: t.Argstr, Dobjstr: t.Dobjstr, Prepstr: t.Prepstr, Iobjstr: t.Iobjstr, Args: t.Args,
			Source: match.Verb.Code, Names: match.Verb.Names, Wizard: t.Context.IsWizard(), Debug: t.launchVerb.debug,
		}
	}

	// Register task
	t.SetState(task.TaskQueued)
	s.taskManager.registerForeground(t)
	if onStart != nil {
		onStart(t.ID)
	}

	_, err := s.runTaskAdmittedWithContext(t, scope, true, nil, nil, worker.clock())
	s.settleTaskResult(t, err)
	if worker != nil && errors.Is(err, ErrVerbGone) {
		// The verb chosen next continues the same do_command task.
		worker.declined, hook = hook, declinedHook{}
	}
	if handoff != nil && err == nil {
		select {
		case <-handoff:
		default:
			// One deadline across all zero-delay yields. While the scheduler
			// runs the task the connection owns no clock, admission or lease.
			worker.Close()
			select {
			case <-handoff:
			case <-s.inputAdmissionContext.Done():
			case <-time.After(time.Duration(s.options.AdmissionCommandYieldMS) * time.Millisecond):
			}
		}
	}
	return err
}
