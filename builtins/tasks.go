package builtins

import (
	"cmp"
	"math"
	"slices"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Task management builtins - full implementation

// builtinQueuedTasks: queued_tasks() → LIST
// Returns list of currently queued tasks
// Each entry: {task_id, start_time, x, y, z, programmer, verb_loc, verb_name, line, this}
func builtinQueuedTasks(ctx *Execution, args []types.Value) types.Result {
	var includeVariables, countMode, ok bool
	if len(args) >= 1 {
		if includeVariables, ok = flagArg(args[0]); !ok {
			return types.Err(types.E_TYPE)
		}
	}
	if len(args) == 2 {
		if countMode, ok = flagArg(args[1]); !ok {
			return types.Err(types.E_TYPE)
		}
	}

	mgr := taskManagerOf(ctx)
	if mgr == nil {
		return types.Err(types.E_INVARG)
	}
	defer ctx.StoreTxn.ObserveTaskQueue()()
	var programmer *types.ObjID
	if !ctx.IsWizard() {
		programmer = &ctx.Programmer
	}
	tasks := mgr.GetQueuedTasks(programmer)
	var snapshots []*task.QueuedTaskEntry
	if !countMode && ctx.IsWizard() {
		snapshots = make([]*task.QueuedTaskEntry, 0, len(tasks))
	}
	// Toast's resume() moves the task to the ready queue before it returns
	// (tasks.cc do_resume), so a task this task has resumed is listed as ready
	// even though the resume commits later.
	var resumes map[int64]int64 // the place of each among them
	var readyAt time.Time
	if !countMode && ctx.Task != nil {
		ctx.StoreTxn.VisitStagedResumes(func(id int64) {
			if resumes == nil {
				resumes = make(map[int64]int64)
				_, readyAt = ctx.Task.ReadiesAt()
			}
			resumes[id] = int64(len(resumes))
		})
	}
	var count int64
	for _, queuedTask := range tasks {
		// Toast's caller is the current task, in no queue (tasks.cc bf_queued_tasks).
		if isCallingTask(ctx, queuedTask) {
			continue
		}
		// Toast's kill_task() dequeues the task before it returns
		// (tasks.cc kill_task), so a task this task has killed is no
		// longer queued even though the kill commits later.
		if ctx.StoreTxn != nil {
			if row, staged := ctx.StoreTxn.StagedTaskRow(queuedTask.ID); staged && !row.Live() {
				continue
			}
		}
		snapshot, visible := queuedTask.QueuedTaskSnapshot(programmer, includeVariables, countMode)
		if !visible {
			continue
		}
		if countMode {
			count++
		} else {
			if !ctx.IsWizard() && snapshot.This.Type() == types.TYPE_ANON {
				// Toast lists the task, without the object (anonymizing_var_ref).
				frame := types.ActivationFrame{ThisValue: snapshot.This}
				redactAnonymousThis(ctx, &frame)
				hidden := *snapshot // the entry is shared
				hidden.Info = snapshot.Info.Set(9, frame.ThisValue)
				snapshot = &hidden
			}
			if place, resumed := resumes[queuedTask.ID]; resumed {
				// Behind every task already ready at that time.
				snapshot = snapshot.Resumed(readyAt, math.MaxInt64-int64(len(resumes))+place)
			}
			snapshots = append(snapshots, snapshot)
		}
	}
	if countMode {
		return types.Ok(types.NewInt(count))
	}
	// Toast lists connection readers ahead of the waiting queue, which
	// enqueue_waiting keeps in ascending start-time order, and the tasks in
	// exec() or on a background thread last.
	slices.SortFunc(snapshots, func(a, b *task.QueuedTaskEntry) int {
		if a.Reading != b.Reading {
			if a.Reading {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.External, b.External), a.StartTime.Compare(b.StartTime), cmp.Compare(a.QueueSeq, b.QueueSeq), cmp.Compare(a.ID, b.ID))
	})

	result := make([]types.Value, len(snapshots))
	for i, snapshot := range snapshots {
		result[i] = snapshot.Info
	}

	return types.Ok(types.NewList(result))
}

// taskIDArg is the task number v names: Toast reads it into a C int.
func taskIDArg(v types.Value) int64 { return int64(int32(v.Int())) }

// liveTaskRow reads task id's store row through the calling task's
// transaction, reporting whether it names a live task.
func liveTaskRow(ctx *Execution, id int64) (dbstore.TaskRow, bool) {
	if ctx.Context == nil || ctx.StoreTxn == nil {
		return dbstore.TaskRow{}, false
	}
	row, ok := ctx.StoreTxn.ReadTaskRow(id)
	return row, ok && row.Live()
}

// builtinKillTask: kill_task(task_id) → none
// Kills the specified task: it stages the task's row as killed, and the
// runtime stops the task once that commits (tasks.cc kill_task). Requires
// permission: must be task owner or wizard.
func builtinKillTask(ctx *Execution, args []types.Value) types.Result {
	taskID := taskIDArg(args[0])

	// The current task ends at its normal publication boundary, without
	// delivering a MOO exception or canceling the slice's prior writes.
	if ctx.TaskID == taskID {
		return types.Result{Flow: types.FlowException, Val: types.None, Unreported: true}
	}
	if ctx.Context == nil || ctx.StoreTxn == nil {
		return types.Err(types.E_INVARG)
	}
	owner, ok := ctx.StoreTxn.ReadTaskOwner(taskID)
	if !ok {
		return types.Err(types.E_INVARG)
	}
	if owner != ctx.Programmer && !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	row, ok := liveTaskRow(ctx, taskID)
	if !ok {
		return types.Err(types.E_INVARG)
	}
	row.Status, row.Value, row.By = dbstore.TaskRowKilled, types.None, ctx.TaskID
	row.CoverageSession = 0
	ctx.StoreTxn.StageTaskRow(taskID, row)
	return types.Ok(types.NewInt(0))
}

// builtinSuspend: suspend([seconds]) → value
// Suspends the current task for the specified duration.
// Returns the value passed to resume() when the task is resumed.
// If no seconds are specified, suspension is indefinite until resume().
// suspend(0) yields and resumes on the next scheduler cycle.
func builtinSuspend(ctx *Execution, args []types.Value) types.Result {
	// Get the task from context
	if ctx.Task == nil {
		// No task to suspend - this shouldn't happen in normal execution
		return types.Err(types.E_INVARG)
	}

	t := ctx.Task
	if t == nil {
		return types.Err(types.E_INVARG)
	}

	// Parse seconds argument.
	// -1 is our internal sentinel for indefinite suspension.
	seconds := -1.0
	if len(args) == 1 {
		switch args[0].Type() {
		case types.TYPE_INT:
			seconds = float64(args[0].Int())
		case types.TYPE_FLOAT:
			seconds = args[0].Float()
		default:
			return types.Err(types.E_TYPE)
		}
		if seconds < 0 {
			return types.Err(types.E_INVARG)
		}
	}

	return enqueueSuspended(ctx, seconds)
}

// enqueueSuspended suspends the calling task, or returns E_QUOTA when the
// current programmer may queue no more tasks (Toast enqueue_suspended_task).
func enqueueSuspended(ctx *Execution, seconds float64) types.Result {
	host := hostOf(ctx)
	if host.TaskManager == nil {
		return types.Err(types.E_INVARG)
	}
	suspend := func() { ctx.Task.SuspendSeconds(seconds) }
	if host.WithQueueSlot == nil {
		suspend()
	} else if !host.WithQueueSlot(ctx, ctx.Programmer, suspend) {
		return types.Err(types.E_QUOTA)
	}

	// Return FlowSuspend so the engine knows to pause execution.
	// The task will be resumed later via resume() builtin
	return types.Suspend(seconds)
}

// builtinResume: resume(task_id [, value]) → none
// Resumes a suspended task with the given value
// The value (or 0 if not specified) is returned from suspend()
// Requires permission: must be task owner or wizard
// Like Toast's do_resume (tasks.cc), it reaches a task waiting in suspend(),
// which it queues with the value, and a task resumed but not yet run, whose
// value it replaces. It stages the task's row; the runtime readies the task
// once that commits.
func builtinResume(ctx *Execution, args []types.Value) types.Result {
	taskID := taskIDArg(args[0])

	// Get the value to pass to the resumed task
	value := types.NewInt(0)
	if len(args) == 2 {
		value = args[1]
	}

	row, ok := liveTaskRow(ctx, taskID)
	if !ok || taskID == ctx.TaskID || (row.Status != dbstore.TaskRowSuspended && row.Status != dbstore.TaskRowQueued) {
		return types.Err(types.E_INVARG)
	}
	if row.Owner != ctx.Programmer && !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	registry := ctx.Session.Coverage()
	row.CoverageSession = 0
	if registry.Contains(ctx.TaskID) {
		// Other coverage starts and stops use the same gate. Competing
		// task-row publications cannot adopt the target between this check
		// and the application of this row. The gate may renew StoreTxn.
		if !enterGate(ctx, "resume") {
			return abortedAttempt()
		}
		if ctx.StoreTxn.ValidationFailed() {
			return types.Err(types.E_INVARG)
		}
		sessionID, errCode := registry.ResumeSession(ctx.TaskID, taskID)
		if errCode != types.E_NONE {
			return types.Err(errCode)
		}
		row.CoverageSession = sessionID
	}
	// The value goes to the resumed task.
	escapeFinalizers(ctx, value)
	row.Status, row.Value, row.By = dbstore.TaskRowQueued, value, ctx.TaskID
	ctx.StoreTxn.StageTaskRow(taskID, row)
	return types.Ok(types.NewInt(0))
}

// builtinSetTaskPerms: set_task_perms(who) → none
// Changes the permission context for the current task
// Wizard only - allows running code with different permissions
func builtinSetTaskPerms(ctx *Execution, args []types.Value) types.Result {
	// Get the new permission object
	if !isObjectRef(args[0]) {
		return types.Err(types.E_TYPE)
	}

	// Toast compares the target against the currently running verb's programmer
	// (RUN_ACTIV.progr), not the connected player: set_task_perms(who) is allowed
	// when the current programmer is a wizard or who is the current programmer.
	if !ctx.IsWizard() && args[0].ID() != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	// Wizard authority follows the programmer: ctx.IsWizard() reads the new
	// programmer's flag at each later check, as Toast's is_wizard(progr) does.
	ctx.Programmer = args[0].ID()

	// Also update the current CallStack frame's Programmer so that
	// caller_perms() reflects the new permissions (matches Toast's
	// behavior where set_task_perms updates RUN_ACTIV.progr).
	if t := ctx.Task; t != nil {
		t.SetTopFrameProgrammer(args[0].ID())
	}

	return types.Ok(types.NewInt(0))
}

// builtinCallerPerms: caller_perms() → OBJ
// Returns the programmer of the calling frame (not the current frame)
// This is used for permission checks - returns who called this verb
func builtinCallerPerms(ctx *Execution, args []types.Value) types.Result {
	// Get the task from context
	if ctx.Task == nil {
		// No task - return programmer from context (top-level eval)
		return types.Ok(types.NewObj(ctx.Programmer))
	}

	t := ctx.Task
	if t == nil {
		return types.Ok(types.NewObj(ctx.Programmer))
	}

	// The programmer of the PREVIOUS frame (the caller): depth 0 is the
	// current frame, depth 1 its caller.
	callerProgrammer, frames := t.CallStackProgrammer(1)

	// Command, background, server hook and emergency-mode roots have no
	// calling activation. A top-level ";" eval still uses the player's
	// permissions.
	if frames < 2 {
		if t.FromCommand || t.IsForked || t.EmergencyMode || ctx.ServerInitiated {
			return types.Ok(types.NewObj(types.ObjNothing))
		}
		return types.Ok(types.NewObj(t.Programmer))
	}
	return types.Ok(types.NewObj(callerProgrammer))
}

// builtinCallers: callers([include_line_numbers]) → LIST
// Returns the call stack
// Each entry: {this, verb_name, programmer, verb_loc, player, line_number}
// If include_line_numbers is false (default true), line_number is omitted
func builtinCallers(ctx *Execution, args []types.Value) types.Result {
	// Default: do NOT include line numbers (5-element frames)
	// Pass true/1 to include line numbers (6-element frames)
	includeLineNumbers := len(args) == 1 && args[0].Truthy()
	width := 5
	if includeLineNumbers {
		width = 6
	}

	// Get the task from context
	if ctx.Task == nil {
		if ctx.Verb == "" {
			return types.Ok(evalCallerRowsFor(ctx, includeLineNumbers).synthetic)
		}
		return types.Ok(types.NewList([]types.Value{}))
	}

	// Every reported frame's elements go into one array, width per frame,
	// which AppendListRows turns into the frame lists.
	var values []types.Value
	var anonymousRows []int
	var rootEval, rootEvalCurrent, emergencyRoot bool
	ctx.Task.VisitCallStack(func(stack []types.ActivationFrame) {
		top := len(stack) - 1
		emergencyRoot = len(stack) > 0 && stack[0].IsEvalFrame && stack[0].Verb == types.EmergencyModeVerb
		last, rows := callerFrames(stack)
		rootEval, rootEvalCurrent = last >= 0, last >= 0 && last == top
		if rows == 0 {
			return
		}
		// Room for the outer list's elements too: one row each, and the
		// three eval rows.
		values = make([]types.Value, 0, rows*width+rows+3)
		for i := top; i > last; i-- {
			frame := &stack[i]
			// Skip the current verb, while retaining its builtin continuation.
			if i != top {
				if !ctx.IsWizard() && frame.ThisValue.Type() == types.TYPE_ANON {
					anonymousRows = append(anonymousRows, len(values))
				}
				values = frame.AppendRow(values, includeLineNumbers)
			}
			if i > 0 && frame.BuiltinCaller != "" {
				values = frame.AppendBuiltinRow(values, includeLineNumbers)
			}
		}
	})

	// Ownership and location reads run outside the task lock.
	for _, i := range anonymousRows {
		frame := types.ActivationFrame{ThisValue: values[i]}
		redactAnonymousThis(ctx, &frame)
		if frame.ThisValue.ID() == types.ObjNothing {
			values[i] = frame.ThisValue
		}
	}
	// A fork inherits eval's empty verb name, but starts a new stack.
	if rootEvalCurrent || (!rootEval && !emergencyRoot && !ctx.Task.IsForked && len(values) == 0 && ctx.Verb == "") {
		return types.Ok(evalCallerRowsFor(ctx, includeLineNumbers).synthetic)
	}
	if !rootEval {
		return types.Ok(types.NewListOfRows(values, width))
	}
	return types.Ok(types.NewListOfRows(values, width, evalCallerRowsFor(ctx, includeLineNumbers).rows[:]...))
}

// isRootEvalFrame reports whether stack[i] is the eval activation callers()
// stops at: an eval frame with no builtin continuation of its own and no
// builtin entry beneath it. An input rooted in Toast's emergency mode is not
// one: Toast runs it as an ordinary activation, reported like any other frame,
// with no ";" command frames beneath it.
func isRootEvalFrame(stack []types.ActivationFrame, i int) bool {
	frame := &stack[i]
	hasBuiltin := i > 0 && frame.BuiltinCaller != ""
	return frame.IsEvalFrame && !hasBuiltin && (i == 0 || !stack[i-1].IsBuiltinFrame) &&
		frame.Verb != types.EmergencyModeVerb
}

// callerFrames walks stack from the top as callers() does and returns the
// index of the root eval frame it stops at (-1 when there is none) and the
// number of rows the frames above it contribute.
func callerFrames(stack []types.ActivationFrame) (rootEval, rows int) {
	top := len(stack) - 1
	for i := top; i >= 0; i-- {
		if isRootEvalFrame(stack, i) {
			return i, rows
		}
		if i != top {
			rows++
		}
		if i > 0 && stack[i].BuiltinCaller != "" {
			rows++
		}
	}
	return -1, rows
}

// redactAnonymousThis filters the receiver of a frame copy for display.
func redactAnonymousThis(ctx *Execution, frame *types.ActivationFrame) {
	if frame.ThisValue.Type() != types.TYPE_ANON || ctx.IsWizard() {
		return
	}
	owner, errCode := objectOwnerForRead(ctx, frame.ThisValue.ID())
	if errCode != types.E_NONE || owner != ctx.Programmer {
		frame.ThisValue = types.NewAnon(types.ObjNothing)
	}
}

// evalCallerRows holds the frame lists Toast reports beneath eval'd code for a
// command-line ";" eval, for one player, player location and frame width. The
// lists are immutable, so every callers() result that needs them shares them.
type evalCallerRows struct {
	player, location   types.ObjID
	includeLineNumbers bool
	// rows are the eval'd user code ({#-1, "", player, #-1, player}), the
	// synthetic bf_eval builtin marker ({#-1, "eval", #-1, #-1, player}) and
	// the root "eval" command frame, whose this/verb_loc is the player's
	// location and whose programmer is the player
	// ({location, "eval", player, location, player}).
	rows [3]types.Value
	// synthetic is callers() from the eval'd code itself: the last two rows.
	synthetic types.Value
}

var lastEvalCallerRows atomic.Pointer[evalCallerRows]

// evalCallerRowsFor reads the player's location and returns the eval rows for
// it, reusing the last ones built when they match.
func evalCallerRowsFor(ctx *Execution, includeLineNumbers bool) *evalCallerRows {
	location := types.ObjNothing
	if ctx.Store != nil {
		loc, errCode := locationForRead(ctx, ctx.Player)
		if errCode == types.E_NONE {
			location = loc
		}
	}
	if last := lastEvalCallerRows.Load(); last != nil && last.player == ctx.Player &&
		last.location == location && last.includeLineNumbers == includeLineNumbers {
		return last
	}
	frames := [3]types.ActivationFrame{
		{This: types.ObjNothing, ThisValue: types.None,
			Programmer: ctx.Player, VerbLoc: types.ObjNothing, Player: ctx.Player, LineNumber: 1},
		{This: types.ObjNothing, ThisValue: types.None, Verb: "eval",
			Programmer: types.ObjNothing, VerbLoc: types.ObjNothing, Player: ctx.Player, LineNumber: 1},
		{This: location, ThisValue: types.None, Verb: "eval",
			Programmer: ctx.Player, VerbLoc: location, Player: ctx.Player, LineNumber: 1},
	}
	width := 5
	if includeLineNumbers {
		width = 6
	}
	values := make([]types.Value, 0, len(frames)*width)
	for i := range frames {
		values = frames[i].AppendRow(values, includeLineNumbers)
	}
	built := &evalCallerRows{player: ctx.Player, location: location, includeLineNumbers: includeLineNumbers}
	types.AppendListRows(built.rows[:0], values, width)
	built.synthetic = types.NewList(built.rows[1:3:3])
	lastEvalCallerRows.Store(built)
	return built
}

// builtinRaise: raise(error [, message [, value]]) → none
// Raises an error, stopping execution until caught by try/except
func builtinRaise(ctx *Execution, args []types.Value) types.Result {
	// Toast's bf_raise defaults the message to value2str(code): tostr()
	// formatting, so a string is used raw, a list is "{list}", a map "[map]".
	message := valueToStr(args[0])
	if len(args) >= 2 {
		if args[1].Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		message = args[1].Str()
	}

	exceptionValue := types.Value(types.NewInt(0))
	if len(args) == 3 {
		exceptionValue = args[2]
	}

	return types.Raise(args[0], message, exceptionValue)
}

// builtinTaskStack: task_stack(task_id [, include_line_numbers [, include_vars]]) → LIST
// Returns the call stack for a suspended task
// Each frame is a map with keys: this, verb, programmer, verb_loc, player, line_number
func builtinTaskStack(ctx *Execution, args []types.Value) types.Result {
	taskID := taskIDArg(args[0])

	// task_stack on the currently running task is invalid (task must be suspended)
	if taskID == ctx.TaskID {
		return types.Err(types.E_INVARG)
	}

	// Get the task from manager
	mgr := taskManagerOf(ctx)
	if mgr == nil {
		return types.Err(types.E_INVARG)
	}
	if _, live := liveTaskRow(ctx, taskID); !live {
		return types.Err(types.E_INVARG)
	}
	t := mgr.FindTaskState(taskID)
	if t == nil {
		return types.Err(types.E_INVARG)
	}

	// Toast's find_suspended_task (tasks.cc) finds no fork that has not started.
	if state := t.GetState(); state == task.TaskCompleted || state == task.TaskKilled || t.ForkNotStarted() {
		return types.Err(types.E_INVARG)
	}

	// Get call stack
	// A running task shows the stack its slice started from, never frames
	// of an attempt that has not committed.
	callStack := t.ObservedCallStack()
	if len(callStack) == 0 && t.GetState() == task.TaskRunning {
		// Toast's find_suspended_task finds no task that has not suspended.
		return types.Err(types.E_INVARG)
	}
	callStack = types.ExpandBuiltinFrames(callStack)

	// Permission: a wizard, or the programmer of the task's current verb
	// (Toast bf_task_stack, progr_of_cur_verb).
	owner := t.Owner
	if len(callStack) > 0 {
		owner = callStack[len(callStack)-1].Programmer
	}
	if owner != ctx.Programmer && !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	// Optional args are TYPE_ANY in Toast. The second flag includes line
	// numbers; the third includes each frame's bound runtime variables.
	includeLineNumbers := false
	if len(args) >= 2 {
		includeLineNumbers = args[1].Truthy()
	}
	includeVariables := false
	if len(args) >= 3 {
		includeVariables = args[2].Truthy()
	}

	// Convert to list of lists: {this, verb_name, programmer, verb_loc, player [, line]}
	// Order: innermost frame first (most recently called verb first), matching Toast.
	result := make([]types.Value, 0, len(callStack))
	for i := len(callStack) - 1; i >= 0; i-- {
		frame := callStack[i]
		redactAnonymousThis(ctx, &frame)
		result = append(result, frame.ToList(includeLineNumbers, includeVariables))
	}

	return types.Ok(types.NewList(result))
}

// builtinYin: yin([seconds [, min_ticks [, min_seconds]]]) → 0
// "Yield if needed": suspends for `seconds` (default 0) when the task is
// running low on ticks (ticks_left() < min_ticks, default 2000) or on time
// (seconds_left() < min_seconds, default 2); otherwise returns 0 immediately.
// Mirrors ToastStunt bf_yield_if_needed (execute.cc), including validating
// min_ticks/min_seconds against the fg_ticks/fg_seconds limits only when at
// least one argument is supplied.
// yinCommitTicks is how long a scheduled slice runs before a yin() commits it.
// Chosen on the Mongoose workload (16 players: 239/s against master's 138/s;
// 1000 and 100000 did worse).
const yinCommitTicks = 10000

func builtinYin(ctx *Execution, args []types.Value) types.Result {
	seconds := 0.0
	if len(args) >= 1 {
		switch args[0].Type() {
		case types.TYPE_INT:
			seconds = float64(args[0].Int())
		case types.TYPE_FLOAT:
			seconds = args[0].Float()
		default:
			return types.Err(types.E_TYPE)
		}
	}

	minTicks := int64(2000)
	if len(args) >= 2 {
		if args[1].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		minTicks = args[1].Int()
	}

	minSeconds := int64(2)
	if len(args) >= 3 {
		if args[2].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		minSeconds = args[2].Int()
	}

	if len(args) >= 1 {
		// Toast validates against $server_options.fg_ticks/fg_seconds read
		// live and unclamped (execute.cc:3766), so this task's own uncommitted
		// writes count.
		fgTicks := int64(serverIntOption(ctx, "fg_ticks", defaultFgTicks))
		fgSeconds := int64(serverIntOption(ctx, "fg_seconds", defaultFgSeconds))
		if seconds < 0 || minTicks <= 0 || minSeconds <= 0 ||
			minTicks >= fgTicks || minSeconds >= fgSeconds {
			return types.Err(types.E_INVARG)
		}
	}

	t := ctx.Task
	if t == nil {
		return types.Ok(types.NewInt(0))
	}

	if ctx.TicksRemaining >= minTicks && t.SecondsLeftAtLeast(minSeconds) {
		// A command with a pending input handoff still occupies its
		// connection after an immediate yield. Keep running through a
		// budget-sufficient yin just as on the original input slice.
		if t.FromCommand && t.TrackingInputHandoff() {
			return types.Ok(types.NewInt(0))
		}
		// An input hook must still deliver its return value to its caller.
		// Forked tasks keep one slice: the database's background jobs write the
		// same few hot properties, and split at every yin they overlap and keep
		// losing to each other (1p: 91% of ticks wasted).
		// A commit would publish queued children and make this task wait
		// for them even though yin did not request a suspension.
		if ctx.CanSuspend && t.Kind != task.TaskForked && !ctx.Admission.IsInput() && t.TicksLimit-ctx.TicksRemaining >= yinCommitTicks && !t.MayHoldReadier() {
			t.YieldToCommit()
			return types.Suspend(0)
		}
		return types.Ok(types.NewInt(0))
	}

	return enqueueSuspended(ctx, seconds)
}

func builtinTaskPerms(ctx *Execution, args []types.Value) types.Result {
	return types.Ok(types.NewObj(ctx.Programmer))
}

func builtinQueueInfo(ctx *Execution, args []types.Value) types.Result {
	if len(args) == 0 {
		// A connection owns a queue even before login. Offline programmers
		// also own queues while they have background work.
		var players []types.ObjID
		seen := make(map[types.ObjID]bool)
		add := func(p types.ObjID) {
			if !seen[p] {
				seen[p] = true
				players = append(players, p)
			}
		}
		if cm := hostOf(ctx).ConnManager; cm != nil {
			for _, p := range connectedPlayers(ctx, cm, true) {
				add(p)
			}
		}
		// So does an object without a connection that has input waiting.
		if observer, ok := hostOf(ctx).InputForcer.(offlineInputObserver); ok {
			for _, p := range observer.OfflineInputPlayers(runningTaskID(ctx)) {
				add(p)
			}
		}
		if mgr := taskManagerOf(ctx); mgr != nil {
			defer ctx.StoreTxn.ObserveTaskQueue()()
			connected := len(players)
			visitBackgroundOwners(ctx, mgr, nil, add)
			// The scheduler indexes waiting forks by programmer in a map.
			slices.Sort(players[connected:])
		}
		return types.Ok(types.NewObjectList(players))
	}

	target, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}
	mgr := taskManagerOf(ctx)
	if mgr == nil {
		return types.Err(types.E_INVARG)
	}

	defer ctx.StoreTxn.ObserveTaskQueue()()
	var background int64
	visitBackgroundOwners(ctx, mgr, &target, func(types.ObjID) { background++ })
	if !ctx.IsWizard() {
		return types.Ok(types.NewInt(background))
	}

	conn := resolveConnection(ctx, target)
	readerID := ctx.Session.queueHTTPReader(target)
	parsing := readerID != 0
	if !parsing {
		if reader := mgr.FindReadingTaskState(target); reader != nil {
			readerID = reader.ID
		}
	}
	if readerID != 0 && killStaged(ctx, readerID) {
		readerID, parsing = 0, false
	}
	var backgroundUsage int64
	var activeBackground bool
	if observe := hostOf(ctx).BackgroundQueueUsage; observe != nil {
		backgroundUsage, activeBackground = observe(target)
	}
	var lastInputTaskID, inputBytes int64
	usage := int64(-1)
	connected, offline := conn != nil, false
	var handler types.ObjID
	var suspended, holdInput, disableOOB bool
	if conn == nil {
		var info OfflineInput
		info, offline = offlineInput(ctx, target)
		inputBytes, usage, lastInputTaskID = info.Bytes, info.Usage, info.LastInputTaskID
		handler, holdInput, disableOOB = info.Handler, info.HoldInput, info.DisableOOB
		connected = info.Connected
	}
	if conn != nil {
		if inputConn, ok := conn.(lastInputTaskConnection); ok {
			lastInputTaskID = inputConn.LastInputTaskID()
		}
		if state, ok := conn.(queueStateConnection); ok {
			handler = state.ListenerObject()
			suspended = state.InputSuspended()
		}
		connectionID := conn.ConnectionID()
		hold, _ := connectionOption(ctx, connectionID, "hold-input")
		disable, _ := connectionOption(ctx, connectionID, "disable-oob")
		holdInput, disableOOB = hold.Truthy(), disable.Truthy()
		if observer, ok := hostOf(ctx).InputForcer.(queueInputObserver); ok {
			inputBytes, usage = observer.QueueInputInfo(target, connectionID)
		}
	}
	// Replay only the length changes in call order. The effects themselves
	// remain private until commit and disappear on retry or an input read.
	pending := false
	for i := range ctx.PendingEffects {
		if input := ctx.PendingEffects[i].Input; input != nil && input.Player == target {
			if input.Flush {
				inputBytes = 0
				pending = false
			} else {
				inputBytes += input.Bytes
				pending = true
			}
		}
	}
	if conn == nil && background == 0 && readerID == 0 && !activeBackground && !offline && !pending {
		return types.Ok(types.NewInt(0))
	}
	if activeBackground {
		usage = max(usage, backgroundUsage)
	}

	return types.Ok(types.NewMap([][2]types.Value{
		{types.NewStr("player"), types.NewObj(target)},
		{types.NewStr("handler"), types.NewObj(handler)},
		{types.NewStr("connected"), types.NewBool(connected)},
		{types.NewStr("total_input_length"), types.NewInt(inputBytes)},
		{types.NewStr("last_input_task_id"), types.NewInt(lastInputTaskID)},
		{types.NewStr("input_suspended"), types.NewBool(suspended)},
		{types.NewStr("usage"), types.NewInt(usage)},
		{types.NewStr("num_bg_tasks"), types.NewInt(background)},
		{types.NewStr("hold_input"), types.NewBool(holdInput)},
		{types.NewStr("disable_oob"), types.NewBool(disableOOB)},
		{types.NewStr("reading"), types.NewBool(readerID != 0)},
		{types.NewStr("parsing"), types.NewBool(parsing)},
		{types.NewStr("reading_task_id"), types.NewInt(readerID)},
	}))
}

// isCallingTask reports whether t is the task running this builtin.
func isCallingTask(ctx *Execution, t *task.State) bool {
	return (ctx.Task != nil && t == ctx.Task) || (ctx.Context != nil && ctx.TaskID != 0 && t.ID == ctx.TaskID)
}

// killStaged reports whether this slice has killed the task and not committed.
func killStaged(ctx *Execution, id int64) bool {
	if ctx.StoreTxn == nil {
		return false
	}
	row, staged := ctx.StoreTxn.StagedTaskRow(id)
	return staged && !row.Live()
}

func visitBackgroundOwners(ctx *Execution, tasks TaskLister, player *types.ObjID, visit func(types.ObjID)) {
	for _, t := range tasks.GetQueuedTasks(player) {
		if isCallingTask(ctx, t) || t.WaitsOffQueue() {
			continue
		}
		entry, matches := t.QueuedTaskSnapshot(player, false, true)
		if !matches {
			continue
		}
		if killStaged(ctx, t.ID) {
			continue
		}
		visit(entry.Programmer)
	}
}

// builtinFinishedTasks mirrors Toast bf_finished_tasks (tasks.cc) under
// SAVE_FINISHED_TASKS: wizards get the recorded runs, oldest first, as maps
// (see FinishedTask).
func builtinFinishedTasks(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	return types.Ok(types.NewList(ctx.Session.finishedTaskValues()))
}

func builtinThreads(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	// Toast's threads() (background.cc bf_threads) lists background-thread
	// handles, not tasks: a task that is merely running, queued or suspended
	// has none.
	handles := ctx.Session.runtime.background.activeBackgroundHandles()
	result := make([]types.Value, len(handles))
	for i, handle := range handles {
		result[i] = types.NewInt(handle)
	}
	return types.Ok(types.NewList(result))
}

func builtinThreadPool(ctx *Execution, args []types.Value) types.Result {
	if len(args) == 3 {
		if args[2].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
	}
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	// Toast checks the pool name before the function name and raises each
	// failure with its own message and the offending argument as the value.
	if args[1].Str() != "MAIN" {
		return types.Raise(types.NewErr(types.E_INVARG), "Invalid thread pool", args[1])
	}
	if args[0].Str() != "INIT" {
		return types.Raise(types.NewErr(types.E_INVARG), "Invalid function", args[0])
	}
	if len(args) == 3 {
		// Toast reads the thread count into a C int.
		if value := int32(args[2].Int()); value < 0 {
			return types.Raise(types.NewErr(types.E_INVARG), "Invalid number of threads", types.NewInt(int64(value)))
		}
	}
	return types.Ok(types.NewInt(1))
}

func builtinSetThreadMode(ctx *Execution, args []types.Value) types.Result {
	if len(args) == 1 {
		mode, ok := flagArg(args[0])
		if !ok {
			return types.Err(types.E_TYPE)
		}
		ctx.ThreadMode = mode
		return types.Ok(types.NewInt(0))
	}
	if ctx.ThreadMode {
		return types.Ok(types.NewInt(1))
	}
	return types.Ok(types.NewInt(0))
}

func tasksDescriptors() []Descriptor {
	return []Descriptor{
		function("set_thread_mode", Ambient, builtinSetThreadMode, 0, 1, argFlag),
		function("task_perms", Ambient, builtinTaskPerms, 0, 0).repeatable(),
		function("queue_info", Ambient, builtinQueueInfo, 0, 1, 1),
		function("finished_tasks", Ambient, escapingResult(builtinFinishedTasks), 0, 0).plainArityError().withCapability(config.BarnExtensions),
		function("thread_pool", Ambient, builtinThreadPool, 2, 3, 2, 2, 0),
		function("threads", Ambient, builtinThreads, 0, 0).repeatable(),
		function("queued_tasks", Ambient, escapingResult(builtinQueuedTasks), 0, 2, argFlag, argFlag),
		function("kill_task", Ambient, builtinKillTask, 1, 1, 0),
		function("task_stack", Ambient, escapingResult(builtinTaskStack), 1, 3, 0, -1, -1).withLineSync(),
		function("suspend", Ambient, builtinSuspend, 0, 1, -2),
		function("resume", Ambient, builtinResume, 1, 2, 0, -1).gated(),
		function("callers", Ambient, builtinCallers, 0, 1, -1).withLineSync(),
		function("set_task_perms", Ambient, builtinSetTaskPerms, 1, 1, 1),
		function("caller_perms", Ambient, builtinCallerPerms, 0, 0).repeatable(),
		function("raise", Pure, builtinRaise, 1, 3, -1, 2, -1).uncached(),
		function("yin", Ambient, builtinYin, 0, 3, -2, 0, 0),
	}
}
