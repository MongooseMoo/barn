package builtins

import (
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func runtimeIdentity(ctx *Execution) metrics.Identity {
	if ctx.Task == nil {
		return metrics.Identity{}
	}
	id := metrics.Identity{TaskID: ctx.Task.ID, This: int64(ctx.Task.This), Verb: ctx.Task.VerbName}
	if ctx.CommandDiagnostic != nil {
		id.CommandID = ctx.CommandDiagnostic.ID
	}
	return id
}

// backgroundHandleTable mirrors ToastStunt's background_process_table
// (background.cc): each threaded builtin whose work is running off the task
// holds a handle from when the work starts until it finishes, killed task or
// not. Handles count up from 1 and restart at 1 once the table is empty.
// threads() lists them.
type backgroundHandleTable struct {
	sync.Mutex
	next   int64
	active map[int64]struct{}
}

// acquireBackgroundHandle registers one piece of background work and returns
// it with the function that releases it when the work has finished.
func (backgroundHandles *backgroundHandleTable) acquireBackgroundHandle() (handle int64, release func()) {
	backgroundHandles.Lock()
	handle = backgroundHandles.next
	backgroundHandles.next++
	backgroundHandles.active[handle] = struct{}{}
	backgroundHandles.Unlock()
	return handle, func() {
		backgroundHandles.Lock()
		delete(backgroundHandles.active, handle)
		if len(backgroundHandles.active) == 0 {
			backgroundHandles.next = 1
		}
		backgroundHandles.Unlock()
	}
}

// activeBackgroundHandles returns the handles of background work still
// running, newest first as Toast's process table lists them.
func (backgroundHandles *backgroundHandleTable) activeBackgroundHandles() []int64 {
	backgroundHandles.Lock()
	if len(backgroundHandles.active) == 0 {
		backgroundHandles.Unlock()
		return nil
	}
	handles := make([]int64, 0, len(backgroundHandles.active))
	for handle := range backgroundHandles.active {
		handles = append(handles, handle)
	}
	backgroundHandles.Unlock()
	slices.Sort(handles)
	slices.Reverse(handles)
	return handles
}

// Threaded builtins mirror ToastStunt's background_thread() (background.cc).
// While the calling activation's thread mode is on (the default), Toast runs
// the builtin's work on a background thread and suspends the task until it
// finishes, so every call is a point where other tasks run. The task resumes
// through resume_from_previous_vm() (execute.cc) as a background task with a
// fresh bg_ticks/bg_seconds budget, and an error value from the work is raised
// there. With set_thread_mode(0) the work runs inline and its value, an error
// value included, is returned as is.
//
// Barn suspends only where the suspension is honored: a builtin called from a
// synchronous host VM runs its work inline instead.

// threadedCall reports whether a threaded builtin called now suspends the task.
func threadedCall(ctx *Execution) bool {
	return ctx.Task != nil && ctx.CanSuspend && ctx.ThreadMode
}

// threadedCallAllowed reports whether max_background_threads and
// queued_task_limit let a threaded builtin run off its task; the call raises
// E_QUOTA otherwise. Work counts against the first from when its slice commits,
// so calls of slices running at the same time can pass it together. For the
// second, Toast's background_suspender (background.cc) charges the programmer
// of the task's first activation, not of the verb making the call as suspend()
// does.
func threadedCallAllowed(ctx *Execution) bool {
	if ctx.Task == nil || ctx.Context == nil || !ctx.ThreadMode {
		return true
	}
	// can_create_thread (background.cc) compares a size_t with the option's int,
	// so a negative option sets no limit.
	limit := serverIntOption(ctx, "max_background_threads", 20)
	if limit >= 0 && len(ctx.Session.runtime.background.activeBackgroundHandles()) >= int(limit) {
		return false
	}
	withQueueSlot := hostOf(ctx).WithQueueSlot
	if withQueueSlot == nil {
		return true
	}
	programmer := ctx.Programmer
	if _, frames := ctx.Task.CallStackProgrammer(0); frames > 1 {
		programmer, _ = ctx.Task.CallStackProgrammer(frames - 1)
	}
	// The wait itself takes no place in the queue (task.State.WaitsOffQueue).
	return withQueueSlot(ctx, programmer, func() {})
}

// backgroundValue runs the pure work of a threaded builtin (sort,
// all_members), which returns its result or an error value. held are the
// values the work reads, which its goroutine holds while the task is
// suspended.
func backgroundValue(ctx *Execution, work func() types.Value, held ...types.Value) types.Result {
	if !threadedCallAllowed(ctx) {
		return types.Err(types.E_QUOTA)
	}
	if threadedCall(ctx) {
		return runInBackground(ctx, func() types.Result { return types.Ok(work()) }, held...)
	}
	value := work()
	if ctx.Context != nil && !ctx.ThreadMode {
		return types.Ok(value)
	}
	// Toast would suspend here but this call cannot, so it gets what the
	// resumed task would: an error value is raised.
	if value.Type() == types.TYPE_ERR {
		return types.Err(value.ErrCode())
	}
	return types.Ok(value)
}

// runInBackground runs an external operation (SQLite, curl) off the
// scheduler's task goroutines. Every completion, including an error, resumes
// the suspended task exactly once. When the call is not threaded the operation
// runs inline and the task never suspends; the caller must cross the
// irreversible-effect boundary first.
//
// The threaded operation is an external effect, so it must not start until this
// slice's transaction has been published. The suspend commits the transaction;
// if that commit loses validation the runtime discards the slice and re-executes
// the task from the top, and an operation already in flight would both leak its
// effect (a BEGIN or INSERT executed once per attempt) and deliver its completion
// into the retried attempt's own suspension. Launching through the commit-gated
// effect log runs the operation at most once per published slice, and because
// nothing ran, the attempt stays eligible for conflict retry. The generation
// check makes any completion that no longer belongs to the suspension it was
// started for a no-op.
//
// held are the values operation reads. Its goroutine holds them while the task
// is suspended, where the task's own state no longer shows them, so they
// escape (escapeFinalizers).
func runInBackground(ctx *Execution, operation func() types.Result, held ...types.Value) types.Result {
	return runInBackgroundStarting(ctx, func() {}, operation, held...)
}

// runInBackgroundStarting is runInBackground that calls started, which must
// not block, when the slice is published and before any other task can see it.
// An inline call does not call it.
func runInBackgroundStarting(ctx *Execution, started func(), operation func() types.Result, held ...types.Value) types.Result {
	if !threadedCall(ctx) {
		return operation()
	}
	escapeFinalizers(ctx, held...)
	t := ctx.Task
	if taskManagerOf(ctx) == nil || !t.SuspendExec(task.ThreadWaitLabel, nil) {
		return types.Err(types.E_INVARG)
	}
	gen := t.SuspendGeneration()
	id := runtimeIdentity(ctx) // Capture before the task can resume on another goroutine.
	logger := ctx.Log
	if logger == nil {
		logger = slog.Default()
	}
	background := &ctx.Session.runtime.background
	start := func() {
		started()
		handle, release := background.acquireBackgroundHandle()
		t.SetThreadHandle(gen, handle)
		go func() {
			defer release()
			metrics.AsyncStarted.Add(1)
			metrics.RuntimeEvent("start", id, gen, false)
			started := time.Now()
			result := operation()
			metrics.ObserveRuntime(metrics.AsyncWork, id, time.Since(started), 0)
			value := result.Val
			if result.IsError() {
				value = types.NewErr(result.Error)
			}
			accepted, state := t.CompleteExecGeneration(gen, value)
			metrics.AsyncCompleted.Add(1)
			if !accepted {
				metrics.AsyncRejected.Add(1)
				if state == task.TaskSuspended {
					logger.Warn("threaded completion rejected while task suspended",
						slog.Int64("task_id", id.TaskID), slog.Uint64("generation", gen))
				}
			}
			metrics.RuntimeEvent("complete", id, gen, accepted)
		}()
	}
	if readTxn(ctx).IsDirect() {
		// A direct transaction (EvalCommandOutput, the dbtool) has no commit
		// boundary and no conflict retry, so there is nothing to defer to:
		// start now, exactly as notify() sends immediately on this path.
		start()
	} else {
		enqueuePendingEffect(ctx, task.PendingEffect{Kind: task.PendingEffectAsyncStart, Start: start})
	}
	return types.Suspend(-1)
}
