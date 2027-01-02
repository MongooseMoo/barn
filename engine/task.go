package engine

import (
	"context"
	"sync/atomic"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// Task owns an executable MOO task. The interpreter and builtins share its
// inline State; only the engine owns the saved interpreter and catalog binding.
type Task struct {
	task.State
	launchVerb verbLaunchMetadata
	// resolveVerb finds the verb of a first run again in each attempt's own
	// transaction (resolveLaunchVerb). Nil runs Program as it is.
	resolveVerb func(*dbstore.StoreTxn) (command.VerbMatch, bool)
	machine     *vm.VM
	catalog     *TaskManager
	// lease is the key of the task's execution lease once another task has its
	// number (Runtime.giveUpTaskNumber); zero means the number. errorHook is the
	// hook the failure of its last run called for. The holder of the lease owns
	// both.
	lease     int64
	errorHook string
	// rowFinished lets settlement skip the fallback removal after a
	// successful finish publication, and keeps the task out of queued_tasks()
	// from then on. The execution lease can end later.
	rowFinished atomic.Bool
	// Set and consumed under the task's execution lease. No gate or
	// reservation survives a suspension.
	protectCommandResume bool
	// profileContext holds the goroutine labels for this task's immutable
	// identity. Only the holder of the execution lease accesses it.
	profileContext context.Context
	// timeline is the task's slice timeline while diagnostics tracking is on
	// (task_timeline.go). It is one pointer so a task without it stays small.
	timeline atomic.Pointer[taskTimeline]
	// waiting identifies the scheduler that owns the reusable waitingMark
	// (scheduler.go, pushWaitingLocked). Cancellation reads the owner without
	// a lock. Only that scheduler accesses the mark, under its own mutex.
	waiting     atomic.Pointer[scheduler]
	waitingMark waitingMark
	// parkedMark belongs to the catalog's parkedIndex.
	parkedMark parkedMark
	queuedMark queuedMark
	// filedMark records that the scheduler holds this task in its backlog.
	filedMark filedMark
	// backlogMark belongs to the scheduler that dispatches this task.
	backlogMark backlogMark
	// orderMark is the task's place among those it is ordered with.
	orderMark      orderMark
	keepsOrderMark bool
	behind         bool // for scans without a backlog: another goes first
	// Owned by the scheduler while queued, detached at dispatch.
	dispatchWait *dispatchWait
	// measurement carries the operator clocks under State.Mu.
	measurement *taskMeasurement
	replayStart *replayStart
	replayNote  string
	playback    *replayPlayback
	doing       atomic.Int32 // doingRun and so on (pause_report.go)
}

// verbLaunchMetadata describes the verb whose code was compiled for the task.
type verbLaunchMetadata struct {
	names   []string
	install *types.CodeInstall
	debug   bool
	set     bool
}

func launchMetadataFor(verb dbstore.VerbView) verbLaunchMetadata {
	return verbLaunchMetadata{
		names:   verb.Names,
		install: verb.Install,
		debug:   verb.Perms.Has(dbstore.VerbDebug),
		set:     true,
	}
}

func NewTask(id int64, owner types.ObjID, ticks int64, seconds float64) *Task {
	t := &Task{}
	t.Init(id, owner, ticks, seconds)
	t.BindSchedulingLocked(t, nil)
	return t
}

func NewTaskFull(id int64, owner types.ObjID, program *bytecode.Program, ticks int64, seconds float64) *Task {
	t := NewTask(id, owner, ticks, seconds)
	t.Program = program
	t.Context = task.NewContext()
	t.Context.Player = owner
	t.Context.Programmer = owner
	t.Context.TicksRemaining = ticks
	return t
}

// Kill cancels the task, then releases any delayed scheduler ownership.
func (t *Task) Kill() {
	t.State.Kill()
	t.dropWaiting()
}

func (t *Task) dropWaiting() {
	if owner := t.waiting.Load(); owner != nil {
		owner.removeWaiting(t)
	}
}

// VM loads the saved interpreter under the same lock as task state. It is a
// leaf operation: callers may hold runtime/catalog locks. Inspecting the VM's
// frames still requires the runtime's execution lease or GC quiescence.
func (t *Task) VM() *vm.VM {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.machine
}

// A live fork has a validated body and captured locals. Source-restored
// forks instead arrive with their recompiled frame already installed.
func (t *Task) hasForkBody() bool {
	return t.IsForked && t.ForkInfo != nil && t.ForkInfo.Body != nil
}

// catalogContinuation reads the scheduling state and saved continuation
// markers under the same lock.
func (t *Task) catalogContinuation() (task.TaskState, bool) {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.Status, t.machine != nil || t.StmtIndex > 0 || t.hasForkBody()
}

func (t *Task) SetVM(machine *vm.VM) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.machine = machine
}

// TaskSettled updates the existing unfinished index while State.Mu is held.
// It must never acquire the catalog mutex or a runtime lock.
func (t *Task) TaskSettled(settled, canceled bool) {
	if t.catalog != nil {
		t.catalog.noteFinished(t, settled)
		if settled {
			t.finishMeasuredTask(canceled)
		}
	}
}

func (t *Task) TaskReadingChanged(previous, player types.ObjID, queueSeq int64) {
	if t.catalog != nil {
		t.catalog.updateReadWaiter(t, previous, player, queueSeq)
	}
}

// PersistenceSnapshot captures state and saved VM in one lock interval. The
// caller must separately establish that execution cannot mutate VM frames.
func (t *Task) PersistenceSnapshot() task.Snapshot {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	snapshot := t.PersistenceSnapshotLocked()
	if t.machine != nil {
		snapshot.VM = t.machine.PersistenceVMSnapshot()
	}
	return snapshot
}
