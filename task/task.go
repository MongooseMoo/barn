package task

import (
	"context"
	"math"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// TaskState represents the current state of a task
type TaskState int

const (
	TaskCreated TaskState = iota
	TaskQueued
	TaskRunning
	TaskSuspended
	TaskCompleted
	TaskKilled
)

// TaskKind represents the type/origin of a task
type TaskKind int

const (
	TaskInput         TaskKind = iota // User command input task
	TaskForked                        // Background forked task
	TaskSuspendedTask                 // Suspended task (for resume)
)

// ForkCreator interface allows tasks to create forked children without importing server
type ForkCreator interface {
	CreateForkedTask(parent *State, info *types.ForkInfo) int64
}

func (s TaskState) String() string {
	switch s {
	case TaskCreated:
		return "created"
	case TaskQueued:
		return "queued"
	case TaskRunning:
		return "running"
	case TaskSuspended:
		return "suspended"
	case TaskCompleted:
		return "completed"
	case TaskKilled:
		return "killed"
	default:
		return "unknown"
	}
}

// State holds a MOO task's execution context, lifecycle, and language-visible data.
type State struct {
	ID           int64
	Owner        types.ObjID
	Kind         TaskKind // Type of task (input, forked, suspended)
	Status       TaskState
	StartTime    time.Time
	QueueTime    time.Time // When task was queued
	TicksUsed    int64
	TicksLimit   int64
	SecondsLimit float64
	cpu          executionCPU
	cpuCheckAt   atomic.Int64 // earliest possible exhaustion in nanoseconds since cpuEpoch
	execReadyAt  time.Time    // External completion, retained until its next execution slice.
	// Use the call-stack methods after publication. When both locks are
	// needed, acquire Mu before callStackMu.
	callStackMu   sync.Mutex
	pendingFrames atomic.Pointer[ActivationLink]
	CallStack     []types.ActivationFrame
	TaskLocal     types.Value // Task-local storage (set_task_local/task_local)

	// For suspension/resumption
	WakeTime   time.Time // Published suspensions update this with SetSuspendedWakeTime.
	suspendGen uint64    // Bumped by every Suspend/SuspendIndefinite; see ResumeGeneration
	QueueSeq   int64     // Monotonic enqueue order for deterministic same-time scheduling
	readier    *State    // Task whose fork or resume() readied this one; retained until physical handoff
	// readied counts the tasks whose readier is this one. While it is zero no
	// task's PendingReadier can name this one, so callers skip that scan.
	readied             atomic.Int32
	order               atomic.Uint64 // an Order: of the slice t is ready for; written under Mu
	sliceOrder          Order         // of its current or last slice
	sliceStart          time.Time     // when the current or last slice (attempt) began
	forkFamily          int64         // ID of the unforked task this one descends from; zero for that task itself
	WakeValue           types.Value   // Value to return when resumed
	WakeErrorAsValue    bool          // Return an error-typed wake value instead of raising it
	IsExecSuspended     bool          // True until exec() has completed and the slice has handed off
	ExecCommandName     string        // Toast-style executable label while suspended by exec()
	IsHTTPReadSuspended bool          // True until an HTTP read has woken and the slice has handed off
	HTTPReadConnection  types.ObjID   // Connection read_http() waits on; meaningful only while IsHTTPReadSuspended
	ReadingPlayer       types.ObjID   // Player this task is read()ing from (ObjNothing = not reading)

	// For forked tasks
	ForkInfo     *types.ForkInfo // Fork information (only for forked tasks)
	IsForked     bool            // True if this is a forked task
	CreatedForks []int64         // Forked task IDs created during the current execution slice

	// Execution fields
	Program        *bytecode.Program  // Compiled program ready for execution
	Context        *Context           // Task execution context
	Result         types.Result       // Last execution result
	ForkCreator    ForkCreator        // For creating forked tasks
	CancelFunc     context.CancelFunc // For cancellation (exported for the engine)
	ExecCancelFunc context.CancelFunc // For cancelling an exec() subprocess
	StmtIndex      int                // Current statement index (for suspend/resume), guarded by Mu

	// Verb context (set for verb tasks)
	VerbName       string
	VerbLoc        types.ObjID   // Object where verb is defined (for traceback)
	This           types.ObjID   // Object this verb is called on
	Caller         types.ObjID   // Object that invoked the verb
	Argstr         string        // Full argument string
	Args           []string      // Arguments as word list
	VerbArgsValues []types.Value // Typed arguments for server-initiated verb calls
	Dobjstr        string        // Direct object string
	Dobj           types.ObjID   // Direct object
	Prepstr        string        // Preposition string
	Iobjstr        string        // Indirect object string
	Iobj           types.ObjID   // Indirect object
	FromCommand    bool          // True if dispatched by the command parser (top-level command verb)
	LoginHook      bool          // A listener's do_login_command; its connection waits for it
	IntrinsicEval  bool          // Result is returned to the eval caller, not the uncaught-error hook
	EmergencyMode  bool          // An IntrinsicEval rooted in Toast's emergency_mode activation, not a ";" command
	Done           chan struct{} // Closed when task finishes; nil if fire-and-forget

	// OnComplete, when set, is invoked exactly once with the task's terminal
	// result after the task finishes (returns or raises) — never on a suspend
	// or fork re-queue. Used to defer server-hook completion (e.g. logging a
	// player in once a read()-based do_login_command finally returns a player).
	OnComplete func(Result types.Result)
	onFailure  func(error)

	Programmer types.ObjID // Permission context (usually same as Owner)

	doneClosed          bool   // guards Done against double-close
	resultPending       bool   // terminal callback taken, not yet run; Done waits (CloseDoneIfSettled)
	commandOutputSuffix string // Connection output suffix for raw command framing, guarded by Mu.
	scheduleChanged     chan<- struct{}
	// holdUntil keeps the next slice from being dispatched until it is
	// closed (boot_player: until the booted connection's disconnect is processed).
	holdUntil        <-chan struct{}
	executionActive  bool // runtime-owned physical execution lease
	readHandoff      chan struct{}
	inputHandoff     chan struct{} // connection waiting through immediately requeued slices
	afterSlice       func()        // see AfterSlice; one word keeps a task in its size class
	admissionPending bool          // selected by one dispatcher, not yet executing
	pendingInput     int           // injected events that have not finished their first slice
	waitingForInput  bool          // only a zero-delay continuation observes this fence
	// commitYield marks a slice that ended at a yin() only to commit
	// (builtins yinCommitTicks): not a MOO suspension, so the task keeps its
	// dispatch slot for its next slice.
	commitYield bool
	// ranOnPastYin marks the queued continuation of a commitYield slice until
	// it runs. Toast's yin() returned there, so the task counts as running.
	ranOnPastYin    bool
	threadHandle    int64 // threads() handle a ThreadWaitLabel wait is on; zero until its work starts
	cancelRequested bool  // explicit kill, distinct from an uncaught MOO exception
	killContext     context.Context
	cancelKill      context.CancelFunc
	// createdAnonymous lists the anonymous objects this task created since its
	// last slice boundary took them (engine finalization fast path).
	createdAnonymous []types.ObjID
	// wokenUnrun marks a queued task woken from a suspension whose slice has not
	// started. Toast still finds it suspended (tasks.cc do_resume searches the
	// background queues), so resume() only replaces its WakeValue.
	wokenUnrun bool
	// resumed marks a task that has started a slice from a suspension. Toast
	// moves such a task to a background queue to run it, and a fork starts
	// there, so while either runs another task's queued_tasks() lists it.
	resumed bool
	// started marks a task that has begun running. Until then a fork is Toast's
	// TASK_FORKED, which task_stack() and resume() cannot find.
	started bool
	// startFrame is the top activation when the current slice started: what
	// the task showed while queued, and what Toast lists for it until it runs.
	startFrame    types.ActivationFrame
	hasStartFrame bool
	// suspending marks a slice that has suspended the task and has not saved
	// the locals of its activations yet. queued_tasks() lists it as running.
	suspending bool
	// sliceStack is the call stack the running slice last published: its
	// state at slice start, or at its latest split-I/O checkpoint. Another
	// task's task_stack() reads it instead of the live frames, which belong
	// to an attempt that has not committed. It is the retry snapshot's own
	// copy and is never written. Valid while hasSliceStack is set, which ends
	// with the execution lease.
	sliceStack    []types.ActivationFrame
	hasSliceStack bool
	// rowVersion is the newest version of this task's store row the task has
	// read or the scheduler has applied. A row published by another task's
	// commit is applied only when newer, so application after the commit
	// cannot undo a later transition.
	rowVersion uint64

	settlement SettlementObserver
	// Published only by an installed metrics recorder at physical handoff.
	executionHandoffUnixNano atomic.Int64
	// parkedWake is an immutable hint for a suspended task without a
	// physical lease. A non-nil zero time denotes an indefinite wait.
	parkedWake atomic.Pointer[time.Time]
	// changes counts the transitions reported to changeObserver.
	changes atomic.Uint64
	// forkRow is this task's queued_tasks() row while it is a fork that has
	// not started. Such a row is fixed until the task changes, and thousands
	// can wait at once. It is stored under Mu and cleared with Mu held to write.
	forkRow atomic.Pointer[QueuedTaskEntry]

	// Mu protects state and, when embedded in an executable task, its saved VM.
	Mu sync.RWMutex
}

// SettlementObserver receives transitions while Mu is held. It may update a
// leaf index but must not acquire runtime or catalog locks.
type SettlementObserver interface {
	TaskSettled(settled, canceled bool)
	TaskBecameQueued(eligibleAt time.Time)
	TaskExecutionChanged(active bool, readier *State)
}

// parkedObserver follows parkedWake. It is called with Mu held, before the
// scheduler is notified, and may only take leaf locks.
type parkedObserver interface {
	TaskParked(wake time.Time, parked bool)
}

// changeObserver is told, with Mu held, of every transition that can change
// whether the task, or a task it readied, may be selected, or its rank.
type changeObserver interface {
	TaskChanged()
}

type readWaiterObserver interface {
	TaskReadingChanged(previous, player types.ObjID, queueSeq int64)
}

func (t *State) RecordExecutionHandoff(at time.Time) {
	t.executionHandoffUnixNano.Store(at.UnixNano())
}

func (t *State) ExecutionHandoff() time.Time {
	if n := t.executionHandoffUnixNano.Load(); n != 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// BindSchedulingLocked binds the containing task and its scheduling signal.
// The caller holds Mu or owns fresh, unpublished state.
func (t *State) BindSchedulingLocked(observer SettlementObserver, changed chan<- struct{}) {
	t.settlement = observer
	t.scheduleChanged = changed
	t.PublishParkedWakeLocked()
}

// ReadingPlayerValue returns the player whose input this task is waiting for.
func (t *State) ReadingPlayerValue() types.ObjID {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.ReadingPlayer
}

// SetReadingPlayer records the player whose input this task is waiting for.
func (t *State) SetReadingPlayer(player types.ObjID) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	previous := t.ReadWaiterLocked()
	t.ReadingPlayer = player
	t.noteReadWaiterLocked(previous)
}

// ReadWaiterLocked is the player this task is suspended reading from.
// The caller holds Mu.
func (t *State) ReadWaiterLocked() types.ObjID {
	if t.Status == TaskSuspended {
		return t.ReadingPlayer
	}
	return types.ObjNothing
}

func (t *State) noteReadWaiterLocked(previous types.ObjID) {
	player := t.ReadWaiterLocked()
	if previous == types.ObjNothing && player == types.ObjNothing {
		return
	}
	if observer, ok := t.settlement.(readWaiterObserver); ok {
		observer.TaskReadingChanged(previous, player, t.QueueSeq)
	}
}

// ForkNotStarted reports whether the task is a fork that has not yet begun
// running.
func (t *State) ForkNotStarted() bool {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.Kind == TaskForked && !t.started
}

// IsReadingFrom reports whether the task is suspended waiting for player input.
func (t *State) IsReadingFrom(player types.ObjID) bool {
	_, _, ok := t.ReadingOrder(player)
	return ok
}

// WaitsOffQueue reports whether t is suspended on input, a child process or a
// background thread. Toast keeps such tasks in tables of their own:
// queued_tasks() lists them, but neither queue_info() nor queued_task_limit
// counts them until what they wait for arrives.
func (t *State) WaitsOffQueue() bool {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.waitsOffQueueLocked()
}

func (t *State) waitsOffQueueLocked() bool {
	return t.Status == TaskSuspended && (t.ReadingPlayer != types.ObjNothing ||
		t.IsHTTPReadSuspended || t.IsExecSuspended)
}

// ReadingOrder atomically snapshots the deterministic order of a matching
// read()-suspended task. QueueSeq is the primary FIFO key; ID makes selection
// deterministic for tasks that have the same (including default-zero) sequence.
func (t *State) ReadingOrder(player types.ObjID) (queueSeq, id int64, ok bool) {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.Status != TaskSuspended || t.ReadingPlayer != player {
		return 0, 0, false
	}
	return t.QueueSeq, t.ID, true
}

// ReadHandoff notifies an input worker when the reader has published its VM.
// A reader that has already handed off needs no reservation.
func (t *State) ReadHandoff(player types.ObjID) <-chan struct{} {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if !t.executionActive || t.Status != TaskSuspended || t.ReadingPlayer != player {
		return nil
	}
	if t.readHandoff == nil {
		t.readHandoff = make(chan struct{})
	}
	return t.readHandoff
}

// SetOnComplete installs the callback invoked when the task terminates.
func (t *State) SetOnComplete(onComplete func(Result types.Result)) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.OnComplete = onComplete
}

// TakeOnComplete atomically removes and returns the terminal callback.
// A nil return means that no callback is pending.
func (t *State) TakeOnComplete() func(Result types.Result) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	onComplete := t.OnComplete
	t.OnComplete = nil
	return onComplete
}

// TakeOnCompleteForDelivery removes the terminal callback for the execution
// that is ending the task and marks its result pending, so a settle racing
// that execution cannot acknowledge Done before the callback has run. The
// caller must call ResultDelivered once the callback has run or been dropped.
func (t *State) TakeOnCompleteForDelivery() func(Result types.Result) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	onComplete := t.OnComplete
	t.OnComplete = nil
	t.resultPending = onComplete != nil
	return onComplete
}

// ResultDelivered ends the pending delivery begun by TakeOnCompleteForDelivery.
func (t *State) ResultDelivered() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.resultPending = false
}

func (t *State) SetOnFailure(callback func(error)) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.onFailure = callback
}

func (t *State) TakeOnFailure() func(error) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	callback := t.onFailure
	t.onFailure = nil
	return callback
}

// CloseDone closes the task's Done channel exactly once. It is a no-op when
// Done is nil or has already been closed, so callers may invoke it on every
// terminal-state transition without risking a close-of-closed-channel panic.
func (t *State) CloseDone() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.closeDoneLocked()
}

func (t *State) closeDoneLocked() {
	if t.Done == nil || t.doneClosed {
		return
	}
	t.doneClosed = true
	close(t.Done)
}

// CloseDoneIfSettled closes Done after the terminal task has released its
// physical execution lease and delivered any terminal result. A previous
// slice's settle may race the current slice or its completion callback.
func (t *State) CloseDoneIfSettled() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.closeDoneIfSettledLocked()
}

func (t *State) closeDoneIfSettledLocked() {
	if t.Status.finished() && !t.executionActive && !t.resultPending {
		t.closeDoneLocked()
	}
}

// NewState creates task state with the standard execution budgets and defaults.
func NewState(id int64, owner types.ObjID, tickLimit int64, secondsLimit float64) *State {
	t := &State{}
	t.Init(id, owner, tickLimit, secondsLimit)
	return t
}

// Init initializes fresh, unpublished state in place. This lets its executable
// owner embed State without allocating a second object or copying a used mutex.
// It must not be called after the state has been shared or used.
func (t *State) Init(id int64, owner types.ObjID, tickLimit int64, secondsLimit float64) {
	now := time.Now()
	*t = State{
		ID:            id,
		Owner:         owner,
		Programmer:    owner,     // Default programmer is owner
		Kind:          TaskInput, // Default to input task
		Status:        TaskCreated,
		StartTime:     now,
		QueueTime:     now,
		TicksUsed:     0,
		TicksLimit:    tickLimit,
		SecondsLimit:  secondsLimit,
		CallStack:     make([]types.ActivationFrame, 0),
		TaskLocal:     types.NewEmptyMap(), // Default task_local is empty map (matches ToastStunt)
		WakeValue:     types.NewInt(0),     // Default wake value is 0 (matches LambdaMOO)
		ReadingPlayer: types.ObjNothing,
		Dobj:          types.ObjNothing, // Default to #-1 (NOTHING), matching Toast
		Iobj:          types.ObjNothing, // Default to #-1 (NOTHING), matching Toast
	}
}

// NewStateFull creates a task with full execution context.
func NewStateFull(id int64, owner types.ObjID, program *bytecode.Program, tickLimit int64, secondsLimit float64) *State {
	ctx := NewContext()
	ctx.Player = owner
	ctx.Programmer = owner
	ctx.TicksRemaining = tickLimit

	t := NewState(id, owner, tickLimit, secondsLimit)
	t.Program = program
	t.Context = ctx
	return t
}

// GetState returns the current state (thread-safe)
func (t *State) GetState() TaskState {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.Status
}

// SetState sets the state (thread-safe)
func (t *State) SetState(state TaskState) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.setStateLocked(state)
	if state != TaskRunning {
		t.notifyScheduleLocked()
	}
}

func (s TaskState) finished() bool {
	return s == TaskCompleted || s == TaskKilled
}

// SettledLocked reports whether scheduling is done with t: it has finished and
// its slice is no longer executing. A task that dies with an error is killed
// before its uncaught-error hook runs, and the task that forked it stays held
// until that slice ends, so the state alone does not settle it.
// The caller holds Mu.
func (t *State) SettledLocked() bool {
	if isolationprobe.Fault("finished-task-index") {
		return t.Status.finished()
	}
	return t.Status.finished() && !t.executionActive
}

// ExecutionActiveLocked reports whether the caller's locked task has a lease.
func (t *State) ExecutionActiveLocked() bool { return t.executionActive }

// setStateLocked is the only place a registered task's state changes, so the
// manager's index of unfinished tasks stays exact. The caller holds t.Mu.
func (t *State) setStateLocked(state TaskState) {
	was := t.SettledLocked()
	if t.Status == TaskSuspended {
		t.clearParkedWakeLocked()
	}
	if state == TaskRunning && t.Status != TaskRunning {
		t.started = true
		t.lockCallStack()
		t.hasStartFrame = len(t.CallStack) > 0
		if t.hasStartFrame {
			t.startFrame = t.CallStack[len(t.CallStack)-1]
		}
		t.callStackMu.Unlock()
	}
	if t.settlement != nil && state == TaskQueued && t.Status != TaskQueued {
		t.settlement.TaskBecameQueued(time.Time{})
	}
	previousReader := t.ReadWaiterLocked()
	t.suspending = t.executionActive && !state.finished() && state != TaskRunning &&
		(t.suspending || t.Status == TaskRunning)
	t.Status = state
	t.noteReadWaiterLocked(previousReader)
	if state != TaskQueued {
		t.wokenUnrun = false
		t.ranOnPastYin = false
	}
	t.noteChangedLocked()
	t.noteSettledLocked(was)
}

// setExecutionActiveLocked is the only place the execution lease changes, for
// the same reason. The caller holds t.Mu.
func (t *State) setExecutionActiveLocked(active bool) {
	was := t.SettledLocked()
	changed := t.executionActive != active
	if active && t.Status == TaskSuspended {
		t.clearParkedWakeLocked()
	}
	t.executionActive = active
	if !active {
		t.sliceStack, t.hasSliceStack = nil, false
		t.suspending = false
	}
	if changed && t.settlement != nil {
		t.settlement.TaskExecutionChanged(active, t.readier)
	}
	if changed {
		t.noteChangedLocked()
	}
	t.noteSettledLocked(was)
}

func (t *State) noteSettledLocked(was bool) {
	now := t.SettledLocked()
	if now {
		t.releaseInputLocked()
	}
	if now != was && t.settlement != nil {
		t.settlement.TaskSettled(now, t.cancelRequested)
	}
}

// Only a nonblocking channel send runs under the task lock; no scheduler or
// runtime callback may acquire locks in the reverse direction.
//
// While the execution lease is held no selector can run this task, and
// releasing the lease (SetExecutionActive(false)) always sends after clearing
// it. A send from inside the lease, such as suspend(0)'s suspend and resume,
// would only wake the dispatcher for a scan that cannot select the task, and
// the worker that holds it may roll the next slice over itself.
func (t *State) notifyScheduleLocked() {
	t.noteChangedLocked()
	if t.executionActive {
		return
	}
	select {
	case t.scheduleChanged <- struct{}{}:
	default:
	}
}

var indefiniteParkedWake time.Time

// ParkedWake returns a scheduling hint for a physically idle suspension.
// Ready tasks and unknown deadlines still use the locked readiness checks.
func (t *State) ParkedWake() (time.Time, bool) {
	if wake := t.parkedWake.Load(); wake != nil {
		return *wake, true
	}
	return time.Time{}, false
}

// PublishParkedWakeLocked lets ParkedWake answer for a task suspended now. The
// caller holds Mu.
func (t *State) PublishParkedWakeLocked() {
	if t.Status != TaskSuspended || t.executionActive || t.admissionPending {
		return
	}
	if t.WakeTime.IsZero() {
		t.parkedWake.Store(&indefiniteParkedWake)
		t.noteParkedLocked(indefiniteParkedWake, true)
		return
	}
	if current := t.parkedWake.Load(); current != nil && current.Equal(t.WakeTime) {
		return
	}
	wake := t.WakeTime
	t.parkedWake.Store(&wake)
	t.noteParkedLocked(wake, true)
}

func (t *State) clearParkedWakeLocked() {
	if t.parkedWake.Swap(nil) != nil {
		t.noteParkedLocked(time.Time{}, false)
	}
}

// Changes counts the transitions that can affect this task's selection. A
// decision made from the task's state is current while the count is unchanged.
func (t *State) Changes() uint64 { return t.changes.Load() }

func (t *State) noteChangedLocked() {
	t.forkRow.Store(nil)
	t.changes.Add(1)
	if observer, ok := t.settlement.(changeObserver); ok {
		observer.TaskChanged()
	}
}

func (t *State) noteParkedLocked(wake time.Time, parked bool) {
	if observer, ok := t.settlement.(parkedObserver); ok {
		observer.TaskParked(wake, parked)
	}
}

// ReadinessSnapshot explains the task-local gates without changing scheduling.
type ReadinessSnapshot struct {
	State             string    `json:"state"`
	ExecutionActive   bool      `json:"execution_active"`
	AdmissionPending  bool      `json:"admission_pending"`
	WaitingForInput   bool      `json:"waiting_for_input"`
	ExternalReadyAt   time.Time `json:"external_ready_at"`
	SuspendGeneration uint64    `json:"suspend_generation"`
}

func (t *State) ReadinessSnapshot() ReadinessSnapshot {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.ReadinessSnapshotLocked()
}

// ReadinessSnapshotLocked is ReadinessSnapshot for a caller holding Mu.
func (t *State) ReadinessSnapshotLocked() ReadinessSnapshot {
	return ReadinessSnapshot{State: t.Status.String(), ExecutionActive: t.executionActive,
		AdmissionPending: t.admissionPending, WaitingForInput: t.waitingForInput,
		ExternalReadyAt: t.execReadyAt, SuspendGeneration: t.suspendGen}
}

// ReadyDeadline reports the next time this task could be selected. Zero means
// no scheduled wake, including VMs whose physical execution has not ended.
func (t *State) ReadyDeadline(now time.Time) time.Time {
	if t.AwaitingReadier() {
		return time.Time{}
	}
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.readyDeadlineLocked(now)
}

func (t *State) readyDeadlineLocked(now time.Time) time.Time {
	if t.executionActive || t.admissionPending || t.waitingForInput {
		return time.Time{}
	}
	if t.Status == TaskSuspended {
		return t.WakeTime
	}
	if t.Status != TaskQueued {
		return time.Time{}
	}
	at := t.StartTime
	if t.WakeTime.After(at) {
		at = t.WakeTime
	}
	if at.Before(now) {
		return now
	}
	return at
}

// SetExecutionActive brackets physical VM execution, which can outlast its
// logical running state. Publishing the handoff must wake a sleeping selector.
func (t *State) SetExecutionActive(active bool) {
	var ended func()
	t.Mu.Lock()
	defer func() {
		t.Mu.Unlock()
		if ended != nil {
			ended()
		}
	}()
	t.setExecutionActiveLocked(active)
	if !active {
		ended, t.afterSlice = t.afterSlice, nil
		if t.Status != TaskSuspended {
			t.IsExecSuspended = false
			t.IsHTTPReadSuspended = false
		}
		if t.readHandoff != nil {
			close(t.readHandoff)
			t.readHandoff = nil
		}
		// Timers and reads return the connection to the player. Never
		// wait on input or disconnect work this worker must process.
		if t.Status != TaskQueued || t.waitingForInput || t.holdUntil != nil {
			t.releaseInputLocked()
		}
		t.setReadierLocked(nil)
		t.PublishParkedWakeLocked()
		t.notifyScheduleLocked()
	}
}

// AfterSlice has f called once, when the current slice has published its effects
// and ended. The scheduler can hold its locks then.
func (t *State) AfterSlice(f func()) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if first := t.afterSlice; first != nil {
		last := f
		f = func() { first(); last() }
	}
	t.afterSlice = f
}

// EndSlice calls the AfterSlice functions. Releasing the execution lease does
// so; only a hook that runs without a lease calls it by itself.
func (t *State) EndSlice() {
	t.Mu.Lock()
	ended := t.afterSlice
	t.afterSlice = nil
	t.Mu.Unlock()
	if ended != nil {
		ended()
	}
}

// StartExecution atomically checks cancellation and publishes VM ownership.
func (t *State) StartExecution() bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Status == TaskKilled {
		return false
	}
	t.setExecutionActiveLocked(true)
	t.setStateLocked(TaskRunning)
	t.sliceOrder, t.sliceStart = t.Order(), time.Now()
	return true
}

// NoteResumedSlice records that the task's current slice continues a
// suspended VM.
func (t *State) NoteResumedSlice() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.resumed = true
}

// ListedByQueuedTasks reports whether Toast's queued_tasks() lists the task
// (tasks.cc bf_queued_tasks): a suspended task; a queued fork, or a queued
// task with an activation to resume; and a running task Toast's serial
// scheduler would hold in a background queue (a fork, or a slice resumed from
// a suspension). A command, eval or server-hook task before its first slice
// is Toast's pending input, or runs at once, and is not listed. The state is
// read once, under the task's lock.
func (t *State) ListedByQueuedTasks() bool {
	if t.forkRow.Load() != nil {
		return true
	}
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	status := t.Status
	if t.suspending {
		status = TaskRunning
	}
	switch status {
	case TaskSuspended:
		return true
	case TaskQueued:
		if t.Kind == TaskForked || t.started {
			return true
		}
		_, frames := t.CallStackProgrammer(0)
		return frames > 0
	case TaskRunning:
		return t.Kind == TaskForked || t.resumed
	}
	return false
}

// WaitingForkLocked reports whether t is queued as a fork that has not started.
// BackgroundQueueOwner charges such a task to its Programmer. The caller holds
// Mu, and every change to the answer ends in changeObserver.
func (t *State) WaitingForkLocked() bool {
	return t.Status == TaskQueued && t.Kind == TaskForked && !t.started
}

// BackgroundQueueOwner reports the programmer charged for a pending background
// task. Executing tasks and WaitsOffQueue tasks are outside this queue.
func (t *State) BackgroundQueueOwner() (types.ObjID, bool) {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	switch t.Status {
	case TaskSuspended:
		if t.waitsOffQueueLocked() {
			return 0, false
		}
	case TaskQueued:
		if !t.wokenUnrun && t.Kind != TaskSuspendedTask && (t.Kind != TaskForked || t.started) {
			return 0, false
		}
	default:
		return 0, false
	}
	if programmer, frames := t.CallStackProgrammer(0); frames > 0 {
		return programmer, true
	}
	return t.Programmer, true
}

// TryClaimQueued atomically takes the execution claim for a queued task.
// Dispatchers must claim a task before handing it to runTask so two concurrent
// scheduling paths cannot execute the same saved VM.
func (t *State) TryClaimQueued() bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Status != TaskQueued || t.executionActive || t.waitingForInput {
		return false
	}
	t.setStateLocked(TaskRunning)
	return true
}

// ReserveAdmission keeps an unstarted VM inspectable while preventing duplicate
// dispatch by the input and background scheduling paths.
func (t *State) ReserveAdmission() bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Status != TaskQueued || t.executionActive || t.admissionPending || t.waitingForInput {
		return false
	}
	t.admissionPending = true
	t.noteChangedLocked()
	return true
}

func (t *State) ReleaseAdmission() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.admissionPending = false
	t.notifyScheduleLocked()
}

// ActivationSource provides immutable call metadata until its matching pop.
type ActivationSource interface {
	MaterializeActivation() types.ActivationFrame
}

// ActivationLink belongs to one running VM frame. Only its immutable call
// metadata may be read by an observer. The VM alone pushes and pops frames.
type ActivationLink struct {
	previous *ActivationLink
	source   ActivationSource
}

// LinkActivation publishes a verb activation without duplicating the VM frame.
// A concurrent reader can only detach the entire suffix, never push a link.
func (t *State) LinkActivation(link *ActivationLink, source ActivationSource) {
	link.source = source
	link.previous = t.pendingFrames.Load()
	if !t.pendingFrames.CompareAndSwap(link.previous, link) {
		link.previous = nil
		t.pendingFrames.Store(link)
	}
}

// lockCallStack takes a consistent snapshot of the published suffix. A pop
// that lost the race to Swap must wait for this lock before the VM can reuse
// any frame. Later calls link above the detached suffix.
func (t *State) lockCallStack() {
	t.callStackMu.Lock()
	if t.pendingFrames.Load() != nil {
		first := len(t.CallStack)
		for link := t.pendingFrames.Swap(nil); link != nil; link = link.previous {
			t.CallStack = append(t.CallStack, link.source.MaterializeActivation())
		}
		slices.Reverse(t.CallStack[first:])
	}
}

// DetachFrames makes the task independent of a VM released with live frames
// after a terminal abort. Ordinary returns already popped all their links.
func (t *State) DetachFrames() {
	t.lockCallStack()
	t.callStackMu.Unlock()
}

// PushFrame pushes an activation frame onto the call stack
func (t *State) PushFrame(frame types.ActivationFrame) {
	t.lockCallStack()
	t.CallStack = append(t.CallStack, frame)
	t.callStackMu.Unlock()
}

// PopFrame pops an activation frame from the call stack
func (t *State) PopFrame() {
	if top := t.pendingFrames.Load(); top != nil && t.pendingFrames.CompareAndSwap(top, top.previous) {
		return
	}
	t.lockCallStack()
	if len(t.CallStack) > 0 {
		t.CallStack = t.CallStack[:len(t.CallStack)-1]
	}
	t.callStackMu.Unlock()
}

// TrimCallStack removes activations above depth after a synchronous callback.
func (t *State) TrimCallStack(depth int) {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	depth = max(depth, 0)
	if depth < len(t.CallStack) {
		clear(t.CallStack[depth:])
		t.CallStack = t.CallStack[:depth]
	}
}

// PublishSliceStack records stack as what other tasks see of this task's
// call stack while its slice runs. stack must not be modified afterwards.
func (t *State) PublishSliceStack(stack []types.ActivationFrame) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.sliceStack, t.hasSliceStack = stack, true
}

// ObservedCallStack returns a copy of the call stack another task may see. A
// task whose slice is running shows the stack it published at the slice's
// start (or latest checkpoint): Toast runs one task at a time, so another
// task never observes frames of an unfinished slice (tasks.cc
// find_suspended_task finds only suspended and reading VMs).
func (t *State) ObservedCallStack() []types.ActivationFrame {
	t.Mu.RLock()
	if t.hasSliceStack {
		stack := slices.Clone(t.sliceStack)
		t.Mu.RUnlock()
		return stack
	}
	t.Mu.RUnlock()
	return t.GetCallStack()
}

// GetCallStack returns a copy of the call stack (thread-safe)
func (t *State) GetCallStack() []types.ActivationFrame {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	// Make a copy
	stack := make([]types.ActivationFrame, len(t.CallStack))
	copy(stack, t.CallStack)
	return stack
}

// VisitCallStack gives visit a read-only view of the stack for the duration
// of the callback. Visit must not retain the slice or call methods that lock
// the task or the call stack.
func (t *State) VisitCallStack(visit func([]types.ActivationFrame)) {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	visit(t.CallStack)
}

// CallStackProgrammer returns the programmer of the frame depth below the top
// (0 is the running frame) and the number of frames, without copying the
// stack. With fewer than depth+1 frames the programmer is ObjNothing.
func (t *State) CallStackProgrammer(depth int) (programmer types.ObjID, frames int) {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	frames = len(t.CallStack)
	if depth < 0 || depth >= frames {
		return types.ObjNothing, frames
	}
	return t.CallStack[frames-1-depth].Programmer, frames
}

// ClearCallStack removes every activation frame atomically.
func (t *State) ClearCallStack() {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	t.CallStack = nil
}

// RetryStateSnapshot returns the task fields needed to reconstruct a failed
// optimistic execution attempt. It copies the call stack while holding both
// locks so the stack and task fields describe the same attempt.
type RetrySnapshot struct {
	Context                              *Context
	CallStack                            []types.ActivationFrame
	TaskLocal, WakeValue                 types.Value
	WakeErrorAsValue                     bool
	TicksLimit                           int64
	SecondsLimit                         float64
	WakeTime                             time.Time
	ReadingPlayer, HTTPReadConnection    types.ObjID
	IsExecSuspended, IsHTTPReadSuspended bool
	ExecCommandName                      string
	order                                Order
}

func (t *State) RetryStateSnapshot() RetrySnapshot {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	return RetrySnapshot{
		Context: t.Context, CallStack: cloneActivationFrames(t.CallStack),
		TaskLocal: t.TaskLocal, WakeValue: t.WakeValue, WakeErrorAsValue: t.WakeErrorAsValue,
		TicksLimit: t.TicksLimit, SecondsLimit: t.SecondsLimit, WakeTime: t.WakeTime,
		ReadingPlayer: t.ReadingPlayer, IsExecSuspended: t.IsExecSuspended,
		IsHTTPReadSuspended: t.IsHTTPReadSuspended, HTTPReadConnection: t.HTTPReadConnection,
		ExecCommandName: t.ExecCommandName, order: t.Order(),
	}
}

// RestoreRetryState atomically publishes all task-owned state for a retry.
// The saved call stack stays private so another failed attempt can reuse it.
func (t *State) RestoreRetryState(saved RetrySnapshot) {
	callStack := cloneActivationFrames(saved.CallStack)
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	previousReader := t.ReadWaiterLocked()
	t.Result = types.Result{}
	t.CallStack = callStack
	t.TaskLocal = saved.TaskLocal
	t.WakeValue = saved.WakeValue
	t.WakeErrorAsValue = saved.WakeErrorAsValue
	t.WakeTime = saved.WakeTime
	t.PublishParkedWakeLocked()
	t.ReadingPlayer = saved.ReadingPlayer
	t.IsExecSuspended = saved.IsExecSuspended
	t.IsHTTPReadSuspended = saved.IsHTTPReadSuspended
	t.HTTPReadConnection = saved.HTTPReadConnection
	t.ExecCommandName = saved.ExecCommandName
	t.SetOrder(saved.order)
	t.CreatedForks = nil
	// The runtime replays both budgets from where this slice started
	// (sliceEntryTicks, sliceEntryCPU). Only a real wake starts new ones.
	t.Context = saved.Context
	t.noteReadWaiterLocked(previousReader)
}

// ContextValue returns the current execution context pointer safely.
func (t *State) ContextValue() *Context {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.Context
}

// SetTopFrameProgrammer updates the programmer of the current activation frame.
// The update must happen while holding the lock: returning a pointer into
// CallStack would allow a concurrent append to move the slice before the caller
// writes through the pointer.
func (t *State) SetTopFrameProgrammer(who types.ObjID) bool {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	if len(t.CallStack) == 0 {
		return false
	}
	t.CallStack[len(t.CallStack)-1].Programmer = who
	return true
}

func (t *State) SetTopFrameBuiltinCaller(name string, pc int) {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	if len(t.CallStack) > 0 {
		frame := &t.CallStack[len(t.CallStack)-1]
		frame.BuiltinCaller, frame.BuiltinPC = name, pc
	}
}

// UpdateLineNumber updates the line number of the top activation frame
func (t *State) UpdateLineNumber(line int) {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	if len(t.CallStack) > 0 {
		t.CallStack[len(t.CallStack)-1].LineNumber = line
	}
}

// UpdateCallStackLineNumbers bulk-updates line numbers for all frames in the
// call stack.  lineNumbers[0] corresponds to CallStack[0], etc.  Extra
// entries in either slice are ignored.
func (t *State) UpdateCallStackLineNumbers(lineNumbers []int) {
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	for i := 0; i < len(lineNumbers) && i < len(t.CallStack); i++ {
		t.CallStack[i].LineNumber = lineNumbers[i]
	}
}

// UpdateCallStackRuntimeVariableSnapshots installs immutable local snapshots.
// Each snapshot corresponds to the activation at the same index.
func (t *State) UpdateCallStackRuntimeVariableSnapshots(snapshots []*types.RuntimeVariableSnapshot) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.suspending = false
	t.lockCallStack()
	defer t.callStackMu.Unlock()
	for i := 0; i < len(snapshots) && i < len(t.CallStack); i++ {
		t.CallStack[i].RuntimeVariables = types.None
		t.CallStack[i].RuntimeVariableSnapshot = snapshots[i]
	}
}

// TicksLeft returns remaining ticks
func (t *State) TicksLeft() int64 {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.TicksLimit - t.TicksUsed
}

// ResetExecutionBudget starts a fresh execution slice with both limits reset.
func (t *State) ResetExecutionBudget(ticks int64, seconds float64, start time.Time) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.TicksLimit = ticks
	t.TicksUsed = 0
	t.SecondsLimit = seconds
	t.cpuCheckAt.Store(0)
	t.cpu.spent = 0
	t.cpu.failed = false
	t.StartTime = start
	t.forkRow.Store(nil)
}

// SetCancelFunc publishes the cancellation function safely.
func (t *State) SetCancelFunc(cancel context.CancelFunc) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.CancelFunc = cancel
	if t.Status == TaskKilled && cancel != nil {
		cancel()
	}
}

// SetQueueSeq records the runtime's enqueue sequence under the task lock.
func (t *State) SetQueueSeq(sequence int64) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.setQueueSeqLocked(sequence)
}

func (t *State) setQueueSeqLocked(sequence int64) {
	t.QueueSeq = sequence
	t.forkRow.Store(nil)
	t.noteReadWaiterLocked(t.ReadWaiterLocked())
}

// PrepareYieldRequeue stamps a zero-delay suspension and its enqueue order as
// one atomic scheduling update.
func (t *State) PrepareYieldRequeue(sequence int64, now time.Time) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.waitingForInput = t.pendingInput != 0
	if t.WakeTime.IsZero() {
		t.WakeTime = now
	}
	t.setQueueSeqLocked(sequence)
}

// TrackInputHandoff is called before registering a new command. The signal
// closes on completion or the first suspension that cannot resume at once.
func (t *State) TrackInputHandoff() <-chan struct{} {
	t.inputHandoff = make(chan struct{})
	return t.inputHandoff
}

// TrackingInputHandoff reports that the command is still in its initial
// sequence of immediately runnable slices, even if the worker timed out.
func (t *State) TrackingInputHandoff() bool {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.inputHandoff != nil
}

func (t *State) releaseInputLocked() {
	if t.inputHandoff != nil {
		close(t.inputHandoff)
		t.inputHandoff = nil
	}
}

// YieldToCommit ends the current slice at a yin() that yields only to commit,
// and queues the task to run on.
func (t *State) YieldToCommit() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.suspendUntilLocked(time.Time{})
	t.commitYield, t.ranOnPastYin = true, true
	t.resumeLocked(types.NewInt(0))
}

// RanOnPastYin reports whether t is queued only to run on after YieldToCommit.
func (t *State) RanOnPastYin() bool {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.ranOnPastYin
}

// CommitYieldMarked reports whether YieldToCommit ended the last slice, without
// clearing the mark.
func (t *State) CommitYieldMarked() bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return t.commitYield
}

// TakeCommitYield reports and clears the YieldToCommit mark.
func (t *State) TakeCommitYield() bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	marked := t.commitYield
	t.commitYield = false
	return marked
}

// ForkFamily identifies a task together with every task forked from it,
// directly or through its forks. suspend(0) lets work a task started finish
// its slice first, and that is the work in its family.
func (t *State) ForkFamily() int64 {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.forkFamily != 0 {
		return t.forkFamily
	}
	return t.ID
}

// JoinForkFamily records that t was forked by parent.
func (t *State) JoinForkFamily(parent *State) {
	family := parent.ForkFamily()
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.forkFamily = family
}

// NoteCreatedAnonymous records an anonymous object this task created.
func (t *State) NoteCreatedAnonymous(id types.ObjID) {
	t.Mu.Lock()
	t.createdAnonymous = append(t.createdAnonymous, id)
	t.Mu.Unlock()
}

// TakeCreatedAnonymous returns and forgets the anonymous objects this task
// created since the last call.
func (t *State) TakeCreatedAnonymous() []types.ObjID {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	created := t.createdAnonymous
	t.createdAnonymous = nil
	return created
}

// SetReadier records the task whose fork made this task ready.
func (t *State) SetReadier(readier *State) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.setReadierLocked(readier)
}

// setReadierLocked replaces t's readier and keeps both readiers' counts.
func (t *State) setReadierLocked(readier *State) {
	if t.readier == readier {
		return
	}
	if t.readier != nil {
		t.readier.readied.Add(-1)
	}
	if readier != nil {
		readier.readied.Add(1)
	}
	t.readier = readier
	t.noteChangedLocked()
}

// MayHoldReadier reports whether some task's readier is t, so that
// PendingReadier on another task can name t. False is exact; true asks the
// caller to look.
func (t *State) MayHoldReadier() bool { return t.readied.Load() > 0 }

// Readier returns the recorded readier (the task whose fork or resume() readied
// this one), or nil. Unlike PendingReadier it applies no readiness condition.
func (t *State) Readier() *State {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.readier
}

// PendingReadier identifies a task whose next slice must follow this readied
// slice. Retain the relation through admission and physical execution, including
// retries and logical suspension. A future delayed fork does not hold its parent.
func (t *State) PendingReadier(now time.Time) *State {
	if wake, parked := t.ParkedWake(); parked && (wake.IsZero() || wake.After(now)) {
		return nil
	}
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.readier == nil || t.readier == t || t.readier.ID == 0 {
		return nil
	}
	if t.executionActive || t.Status == TaskRunning || (t.admissionPending && t.Status == TaskQueued) {
		return t.readier
	}
	if at := t.readyDeadlineLocked(now); !at.IsZero() && !at.After(now) {
		return t.readier
	}
	return nil
}

// AwaitingReadier reports whether the slice that forked or resumed this task
// is still executing. Toast runs a readied task only after that slice ends, so
// it observes everything the slice did; until then it stays queued. The
// readier's lease release notifies the scheduler. Lightweight server-hook
// tasks carry ID 0 and are exempt from this scheduler handoff.
func (t *State) AwaitingReadier() bool {
	t.Mu.RLock()
	readier := t.readier
	t.Mu.RUnlock()
	if readier == nil || readier == t || readier.ID == 0 {
		return false
	}
	readier.Mu.RLock()
	defer readier.Mu.RUnlock()
	return readier.executionActive
}

// NewInputReceipt records causally prior input without waiting inside its
// builtin. The receiver resolves it after its first slice (or on discard).
// read() delivery deliberately does not consult this zero-delay-yield fence.
func (t *State) NewInputReceipt() func() {
	t.Mu.Lock()
	t.pendingInput++
	t.Mu.Unlock()
	return sync.OnceFunc(func() {
		t.Mu.Lock()
		defer t.Mu.Unlock()
		t.pendingInput--
		if t.pendingInput == 0 && t.waitingForInput {
			t.waitingForInput = false
			t.notifyScheduleLocked()
		}
	})
}

// SchedulingSnapshot returns immutable heap ordering keys.
func (t *State) SchedulingSnapshot() (time.Time, time.Time, int64) {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.StartTime, t.WakeTime, t.QueueSeq
}

// ConsumeTick increments tick count and returns true if ticks remain
func (t *State) ConsumeTick() bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.TicksUsed++
	return t.TicksUsed < t.TicksLimit
}

// GetTaskLocal returns the task-local value
func (t *State) GetTaskLocal() types.Value {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.TaskLocal
}

// SetTaskLocal sets the task-local value
func (t *State) SetTaskLocal(val types.Value) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.TaskLocal = val
}

// IndefiniteSuspendStartTime is the sentinel StartTime stamped on an
// indefinitely-suspended task (suspend() with no/negative seconds). It mirrors
// ToastStunt's enqueue_suspended_task, which sets start_tv.tv_sec = INTNUM_MAX
// for an indefinite suspend (tasks.cc:1306-1307) so the task sorts AFTER every
// timed task in queued_tasks(). It is a far-future instant so the ascending
// queued_tasks comparator orders such tasks last. WakeTime is deliberately left
// zero so the runtime never auto-wakes it — only an explicit resume() does.
var IndefiniteSuspendStartTime = time.Unix(1<<62, 0)

// maxDurationSeconds is the most whole seconds a time.Duration holds.
const maxDurationSeconds = math.MaxInt64 / int64(time.Second)

// StartAfter returns the instant a MOO delay of seconds after now ends,
// mirroring ToastStunt's double_to_start_tv for fork and suspend
// (tasks.cc:102-112). A delay too long for a time.Duration (about 292 years)
// is added to now as whole seconds, so it lands in the far future. Toast
// converts NaN, and 2^63 seconds or more, to the least int64, and its sum wraps:
// such a task is ready at once.
func StartAfter(now time.Time, seconds float64) time.Time {
	if seconds < float64(maxDurationSeconds) {
		return now.Add(time.Duration(seconds * float64(time.Second)))
	}
	if math.IsNaN(seconds) || seconds >= 1<<63 {
		return time.Unix(now.Unix()+math.MinInt64, 0)
	}
	// A time.Time holds no second later than this; a later one reads as past.
	const latest = math.MaxInt64 - 62135596800 - 1
	whole := math.Floor(seconds)
	return time.Unix(min(now.Unix()+int64(whole), latest), int64(now.Nanosecond())+int64((seconds-whole)*float64(time.Second)))
}

// SuspendSeconds suspends this task using MOO duration semantics.
func (t *State) SuspendSeconds(seconds float64) {
	switch {
	case seconds < 0:
		// Indefinite suspension (requires explicit resume()). Stamp a
		// far-future StartTime sentinel so the task sorts LAST in
		// queued_tasks(), mirroring ToastStunt's INTNUM_MAX start_tv for an
		// indefinite suspend (tasks.cc:1306-1307). WakeTime stays zero so it
		// never auto-wakes — only an explicit resume() wakes it.
		t.SuspendIndefinite()
	case seconds == 0:
		// suspend(0) is a scheduler yield point; queue immediately.
		t.Suspend(0)
		_ = t.Resume(types.NewInt(0))
	default:
		t.Mu.Lock()
		t.SetOrder(t.sliceOrder.After(seconds))
		t.Mu.Unlock()
		t.suspendUntil(StartAfter(time.Now(), seconds))
	}
}

// Suspend suspends the task for a duration. A zero duration is a scheduler
// yield with no wake deadline, so any WakeTime left over from an earlier timed
// suspend is cleared rather than letting the scheduler treat the yield as due.
func (t *State) Suspend(duration time.Duration) {
	var wake time.Time
	if duration > 0 {
		wake = time.Now().Add(duration)
	}
	t.suspendUntil(wake)
}

// suspendUntil suspends the task until wake; a zero wake has no deadline.
func (t *State) suspendUntil(wake time.Time) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.suspendUntilLocked(wake)
}

func (t *State) suspendUntilLocked(wake time.Time) {
	t.setStateLocked(TaskSuspended)
	t.suspendGen++
	t.WakeTime = wake
	t.WakeValue = types.NewInt(0)
	t.PublishParkedWakeLocked()
	t.notifyScheduleLocked()
}

// SetSuspendedWakeTime changes an existing suspension's deadline without
// resetting its generation or pending wake value.
func (t *State) SetSuspendedWakeTime(wake time.Time) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.Status != TaskSuspended {
		return false
	}
	t.WakeTime = wake
	t.PublishParkedWakeLocked()
	t.notifyScheduleLocked()
	return true
}

// SuspendIndefinite suspends the task with no wake deadline (suspend() with
// no/negative seconds). The task waits for an explicit resume() and must never
// auto-wake, so WakeTime is cleared: a deadline left over from an earlier timed
// suspend would otherwise make the scheduler wake this suspension with 0 before
// the party it is waiting on delivers its value. StartTime is stamped with the
// far-future IndefiniteSuspendStartTime sentinel so the task sorts LAST in
// queued_tasks() (ascending by start time), matching ToastStunt's INTNUM_MAX
// start_tv.
func (t *State) SuspendIndefinite() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.suspendIndefiniteLocked()
}

// SuspendIndefiniteWithWakeErrorValue lets the waiter return an error as a value.
func (t *State) SuspendIndefiniteWithWakeErrorValue() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.WakeErrorAsValue = true
	t.suspendIndefiniteLocked()
}

// ThreadWaitLabel is the SuspendExec command of a task waiting for a background
// thread, which Toast's background_enumerator (background.cc) lists, kills and
// saves as it does a task in exec().
const ThreadWaitLabel = "waiting on thread"

// SetThreadHandle records the threads() handle the suspension gen waits on.
func (t *State) SetThreadHandle(gen uint64, handle int64) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.IsExecSuspended && t.suspendGen == gen {
		t.threadHandle = handle
	}
}

// execLabelLocked is what queued_tasks() and a checkpoint call the wait.
func (t *State) execLabelLocked() string {
	if t.threadHandle != 0 {
		return t.ExecCommandName + " " + strconv.FormatInt(t.threadHandle, 10)
	}
	return t.ExecCommandName
}

// externalPlaceLocked orders the tasks in Toast's external queues, which
// queued_tasks() lists after every other task: background threads, newest
// first, and then exec() (tasks.cc bf_queued_tasks).
func (t *State) externalPlaceLocked() int64 {
	const execPlace = 1 << 62
	switch {
	case !t.IsExecSuspended || t.ExecCommandName == "":
		return 0
	case t.ExecCommandName == ThreadWaitLabel:
		return execPlace - 1 - t.threadHandle
	}
	return execPlace
}

// SuspendExec installs the cancellation hook and the wait in one transition.
func (t *State) SuspendExec(command string, cancel context.CancelFunc) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.cancelRequested {
		return false
	}
	t.IsExecSuspended = true
	t.ExecCommandName = command
	t.threadHandle = 0
	t.ExecCancelFunc = cancel
	t.suspendIndefiniteLocked()
	return true
}

// SuspendHTTPRead records the connection and suspends the reader together.
func (t *State) SuspendHTTPRead(connection types.ObjID) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.IsHTTPReadSuspended = true
	t.HTTPReadConnection = connection
	t.suspendIndefiniteLocked()
}

func (t *State) suspendIndefiniteLocked() {
	t.setStateLocked(TaskSuspended)
	t.suspendGen++
	t.WakeTime = time.Time{}
	t.StartTime = IndefiniteSuspendStartTime
	t.PublishParkedWakeLocked()
	t.notifyScheduleLocked()
}

// SuspendGeneration identifies the task's current suspension. Every Suspend and
// SuspendIndefinite starts a new generation, so a completion that captured the
// generation at suspend time can tell (via ResumeGeneration) whether the task is
// still waiting on it or has since been retried, resumed by someone else, or
// suspended again.
func (t *State) SuspendGeneration() uint64 {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.suspendGen
}

// ResumeGeneration resumes the task like Resume, but only while it is still in
// the suspension identified by gen. A stale completion (one belonging to an
// abandoned attempt or an earlier suspension) is ignored and returns false.
func (t *State) ResumeGeneration(gen uint64, value types.Value) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.suspendGen != gen || !t.resumeLocked(value) {
		return false
	}
	// read_stdin(), like exec(), publishes an external readiness event.
	// Keep this under the task lock so the selector cannot consume it early.
	t.execReadyAt = time.Now()
	return true
}

// Resume resumes the task with a value
// Returns false if task is not suspended or is exec-suspended
func (t *State) Resume(value types.Value) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return t.resumeLocked(value)
}

func (t *State) resumeLocked(value types.Value) bool {
	if t.Status != TaskSuspended {
		return false
	}
	// Can't resume exec-suspended tasks - they must complete on their own or be killed
	if t.IsExecSuspended {
		return false
	}
	t.setStateLocked(TaskQueued)
	t.wokenUnrun = true
	t.notifyScheduleLocked()
	t.WakeValue = value
	// If input arrived during the slice that suspended it, the task row
	// still needs the HTTP connection and non-resumable status at commit.
	// Releasing the physical execution after publication clears the marker.
	if !t.executionActive {
		t.IsHTTPReadSuspended = false
	}
	// An indefinitely-suspended task carries the far-future
	// IndefiniteSuspendStartTime sentinel so it sorts last in queued_tasks().
	// Once explicitly resumed it must become runnable now, but the runtime's
	// readiness gate keys off StartTime (engine/runtime.go: !StartTime.After(now)),
	// so clear the sentinel back to now. runTask() re-stamps StartTime when the
	// resumed VM actually runs, so this only affects the brief queued window.
	if t.StartTime.Equal(IndefiniteSuspendStartTime) {
		t.StartTime = time.Now()
	}
	return true
}

// PendingWakeValue returns the value waiting to be delivered to the VM.
func (t *State) PendingWakeValue() types.Value {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return t.WakeValue
}

// TakeWakeValue transfers the pending value and its error handling to the VM.
func (t *State) TakeWakeValue() (types.Value, bool) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	value, errorAsValue := t.WakeValue, t.WakeErrorAsValue
	if !value.IsNone() {
		t.WakeValue = types.None
		t.WakeErrorAsValue = false
	}
	return value, errorAsValue
}

// SetWakeValue sets the value suspend() returns when the task's VM resumes.
func (t *State) SetWakeValue(value types.Value) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.WakeValue = value
}

// SetCommandOutputSuffix sets the framing suffix before the command runs.
func (t *State) SetCommandOutputSuffix(suffix string) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.commandOutputSuffix = suffix
}

// TakeCommandOutputSuffix consumes the framing suffix once across slices.
func (t *State) TakeCommandOutputSuffix() string {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	suffix := t.commandOutputSuffix
	t.commandOutputSuffix = ""
	return suffix
}

// NoteRowVersion records that the task has seen version of its store row.
func (t *State) NoteRowVersion(version uint64) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.noteRowVersionLocked(version)
}

// noteRowVersionLocked reports whether version is newer than any the task has
// seen, and records it if so. The caller holds Mu.
func (t *State) noteRowVersionLocked(version uint64) bool {
	if version <= t.rowVersion {
		return false
	}
	t.rowVersion = version
	return true
}

// KillAtRow applies a kill_task() published at version of the task's row,
// unless the task has already seen that version or a later one. It reports
// whether it killed the task.
func (t *State) KillAtRow(version uint64) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if !t.noteRowVersionLocked(version) {
		return false
	}
	return t.killLocked()
}

// ResumeAtRow applies a resume() published at version of the task's row by
// task readier, unless the task has already seen that version or a later one.
// A task waiting in suspend() is queued: Toast appends it to the ready queue at
// once, so the resume is stamped as a readiness event at now with enqueue order
// sequence, and an early resume of a timed suspension drops its future wake
// deadline. It then returns true and the caller enqueues it. A task already
// woken whose slice has not started gets the new value and keeps its place, as
// Toast's do_resume does. A running task reads its row itself.
func (t *State) ResumeAtRow(version uint64, value types.Value, readier *State, order Order, sequence int64, now time.Time) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if !t.noteRowVersionLocked(version) {
		return false
	}
	if t.resumeLocked(value) {
		t.setReadierLocked(readier)
		t.WakeTime = now
		// A scan that read the clock before this resume was applied must still
		// find t due, or the forks of its resumer run ahead of it.
		if t.StartTime.After(now) {
			t.StartTime = now
		}
		t.QueueSeq = sequence
		t.SetOrder(order)
		return true
	}
	if t.Status == TaskQueued && t.wokenUnrun && !t.executionActive {
		t.WakeValue = value
	}
	return false
}

// ResumeAndClaim resumes a suspended task directly into the running state.
// It is used by synchronous resume paths, where publishing TaskQueued even
// briefly would allow the ordinary scheduler to dispatch the same task.
func (t *State) ResumeAndClaim(value types.Value) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return t.resumeAndClaimLocked(value)
}

// ResumeReadingAndClaim checks the reader and claims its suspended slice
// together, so input selected before admission cannot wake a different read.
func (t *State) ResumeReadingAndClaim(player types.ObjID, value types.Value) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return t.ReadingPlayer == player && t.resumeAndClaimLocked(value)
}

func (t *State) resumeAndClaimLocked(value types.Value) bool {
	if t.Status != TaskSuspended || t.IsExecSuspended || t.executionActive {
		return false
	}
	t.setStateLocked(TaskRunning)
	t.ReadingPlayer = types.ObjNothing
	t.WakeValue = value
	t.IsHTTPReadSuspended = false
	if t.StartTime.Equal(IndefiniteSuspendStartTime) {
		t.StartTime = time.Now()
	}
	return true
}

// CompleteExec resumes an exec-suspended task with the subprocess result.
// Unlike Resume(), this works even when IsExecSuspended is true.
// Called from the exec goroutine when the subprocess finishes.
func (t *State) CompleteExec(value types.Value) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return t.completeExecLocked(value)
}

// CompleteExecGeneration completes the named external wait only if the task
// is still suspended in the attempt that started it. It also reports the task
// state observed under the same lock as the completion decision.
func (t *State) CompleteExecGeneration(gen uint64, value types.Value) (bool, TaskState) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if !t.IsExecSuspended || t.suspendGen != gen {
		return false, t.Status
	}
	return t.completeExecLocked(value), t.Status
}

func (t *State) completeExecLocked(value types.Value) bool {
	if t.Status != TaskSuspended {
		return false
	}
	// The original slice must still publish a non-resumable row if the child
	// completes before that slice releases its execution lease.
	if !t.executionActive {
		t.IsExecSuspended = false
	}
	t.ExecCancelFunc = nil
	t.ExecCommandName = ""
	t.threadHandle = 0
	t.setStateLocked(TaskQueued)
	t.wokenUnrun = true
	t.notifyScheduleLocked()
	t.execReadyAt = time.Now()
	t.WakeValue = value
	t.WakeErrorAsValue = false
	if t.StartTime.Equal(IndefiniteSuspendStartTime) {
		t.StartTime = time.Now()
	}
	return true
}

// ExecReadyTime returns when an external result made the task ready.
func (t *State) ExecReadyTime() time.Time {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.execReadyAt
}

// TakeExecReadyTime consumes the observation timestamp once, under the task lock.
func (t *State) TakeExecReadyTime() time.Time {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	ready := t.execReadyAt
	t.execReadyAt = time.Time{}
	return ready
}

// WakeDue reports whether a suspended task has a timed wake deadline due.
func (t *State) WakeDue(now time.Time) bool {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.wakeDueLocked(now)
}

// ResumeDue resumes a suspension whose deadline has arrived. A new timed wait
// returns zero. A native checkpoint can also encode a ready continuation as a
// timed wait, with an already published resume value.
func (t *State) ResumeDue(now time.Time) bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if !t.wakeDueLocked(now) {
		return false
	}
	eligibleAt := t.WakeTime
	if !t.resumeLocked(t.WakeValue) {
		return false
	}
	if t.settlement != nil {
		t.settlement.TaskBecameQueued(eligibleAt)
	}
	return true
}

func (t *State) wakeDueLocked(now time.Time) bool {
	return t.Status == TaskSuspended && !t.WakeTime.IsZero() && !t.WakeTime.After(now)
}

// Kill kills the task
func (t *State) Kill() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.killLocked()
}

func (t *State) killLocked() bool {
	if t.Status == TaskCompleted {
		return false
	}
	t.cancelRequested = true
	if t.cancelKill != nil {
		t.cancelKill()
	}
	t.setStateLocked(TaskKilled)
	t.notifyScheduleLocked()
	if t.CancelFunc != nil {
		t.CancelFunc()
	}
	// If the task is exec-suspended, cancel the subprocess
	if t.ExecCancelFunc != nil {
		t.ExecCancelFunc()
		t.ExecCancelFunc = nil
	}
	t.IsExecSuspended = false
	t.ExecCommandName = ""
	t.threadHandle = 0
	t.IsHTTPReadSuspended = false
	t.closeDoneIfSettledLocked()
	return true
}

// KillContext is canceled by an explicit task kill, even between slices.
func (t *State) KillContext() context.Context {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.killContext == nil {
		t.killContext, t.cancelKill = context.WithCancel(context.Background())
		if t.cancelRequested {
			t.cancelKill()
		}
	}
	return t.killContext
}

func (t *State) CancellationRequested() bool {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.cancelRequested
}

// ToQueuedTaskInfo returns task info for queued_tasks().
// The optional final map is present when queued_tasks(1) requests variables.
// Format: {task_id, start_time, clock_id, bg_ticks, programmer, verb_loc, verb_name, line, this, bytes[, variables]}
// Note: For primitive prototype calls, 'this' is #-1 (matching Toast).
func (t *State) ToQueuedTaskInfo(includeVariables bool) types.Value {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.Status != TaskRunning && !t.suspending {
		t.lockCallStack()
		defer t.callStackMu.Unlock()
	}
	frame := t.queuedTaskFrameLocked()
	start, _ := t.queuedTaskStartLocked(&frame)
	return t.toQueuedTaskInfoLocked(&frame, start, includeVariables)
}

// QueuedTaskEntry carries the receiver for visibility checks and, in list mode,
// the immutable sorting keys and MOO row from the same activation.
type QueuedTaskEntry struct {
	StartTime  time.Time
	Reading    bool
	QueueSeq   int64
	ID         int64
	Programmer types.ObjID
	This       types.Value
	Info       types.Value
	External   int64 // place among the waits Toast lists after its own queues; zero for any other task
}

// Resumed returns the entry as it is once a resume() at readyAt is applied to
// the task, with sequence its place among the tasks ready at the same time. A
// task that was ready before then keeps its place (tasks.cc do_resume).
func (e *QueuedTaskEntry) Resumed(readyAt time.Time, sequence int64) *QueuedTaskEntry {
	if !e.StartTime.After(readyAt) {
		return e
	}
	resumed := *e
	resumed.StartTime, resumed.QueueSeq = readyAt, sequence
	resumed.Info = e.Info.Set(2, types.NewInt(listedStartSeconds(readyAt)))
	return &resumed
}

// listedStartSeconds is start as queued_tasks() shows it, in whole seconds.
func listedStartSeconds(start time.Time) int64 {
	if start.Equal(IndefiniteSuspendStartTime) {
		return math.MaxInt64
	}
	return start.Add(500 * time.Millisecond).Unix()
}

// QueuedTaskSnapshot skips other programmers' tasks when programmer is non-nil.
// A task that finished after the caller found it is in no queue and has no row.
// Count mode only captures the receiver needed for visibility. The entry is
// shared with other callers.
func (t *State) QueuedTaskSnapshot(programmer *types.ObjID, includeVariables, countOnly bool) (*QueuedTaskEntry, bool) {
	if row := t.forkRow.Load(); row != nil && !includeVariables {
		return row, programmer == nil || row.Programmer == *programmer
	}
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.Status.finished() {
		return nil, false
	}
	if t.Status != TaskRunning && !t.suspending {
		t.lockCallStack()
		defer t.callStackMu.Unlock()
	}
	frame := t.queuedTaskFrameLocked()
	start, reading := t.queuedTaskStartLocked(&frame)
	if programmer != nil && frame.Programmer != *programmer {
		return nil, false
	}
	entry := &QueuedTaskEntry{Programmer: frame.Programmer, This: frame.ThisValue}
	if !countOnly {
		entry.StartTime, entry.Reading, entry.QueueSeq, entry.ID = start, reading, t.QueueSeq, t.ID
		entry.Info = t.toQueuedTaskInfoLocked(&frame, start, includeVariables)
		entry.External = t.externalPlaceLocked()
		if !includeVariables && t.Status == TaskQueued && t.Kind == TaskForked && !t.started {
			t.forkRow.Store(entry)
		}
	}
	return entry, true
}

// queuedTaskStartLocked publishes a reader under its connection's player,
// replacing the programmer from the copied frame only for this listing.
func (t *State) queuedTaskStartLocked(frame *types.ActivationFrame) (time.Time, bool) {
	if t.Status == TaskSuspended && !t.wokenUnrun {
		switch {
		case t.ReadingPlayer != types.ObjNothing:
			frame.Programmer = t.ReadingPlayer
			return time.Unix(-1, 0), true
		case t.IsHTTPReadSuspended:
			frame.Programmer = t.HTTPReadConnection
			return time.Unix(-1, 0), true
		}
	}
	return t.queuedStartLocked(), false
}

// queuedStartLocked is Toast's start_tv for the task: the wake time of a task
// woken or due to wake from a suspension (tasks.cc enqueue_suspended_task and
// do_resume), otherwise a fork's scheduled start or the indefinite-suspend
// sentinel.
func (t *State) queuedStartLocked() time.Time {
	if !t.WakeTime.IsZero() {
		return t.WakeTime
	}
	return t.StartTime
}

func (t *State) queuedTaskFrameLocked() types.ActivationFrame {
	// A running task is listed as it stood when its slice started.
	if t.Status == TaskRunning || t.suspending {
		if t.hasStartFrame {
			return t.startFrame
		}
	} else if len(t.CallStack) > 0 {
		return t.CallStack[len(t.CallStack)-1]
	}
	return types.ActivationFrame{
		Verb: t.VerbName, VerbLoc: t.VerbLoc, LineNumber: 1,
		Programmer: t.Programmer, This: t.This, ThisValue: types.None,
	}
}

func (t *State) toQueuedTaskInfoLocked(topFrame *types.ActivationFrame, start time.Time, includeVariables bool) types.Value {
	// Toast lists stored verb names, or "Input to EVAL" for an eval activation.
	verbName := topFrame.TracebackVerb()
	if topFrame.IsEvalFrame {
		verbName = "Input to EVAL"
	} else if verbName == "" {
		verbName = topFrame.Verb
	}
	thisVal := topFrame.ThisValue
	if thisVal.IsNone() {
		thisVal = types.NewObj(topFrame.This)
	}

	startValue := types.NewInt(listedStartSeconds(start))
	// An exec waiter is in Toast's external queue, listed by listing_closure
	// with a status string and never with variables (tasks.cc).
	execWaiter := t.IsExecSuspended && t.ExecCommandName != ""
	if execWaiter {
		startValue = types.NewStr(t.execLabelLocked())
	}
	line := topFrame.LineNumber
	// Toast lists a restored fork's unstarted main vector at its initial line 1.
	// The compiled body still uses its saved source origin when it executes.
	if t.Status == TaskQueued && !t.started && t.ForkInfo != nil && t.ForkInfo.Body == nil {
		line = 1
	}

	values := []types.Value{
		types.NewInt(t.ID),                // [1] task_id
		startValue,                        // [2] start_time or exec executable label
		types.NewInt(0),                   // [3] obsolete clock ID
		types.NewInt(30000),               // [4] DEFAULT_BG_TICKS (obsolete)
		types.NewObj(topFrame.Programmer), // [5] programmer
		types.NewObj(topFrame.VerbLoc),    // [6] verb_loc
		types.NewStr(verbName),            // [7] verb_name
		types.NewInt(int64(line)),         // [8] line_number
		thisVal,                           // [9] this
		types.NewInt(t.queuedTaskBytesLocked(topFrame)), // [10] bytes
	}
	if includeVariables && !execWaiter {
		// Before its first yield a fork has only its creation environment.
		// Once it yields, the selected activation has the locals for this row.
		if t.ForkInfo != nil && topFrame.RuntimeVariableSnapshot == nil && topFrame.RuntimeVariables.Type() != types.TYPE_MAP {
			forkIDName := types.RuntimeVariableName(t.ForkInfo.VarName)
			variablePairs := make([][2]types.Value, 0, len(t.ForkInfo.Variables)+1)
			for name, value := range t.ForkInfo.Variables {
				// Toast's make_rt_var_map lists bound variables only.
				if value.IsUnbound() {
					continue
				}
				name = types.RuntimeVariableName(name)
				if name != forkIDName {
					variablePairs = append(variablePairs, [2]types.Value{types.NewStr(name), value})
				}
			}
			if forkIDName != "" {
				// The fork variable holds the child's ID in its queued environment.
				variablePairs = append(variablePairs, [2]types.Value{types.NewStr(forkIDName), types.NewInt(t.ID)})
			}
			values = append(values, types.NewMap(variablePairs))
		} else {
			values = append(values, topFrame.RuntimeVariableMap())
		}
	}
	return types.NewList(values)
}

// HoldUntil keeps the task's next slice from being dispatched until signal is
// closed, then requests a scheduling scan.
func (t *State) HoldUntil(signal <-chan struct{}) {
	select {
	case <-signal:
		return
	default:
	}
	t.Mu.Lock()
	t.holdUntil = signal
	t.noteChangedLocked()
	t.Mu.Unlock()
	go func() {
		<-signal
		t.Mu.Lock()
		if t.holdUntil == signal {
			t.holdUntil = nil
		}
		t.notifyScheduleLocked()
		t.Mu.Unlock()
	}()
}

// Held reports whether a HoldUntil signal is still open.
func (t *State) Held() bool {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.holdUntil == nil {
		return false
	}
	select {
	case <-t.holdUntil:
		return false
	default:
		return true
	}
}
