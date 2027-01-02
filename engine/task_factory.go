package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// foregroundTaskLimits and backgroundTaskLimits read the limits committed in
// store's $server_options at the moment a task starts or resumes (see
// builtins.TaskLimits). A nil store reads the defaults.
func foregroundTaskLimits(store *dbstore.Store) (int64, float64) {
	return builtins.TaskLimits(store.DirectTxn(), false)
}

func backgroundTaskLimits(store *dbstore.Store) (int64, float64) {
	return builtins.TaskLimits(store.DirectTxn(), true)
}

func configureVMStackLimit(machine *vm.VM, session *builtins.Session) {
	machine.MaxStackDepth = session.GetMaxStackDepth(machine.Store)
}

// QueueTask adds a task to the execution runtime.
func (s *Runtime) QueueTask(t *Task) int64 {
	return s.queueTask(t, true)
}

// queueTask adds t, giving it its row now when withRow is set.
func (s *Runtime) queueTask(t *Task, withRow bool) int64 {
	s.registerQueuedTask(t, withRow)
	s.publishQueuedTask(t)
	return t.ID
}

// registerQueuedTask puts t in the catalog, where it counts against its
// programmer's queue quota. The caller must then publish it.
func (s *Runtime) registerQueuedTask(t *Task, withRow bool) {
	s.mu.Lock()

	if ctx := t.ContextValue(); ctx != nil && ctx.Store == nil && ctx.StoreTxn == nil {
		s.populateContextDependencies(ctx)
	}
	t.SetState(task.TaskQueued)
	s.taskManager.registerTask(t, withRow)
	s.mu.Unlock()
}

// publishQueuedTask makes a registered task selectable.
func (s *Runtime) publishQueuedTask(t *Task) {
	// The registered task is now a GC root. Do not retain the runtime mutex
	// while waiting for a scheduler scan to finish and accept its heap entry.
	s.scheduler.Enqueue(t)
	// Signal only once the heap insertion is visible.
	s.taskManager.NotifyScheduleChange()
}

// CreateForegroundTask creates a foreground task (user command)
func (s *Runtime) CreateForegroundTask(player types.ObjID, program *bytecode.Program) int64 {
	taskID := s.newTaskID()
	ticks, seconds := foregroundTaskLimits(s.store)
	t := NewTaskFull(taskID, player, program, ticks, seconds)
	s.populateContextDependencies(t.Context)
	t.StartTime = time.Now()
	t.ForkCreator = s // Give the task access to the runtime for forks.
	// Set wizard flag based on player
	return s.QueueTask(t)
}

// ErrServerVerbNotFound reports that a server hook verb does not exist on its
// handler object (Toast: run_server_task_setting_id "simulates an empty verb").
var ErrServerVerbNotFound = errors.New("server verb not found")

// RunServerVerbTask runs a server-initiated hook verb through the normal
// engine/task machinery until it completes or reaches its first suspend.
func (s *Runtime) RunServerVerbTask(objID types.ObjID, verbName string, args []types.Value, player types.ObjID) (types.Result, error) {
	return s.runServerVerbTask(objID, verbName, args, player, "", nil, nil, true)
}

// RunServerVerbTaskWithArgstr is RunServerVerbTask for the command-line hooks
// (#0:do_command and friends), which also see the typed line as argstr. It is
// Barn's run_server_task_setting_id (Toast tasks.cc): the hook is a real,
// registered task run synchronously on the caller's goroutine until it returns
// or first suspends. A suspended hook stays registered and resumes through the
// scheduler like any other task, so a suspend() reached from inside the hook —
// for example a room's enterfunc under a move() the hook dispatched — is
// honored rather than dropped with the throwaway CallVerbWithArgstr VM. The
// returned Result carries Flow == FlowSuspend in that case; callers that mirror
// Toast's do_command_task treat any outcome other than a normal return as
// "handled". onStart, if non-nil, receives the task ID before the task runs.
// A missing verb is reported as ErrServerVerbNotFound.
func (s *Runtime) RunServerVerbTaskWithArgstr(objID types.ObjID, verbName string, args []types.Value, player types.ObjID, argstr string, onStart func(int64)) (types.Result, error) {
	return s.runServerVerbTask(objID, verbName, args, player, argstr, onStart, nil, false)
}

// CommandWorker waits for each command slice before accepting the next.
// Close the fallback clock before the connection waits for input.
type CommandWorker struct {
	runtime  *Runtime
	cpu      task.CPUWorker
	borrowed bool
	declined declinedHook
}

// declinedHook is a do_command task that returned false. The command verb the
// server runs next is the same task: it has the same number and task_local()
// value (do_command_task, tasks.cc).
type declinedHook struct {
	id    int64 // 0 when the verb starts a task of its own
	local types.Value
	roots *admissionRoot // no VM holds local until the verb starts
}

func (h *declinedHook) drop() {
	if h.roots != nil {
		h.roots.release()
	}
	*h = declinedHook{}
}

func (s *Runtime) NewCommandWorker() *CommandWorker {
	return &CommandWorker{runtime: s}
}

// clock returns nil for a caller without a worker, and when none is left.
func (w *CommandWorker) clock() *task.CPUWorker {
	if w == nil {
		return nil
	}
	if !w.borrowed {
		// The number of connections is independent of the number of workers.
		// Limit retained clocks and never make nested work wait for one.
		select {
		case w.runtime.scheduler.inputClocks <- struct{}{}:
			w.borrowed = true
		default:
			return nil
		}
	}
	return &w.cpu
}

func (w *CommandWorker) Close() {
	w.declined.drop()
	if w.borrowed {
		w.cpu.Close()
		<-w.runtime.scheduler.inputClocks
		w.borrowed = false
	}
}

func (w *CommandWorker) RunDoCommand(handler types.ObjID, args []types.Value, player types.ObjID, argstr string, onStart func(int64)) (types.Result, error) {
	w.declined.drop()
	t, result, err := w.runtime.launchServerVerbTask(handler, "do_command", args, player, argstr,
		serverHookOptions{worker: w, onStart: onStart})
	if err == nil && result.Flow != types.FlowSuspend && result.Flow != types.FlowException && !result.Val.Truthy() {
		w.declined.id, w.declined.local = t.ID, t.GetTaskLocal()
		if w.declined.local.MayHoldFinalizable() {
			w.declined.roots = w.runtime.pinAdmissionRoots(types.ObjNothing, []types.Value{w.declined.local})
		}
	}
	return result, err
}

func (s *Runtime) runServerVerbTask(objID types.ObjID, verbName string, args []types.Value, player types.ObjID, argstr string, onStart func(int64), scope *admission.Scope, system bool) (types.Result, error) {
	_, result, err := s.launchServerVerbTask(objID, verbName, args, player, argstr,
		serverHookOptions{scope: scope, system: system, onStart: onStart})
	return result, err
}

// CreateLoginHookTask runs a login-hook verb (do_login_command and friends) as
// a real, registered, resumable engine task. Unlike CallVerbWithArgstr's
// throwaway task, this task participates in the normal task machinery, so a
// read() inside the login flow suspends and resumes correctly across an
// arbitrary number of input round-trips (username, password, ...). The task is
// run synchronously on the caller's goroutine to completion or to its first
// read() suspend (so login state is settled before the next input line is
// read); a suspended task stays registered and resumes when the next line is
// delivered via deliverToReadingTask. When the task finally returns, onComplete
// is invoked with the terminal result so the caller can log the player in.
// Returns the task ID, or an error if the verb cannot be found/compiled (e.g.
// no do_login_command on the listener).
// onStart, if non-nil, is invoked with the task ID after the task is
// registered but before it runs, so callers can record the in-flight task ID
// (for disconnect cancellation) before onComplete can clear it on a task that
// completes synchronously without suspending.
func (s *Runtime) CreateLoginHookTask(objID types.ObjID, verbName string, args []types.Value, player types.ObjID, argstr string, onStart func(int64), onComplete func(types.Result)) (int64, error) {
	t, _, err := s.launchServerVerbTask(objID, verbName, args, player, argstr,
		serverHookOptions{login: true, onStart: onStart, onComplete: onComplete})
	if t == nil {
		return 0, err
	}
	return t.ID, err
}

type serverHookOptions struct {
	scope         *admission.Scope
	worker        *CommandWorker
	system, login bool
	onStart       func(int64)
	onComplete    func(types.Result)
	// reports is the task whose run the hook reports. Toast runs the hook as
	// that task: it has the same number and task_local() value.
	reports *Task
}

func (s *Runtime) escapeServerHookArguments(args []types.Value) {
	for _, arg := range args {
		s.store.MarkFinalizersEscaped(arg)
	}
}

// launchServerVerbTask waits synchronously for the hook through its
// first slice, and leaves a suspended task registered for the scheduler.
func (s *Runtime) launchServerVerbTask(objID types.ObjID, verbName string, args []types.Value, player types.ObjID, argstr string, options serverHookOptions) (*Task, types.Result, error) {
	if !options.login {
		// The hook's task holds its arguments, and so does whoever passed them.
		s.escapeServerHookArguments(args)
	}
	scope := options.scope
	ownsScope := scope == nil
	if ownsScope {
		roots := s.pinAdmissionRoots(objID, args)
		defer roots.release()
		var err error
		scope, err = s.enterInput(player, options.system)
		if err != nil {
			return nil, types.Result{}, err
		}
		defer scope.Finish()
	}

	verb, defObjID, err := s.store.DirectTxn().FindCallableVerb(objID, verbName)
	if err != nil {
		if options.login {
			return nil, types.Result{}, fmt.Errorf("find verb %s on #%d: %w", verbName, objID, err)
		}
		return nil, types.Result{}, fmt.Errorf("find verb %s on #%d: %w: %w", verbName, objID, ErrServerVerbNotFound, err)
	}
	program, diagnostics := s.registry.Compiler().CompileMOOWithKey(verb.Code, verb.CodeKey)
	if len(diagnostics) > 0 {
		return nil, types.Result{}, fmt.Errorf("compile %s on #%d: %s", verbName, defObjID, diagnostics[0].Error())
	}
	reports := options.reports
	var taskID int64
	if reports != nil && s.giveUpTaskNumber(reports) {
		taskID = reports.ID
	} else {
		taskID = s.newTaskID()
	}
	ticks, seconds := foregroundTaskLimits(s.store)
	t := NewTaskFull(taskID, player, program, ticks, seconds)
	if reports != nil {
		local := reports.GetTaskLocal()
		s.store.MarkFinalizersEscaped(local)
		t.SetTaskLocal(local)
	}
	s.populateContextDependencies(t.Context)
	t.StartTime = time.Now()
	t.Programmer = verb.Owner
	t.Context.Programmer = verb.Owner
	t.Context.ServerInitiated = true
	t.LoginHook = options.login
	t.VerbName = verbName
	t.launchVerb = launchMetadataFor(verb)
	t.resolveVerb = func(tx *dbstore.StoreTxn) (command.VerbMatch, bool) {
		verb, definer, err := tx.FindCallableVerb(objID, verbName)
		return command.VerbMatch{Verb: verb, This: objID, VerbLoc: definer}, err == nil
	}
	t.VerbLoc = defObjID
	t.This = objID
	t.Caller = types.ObjNothing
	t.Argstr = argstr
	if !options.system && player != types.ObjNothing {
		t.SetOrder(task.ConnectionOrder(player))
	}
	t.VerbArgsValues = append([]types.Value(nil), args...)
	t.ForkCreator = s

	if options.login {
		// Login escapes only after successful lookup and task creation.
		s.escapeServerHookArguments(args)
		t.SetOnComplete(options.onComplete)
	}

	t.SetState(task.TaskQueued)
	s.taskManager.registerForeground(t)
	if options.onStart != nil {
		options.onStart(t.ID)
	}

	// Return this slice's outcome; a worker may already have resumed a
	// suspended hook and replaced its stored task result.
	result, err := s.runTaskAdmittedWithContext(t, scope, ownsScope, nil, nil, options.worker.clock())
	if errors.Is(err, ErrVerbGone) {
		s.settleTaskResult(t, err)
		return nil, types.Result{}, fmt.Errorf("find verb %s on #%d: %w", verbName, objID, ErrServerVerbNotFound)
	}
	if err == nil || options.login {
		s.settleTaskResult(t, err)
	}
	return t, result, err
}

// CreateBackgroundTask creates a background task (fork)
func (s *Runtime) CreateBackgroundTask(player types.ObjID, program *bytecode.Program, delay time.Duration) int64 {
	taskID := s.newTaskID()
	ticks, seconds := backgroundTaskLimits(s.store)
	t := NewTaskFull(taskID, player, program, ticks, seconds)
	s.populateContextDependencies(t.Context)
	t.StartTime = time.Now().Add(delay)
	t.ForkCreator = s // Give the task access to the runtime for forks.
	// Set wizard flag based on player
	return s.QueueTask(t)
}

// Fork creates a forked task with a delay
func (s *Runtime) Fork(ctx *task.Context, program *bytecode.Program, delay time.Duration) int64 {
	return s.CreateBackgroundTask(ctx.Player, program, delay)
}

// CreateForkedTask creates a forked child task from a bytecode VM fork yield.
// Implements task.ForkCreator interface.
func (s *Runtime) CreateForkedTask(parent *task.State, forkInfo *types.ForkInfo) int64 {
	t := s.registerForkedTask(parent, forkInfo)
	if t == nil {
		return 0
	}
	s.publishQueuedTask(t)
	return t.ID
}

// registerForkedTask creates and registers a child without publishing it, so
// a quota check can release its lock before waiting for the scheduler. The
// child cannot be selected before its parent's slice ends in either case. It
// returns nil for an unknown or invalid fork body.
func (s *Runtime) registerForkedTask(parent *task.State, forkInfo *types.ForkInfo) *Task {
	taskID := s.newTaskID()
	programmer := parent.Programmer
	if parent.Context != nil {
		programmer = parent.Context.Programmer
	}

	forkProg := vm.ForkBodyProgram(forkInfo)
	if forkProg == nil {
		return nil
	}
	firstLine := forkProg.LineForIP(0)
	if firstLine <= 0 && forkInfo.Body != nil {
		firstLine = forkInfo.Body.FirstLine() // an empty body has no lines of its own
	}
	firstLine = max(firstLine, 1)

	ticks, seconds := backgroundTaskLimits(s.store)
	t := NewTaskFull(taskID, forkInfo.Player, nil, ticks, seconds)
	s.populateContextDependencies(t.Context)

	now := time.Now()
	delay := forkInfo.Delay
	t.StartTime = task.StartAfter(now, delay)
	t.Kind = task.TaskForked
	t.IsForked = true
	t.ForkInfo = forkInfo
	t.Programmer = programmer
	t.This = forkInfo.ThisObj
	t.Caller = forkInfo.Caller
	t.VerbName = forkInfo.Verb
	t.VerbLoc = forkInfo.VerbLoc
	t.ForkCreator = s
	t.TaskLocal = types.NewEmptyMap()
	t.JoinForkFamily(parent)
	order, _ := parent.Readied()
	t.SetOrder(order.After(delay))

	// Set up child's context
	t.Context.ThisObj = forkInfo.ThisObj
	t.Context.ThisValue = forkInfo.ThisValue
	t.Context.Player = forkInfo.Player
	t.Context.Programmer = programmer
	t.Context.Verb = forkInfo.Verb

	// Push initial activation frame for the fork body.
	// This matches MOO: forked tasks include a frame for the verb
	// context in which the fork statement appeared.
	t.PushFrame(types.ActivationFrame{
		This:       forkInfo.ThisObj,
		ThisValue:  forkInfo.ThisValue,
		Player:     forkInfo.Player,
		Programmer: programmer,
		Caller:     forkInfo.Caller,
		Verb:       forkInfo.Verb,
		StoredVerb: forkInfo.StoredVerb,
		VerbLoc:    forkInfo.VerbLoc,
		LineNumber: firstLine,
	})

	t.SetReadier(parent)
	// The child's row is written by the parent's commit, so no other task finds
	// the child before the parent's slice is published, and a parent attempt
	// that is discarded leaves no row behind. Until it starts, kill_task()
	// checks the programmer that forked it (Toast forked.a.progr).
	var parentTxn *dbstore.StoreTxn
	if parent != nil && parent.Context != nil {
		parentTxn = parent.Context.StoreTxn
	}
	if parentTxn != nil {
		parentTxn.StageTaskRow(taskID, dbstore.TaskRow{Owner: programmer, Status: dbstore.TaskRowRunning, By: parent.ID})
		s.stageForked(t, parentTxn)
	}
	if parent != nil {
		parent.CreatedForks = append(parent.CreatedForks, taskID)
		s.session.Coverage().Inherit(parent.ID, taskID)
	}
	s.registerQueuedTask(t, parentTxn == nil)
	return t
}

// ResumeTask resumes a suspended task
func (s *Runtime) ResumeTask(taskID int64, value types.Value) error {
	t := s.taskManager.GetTask(taskID)
	if t == nil {
		return ErrNotSuspended
	}

	if !t.Resume(value) {
		return ErrNotSuspended
	}
	return nil
}

// KillTask kills a running task
func (s *Runtime) KillTask(taskID int64, killerID types.ObjID) error {
	t := s.taskManager.GetTask(taskID)
	if t == nil {
		return ErrNotSuspended
	}

	// Permission check
	if t.Owner != killerID && !s.isWizard(killerID) {
		return ErrPermission
	}

	t.Kill()
	s.session.CancelHTTPReadTask(taskID)
	s.releaseFinishedTask(t, types.None)
	return nil
}

// WakeReadersFor resumes every task suspended on read() from a connection that
// has closed, raising E_INVARG in it. Toast does the same and nothing more:
// free_task_queue (src/tasks.cc:1001-1014) marks the queue unconnected and wakes
// its reader, and run_ready_tasks (src/tasks.cc:1656-1670) resumes that reader
// with E_INVARG. The connection's forked, suspended and running tasks are left
// alone. A woken reader that calls read() again gets E_INVARG at once, because
// the connection is no longer registered.
func (s *Runtime) WakeReadersFor(player types.ObjID) {
	for s.resumeReadingTask(player, types.NewErr(types.E_INVARG)) {
	}
}

// ResumeReadingTask delivers an input line to a task currently suspended on
// read() from the given player and runs it synchronously to completion or to
// its next read() suspend. Returns true if a reading task was found and
// resumed. Running synchronously (rather than flipping the task to TaskQueued
// and waiting for the ticker) closes the timing window in which a follow-up
// input line, arriving before the ticker re-ran the task, would not be found by
// FindReadingTask and would spawn a parallel do_login_command.
func (s *Runtime) ResumeReadingTask(player types.ObjID, line string) bool {
	return s.resumeReadingTask(player, types.NewStr(line))
}

func (s *Runtime) resumeReadingTask(player types.ObjID, value types.Value) bool {
	t := s.taskManager.FindReadingTask(player)
	if t == nil {
		return false
	}
	if handoff := t.ReadHandoff(player); handoff != nil {
		select {
		case <-handoff:
		case <-s.inputAdmissionContext.Done():
			return false
		}
	}
	admissionCtx, cancel := context.WithCancel(s.inputAdmissionContext)
	defer cancel()
	// A waiter does not own the slice's cancellation callback.
	killCtx := t.KillContext()
	stopKill := context.AfterFunc(killCtx, cancel)
	defer stopKill()
	if killCtx.Err() != nil {
		cancel()
	}
	scope, err := s.admission.Enter(admissionCtx, inputAdmissionKey(player))
	if err != nil {
		return false
	}
	defer scope.Finish()
	// Resume directly into a claimed state. Publishing TaskQueued here lets the
	// ticker select this saved VM before this goroutine enters runTask.
	if !t.ResumeReadingAndClaim(player, value) {
		return false
	}
	if _, err := s.runTaskAdmitted(t, scope, true); err != nil {
		slog.Error("task resume error",
			slog.Int64("task_id", t.ID),
			slog.Int64("this", int64(t.This)),
			slog.String("verb", t.VerbName),
			slog.Any("err", err))
	}
	s.settleTaskResult(t, nil)
	return true
}

// CleanupFinishedTasks removes settled tasks from the task manager. Without this, every task
// (including unauthenticated pre-login do_login_command tasks) accumulates
// forever — an unbounded-growth / DoS vector on the pre-auth path. Only
// terminal tasks are removed; suspended/queued/running tasks are left intact.
func (s *Runtime) CleanupFinishedTasks() {
	for _, t := range s.taskManager.cleanupCompletedTasks() {
		t.dropWaiting()
		if ctx := t.ContextValue(); ctx != nil {
			ctx.CommandDiagnostic.TaskFinished(t.ID, t.GetState().String())
		}
	}
}

// IsTaskLive reports whether a task with the given ID exists and is neither
// completed nor killed. Used to decide whether a connection already has an
// in-flight login task (so a second do_login_command must not be spawned).
func (s *Runtime) IsTaskLive(taskID int64) bool {
	if taskID == 0 {
		return false
	}
	t := s.taskManager.GetTask(taskID)
	if t == nil {
		return false
	}
	st := t.GetState()
	return st != task.TaskCompleted && st != task.TaskKilled
}

// GetTask retrieves a task by ID
func (s *Runtime) GetTask(taskID int64) *Task {
	return s.taskManager.GetTask(taskID)
}

// TaskSnapshots returns immutable task snapshots for checkpoint serialization,
// in the order the scheduler runs them: ready time, then enqueue order, then
// task id. The catalog is a map, so without this every checkpoint would write
// its tasks, and the WAIF numbers that follow them, in a different order. The
// file order is also the run order of tasks due in the same second after a
// load, in Toast (enqueue_waiting) and here (Enqueue's sequence).
//
// A task with saved VM state is returned with its frames in Toast's form, so
// Toast can load the checkpoint and resume it. A task with a frame Toast
// cannot hold keeps Barn's own frame form, so Barn still restores it, and is
// logged: Toast cannot load a checkpoint that holds it.
func (s *Runtime) TaskSnapshots() (queued []task.Snapshot, suspended []task.Snapshot) {
	queued, suspended, _ = s.TaskSnapshotsWithRefusals()
	return queued, suspended
}

// TaskSnapshotsWithRefusals is TaskSnapshots that also returns, by task id,
// why each task kept in Barn's frame form has no Toast form.
func (s *Runtime) TaskSnapshotsWithRefusals() (queued, suspended []task.Snapshot, refused map[int64]error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks := s.taskManager.Snapshot()
	slices.SortFunc(tasks, func(a, b *Task) int { return cmp.Compare(a.ID, b.ID) })
	sort.SliceStable(tasks, func(i, j int) bool {
		a, aWake, aSeq := tasks[i].SchedulingSnapshot()
		b, bWake, bSeq := tasks[j].SchedulingSnapshot()
		return taskScheduleLess(taskScheduleOrder(a, aWake), aSeq, taskScheduleOrder(b, bWake), bSeq)
	})
	for _, t := range tasks {
		snapshot := t.PersistenceSnapshot()
		if snapshot.State == task.TaskCompleted || snapshot.State == task.TaskKilled {
			continue
		}
		if snapshot.VM != nil {
			var exported *task.VMSnapshot
			var err error
			if snapshot.WakeErrorAsValue {
				err = errors.New("literal error from read_stdin requires Barn wake semantics")
			} else {
				exported, err = vm.ExportNativeSnapshot(snapshot.VM, snapshot.CallStack, s.registry.Compiler())
			}
			if err == nil {
				snapshot.VM = exported
			} else {
				slog.Warn("Toast could not load this checkpoint: task kept in Barn's frame form",
					slog.Int64("task_id", snapshot.ID),
					slog.String("verb", snapshot.VerbName),
					slog.Int64("verbloc", int64(snapshot.VerbLoc)),
					slog.Int64("this", int64(snapshot.This)),
					slog.String("reason", err.Error()))
				if refused == nil {
					refused = map[int64]error{}
				}
				refused[snapshot.ID] = err
			}
			suspended = append(suspended, snapshot)
			continue
		}
		switch snapshot.State {
		case task.TaskQueued:
			queued = append(queued, snapshot)
		case task.TaskSuspended:
			suspended = append(suspended, snapshot)
		}
	}
	return queued, suspended, refused
}
