package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/compiler"
	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

func (s *Runtime) LoadQueuedTasks(queued []*dbformat.QueuedTask) {
	restored := 0
	for _, saved := range queued {
		if saved == nil || saved.ID <= 0 {
			continue
		}
		if err := s.loadQueuedTask(saved); err != nil {
			slog.Warn("failed to restore queued task",
				slog.Int64("task_id", saved.ID),
				slog.Any("err", err))
			continue
		}
		restored++
	}
}

func (s *Runtime) LoadSuspendedTasks(suspended []*dbformat.SuspendedTask) error {
	var failures []error
	for index, saved := range suspended {
		if saved == nil || saved.Snapshot.ID <= 0 || saved.Snapshot.VM == nil {
			failures = append(failures, fmt.Errorf("suspended task record %d is incomplete", index))
			continue
		}
		err := s.loadSuspendedTask(saved.Snapshot)
		var mismatch *vm.ProgramMismatchError
		var objectContinuation *vm.ToastObjectContinuationError
		switch {
		case err == nil:
		case errors.As(err, &mismatch):
			// Q, 2026-11-10: a task whose program is not what its saved source
			// compiles to is dropped, and the server keeps booting.
			slog.Error("dropped suspended task: saved program does not match its source",
				savedTaskAttrs(saved.Snapshot, slog.String("reason", mismatch.Error()))...)
		case errors.As(err, &objectContinuation):
			// Toast boots this checkpoint; Barn cannot resume the task, so it
			// is dropped as a program mismatch is, and the server keeps booting.
			slog.Error("dropped suspended task: Toast create/recreate/recycle continuation of an anonymous object (#981)",
				savedTaskAttrs(saved.Snapshot,
					slog.String("builtin", objectContinuation.Builtin),
					slog.String("reason", objectContinuation.Error()))...)
		default:
			slog.Warn("failed to restore suspended task", savedTaskAttrs(saved.Snapshot, slog.Any("err", err))...)
			failures = append(failures, fmt.Errorf("suspended task %d: %w", saved.Snapshot.ID, err))
		}
	}
	return errors.Join(failures...)
}

// Unrestored returns the saved tasks that LoadQueuedTasks and LoadSuspendedTasks
// did not restore.
func (s *Runtime) Unrestored(queued []*dbformat.QueuedTask, suspended []*dbformat.SuspendedTask) (ids []int64) {
	check := func(id int64) {
		if s.taskManager.GetTask(id) == nil {
			ids = append(ids, id)
		}
	}
	for _, saved := range queued {
		check(saved.ID)
	}
	for _, saved := range suspended {
		check(saved.Snapshot.ID)
	}
	return ids
}

// ReadingTasks returns the player each task waiting in read() waits for.
func ReadingTasks(suspended []task.Snapshot) map[int64]types.ObjID {
	reading := make(map[int64]types.ObjID)
	for _, snapshot := range suspended {
		if snapshot.ReadingPlayer != types.ObjNothing {
			reading[snapshot.ID] = snapshot.ReadingPlayer
		}
	}
	return reading
}

// KeepReading makes the tasks in reading, which a checkpoint saved as
// interrupted, wait in read() again. Call it before LoadSuspendedTasks.
func KeepReading(suspended []*dbformat.SuspendedTask, reading map[int64]types.ObjID) {
	for _, saved := range suspended {
		if player, ok := reading[saved.Snapshot.ID]; ok {
			saved.Snapshot.ReadingPlayer = player
			saved.Snapshot.WakeValue = types.NewInt(0)
			saved.Snapshot.StartTime = task.IndefiniteSuspendStartTime
		}
	}
}

// savedTaskAttrs names a saved task in a restore record, followed by extra.
func savedTaskAttrs(saved task.Snapshot, extra ...slog.Attr) []any {
	attrs := []any{
		slog.Int64("task_id", saved.ID),
		slog.String("verb", saved.VerbName),
		slog.Int64("verbloc", int64(saved.VerbLoc)),
		slog.Int64("this", int64(saved.This)),
		slog.Int64("programmer", int64(saved.Programmer)),
	}
	for _, attr := range extra {
		attrs = append(attrs, attr)
	}
	return attrs
}

func (s *Runtime) loadSuspendedTask(saved task.Snapshot) error {
	if len(saved.VM.Frames) == 0 {
		return fmt.Errorf("VM has no activations")
	}
	rootProgram := saved.VM.Frames[0].Program
	ticks, seconds := backgroundTaskLimits(s.store)
	t := NewTaskFull(saved.ID, saved.Owner, &rootProgram, ticks, seconds)
	s.populateContextDependencies(t.Context)
	t.StartTime = saved.StartTime
	t.QueueTime = saved.StartTime
	t.WakeValue = saved.WakeValue
	t.WakeErrorAsValue = saved.WakeErrorAsValue
	t.TaskLocal = saved.TaskLocal
	t.Kind = task.TaskSuspendedTask
	t.IsForked = true
	t.Programmer = saved.Programmer
	t.This = saved.This
	t.VerbName = saved.VerbName
	t.VerbLoc = saved.VerbLoc
	t.ForkCreator = s
	top := saved.CallStack[len(saved.CallStack)-1]
	t.Context.ThisObj = top.This
	t.Context.ThisValue = top.ThisValue
	t.Context.Player = top.Player
	t.Context.Programmer = top.Programmer
	t.Context.Verb = top.Verb

	for _, frame := range saved.VM.Frames {
		if frame.Native != nil {
			_, warnings := s.registry.Compiler().LowerUnknownBuiltinCalls(frame.Program.Source)
			logSavedProgramWarnings("suspended task", warnings)
		}
	}
	machine, err := vm.RestoreVMSnapshot(saved.VM, s.store, s.session, t.Context)
	if err != nil {
		return err
	}
	machine.Task = &t.State
	// Native import can produce a different root program from the raw saved
	// frame. Keep the task's program consistent with its installed executable VM.
	t.Program = machine.Frames[0].Program
	// It also names the builtin whose continuation called a frame and marks
	// eval activations, which callers(), task_stack() and tracebacks read from
	// the task's activations.
	for index, activation := range saved.CallStack {
		if index < len(machine.Frames) {
			frame := machine.Frames[index]
			// The database reader only had a placeholder program. The
			// restored frame has the translated IP and executable line table.
			activation.LineNumber = frame.SourceLine()
			activation.BuiltinCaller, activation.BuiltinPC = frame.BuiltinCaller, frame.BuiltinPC
			activation.IsEvalFrame = frame.IsEvalFrame
		}
		t.PushFrame(activation)
	}
	t.SetVM(machine)

	if saved.State == task.TaskQueued {
		s.QueueTask(t)
	} else {
		t.SetState(task.TaskSuspended)
		t.WakeTime = saved.StartTime
		if now := time.Now(); t.StartTime.After(now) {
			// A live timed suspension keeps its start in StartTime and its
			// deadline in WakeTime; the checkpoint saved only the deadline
			// (task.State.PersistenceSnapshotLocked). Readiness waits for the
			// later of the two (readyDeadlineLocked), so a future StartTime
			// would hold an early resume() until the deadline; Toast's
			// resume_task runs it at once. queued_tasks() lists WakeTime.
			t.StartTime, t.QueueTime = now, now
		}
		if seconds := saved.StartTime.Unix(); seconds < 0 || seconds >= task.IndefiniteSuspendStartTime.Unix() {
			// Toast writes an indefinite suspension's start time as INTNUM_MAX
			// (tasks.cc enqueue_suspended_task, write_suspended_task), which a
			// time.Time cannot compare: time.Unix(MaxInt64, 0) reads as long
			// past. Older Barn wrote IndefiniteSuspendStartTime for the same state.
			// Older 64-bit Toast servers wrote INTNUM_MAX through "%d" as -1;
			// Toast's reader treats a negative start time as indefinite
			// (tasks.cc read_task_queue).
			t.WakeTime = time.Time{}
			t.StartTime = task.IndefiniteSuspendStartTime
		}
		if saved.ReadingPlayer != types.ObjNothing {
			t.SetReadingPlayer(saved.ReadingPlayer)
		}
		// Break deadline ties in file order, as for restored forks.
		t.SetQueueSeq(s.scheduler.queueSeq.Add(1))
		s.taskManager.RegisterTask(t)
	}
	for {
		current := atomic.LoadInt64(&s.nextTaskID)
		if current >= saved.ID {
			break
		}
		if atomic.CompareAndSwapInt64(&s.nextTaskID, current, saved.ID) {
			break
		}
	}
	return nil
}

// logSavedProgramWarnings logs the calls to builtins this server lacks in a
// saved task's program as Toast's parser does (db_io.cc my_warning).
func logSavedProgramWarnings(program string, warnings []compiler.Diagnostic) {
	if len(warnings) == 0 {
		return
	}
	slog.Info("PARSER: Warning in "+program+":", slog.String("src", "startup_parser"))
	for _, warning := range warnings {
		slog.Info("           "+warning.Error(), slog.String("src", "startup_parser"))
	}
}

func (s *Runtime) loadQueuedTask(saved *dbformat.QueuedTask) error {
	code := saved.Code
	if lowered, warnings := s.registry.Compiler().LowerUnknownBuiltinCalls(code); lowered != nil {
		logSavedProgramWarnings("forked task", warnings)
		code = lowered
	}
	prog, diagnostics := s.registry.Compiler().CompileMOO(code)
	if len(diagnostics) > 0 {
		return fmt.Errorf("%s", diagnostics[0].Error())
	}
	// The saved code is the fork body alone; number it from the verb line
	// the body began on, as Toast's read_task_queue sets first_lineno.
	prog = prog.WithFirstLine(saved.FirstLine)

	ticks, seconds := backgroundTaskLimits(s.store)
	t := NewTaskFull(saved.ID, saved.Player, prog, ticks, seconds)
	s.populateContextDependencies(t.Context)

	start := time.Unix(saved.StartTime, 0)
	if saved.StartTime <= 0 {
		start = time.Now()
	}
	t.StartTime = start
	t.QueueTime = start
	t.Kind = task.TaskForked
	t.IsForked = true
	t.Programmer = saved.Programmer
	t.This = saved.This
	t.Caller = saved.Player
	t.VerbName = saved.Verb
	t.VerbLoc = saved.VerbLoc
	t.ForkCreator = s
	// The saved receiver is Toast's typed _this. A numbered object is carried
	// by This alone, as a live call on one leaves ThisValue None; an anonymous
	// object, WAIF or primitive receiver is the fork's this value.
	thisValue := saved.ThisValue
	if thisValue.Type() == types.TYPE_OBJ {
		thisValue = types.None
	}
	t.ForkInfo = &types.ForkInfo{
		SourceLines: append([]string(nil), code...),
		FirstLine:   saved.FirstLine,
		ThisObj:     saved.This,
		ThisValue:   thisValue,
		Player:      saved.Player,
		Caller:      saved.Player,
		Verb:        saved.Verb,
		StoredVerb:  saved.StoredVerb,
		VerbLoc:     saved.VerbLoc,
		Debug:       saved.Debug,
	}

	t.Context.ThisObj = saved.This
	t.Context.ThisValue = thisValue
	t.Context.Player = saved.Player
	t.Context.Programmer = saved.Programmer
	t.Context.Verb = saved.Verb

	machine := vm.NewVM(s.store, s.session)
	machine.Context = t.Context
	machine.Task = &t.State
	machine.TickLimit = ticks
	configureVMStackLimit(machine, s.session)
	frame := machine.PrepareVerbFrame(prog, saved.This, saved.Player, saved.Player, saved.Verb, saved.VerbLoc, nil)
	frame.StoredVerb = saved.StoredVerb
	frame.ThisValue = thisValue
	// The fork runs with the debug flag read from its activation line, as
	// Toast's read_activ_as_pi and do_forked_task do. That number is the
	// definer's type code in a file Toast or Barn wrote, so the fork runs
	// with debug on whatever its verb's d flag was.
	frame.VerbDebug = saved.Debug
	// A restored fork runs the recompiled isolated body. Its environment must
	// use that program's names, not the enclosing parent's saved name table.
	// Native reorder_rt_env leaves unmatched slots uninitialized, including
	// implicit type constants; this is not a fresh verb's initialization.
	variables, err := task.RestoreForkEnvironment(prog, saved.Variables)
	if err != nil {
		return err
	}
	t.ForkInfo.Variables = variables
	for slot, name := range prog.VarNames {
		frame.Locals[slot] = variables[name]
	}
	for _, name := range task.CommandVariableNames {
		if value, present := variables[name]; present {
			vm.SetLocalByName(frame, prog, name, value)
		}
	}
	vm.InheritForkEnvironment(frame, variables)
	t.SetVM(machine)

	t.PushFrame(types.ActivationFrame{
		This:       saved.This,
		ThisValue:  thisValue,
		Player:     saved.Player,
		Programmer: saved.Programmer,
		Caller:     saved.Player,
		Verb:       saved.Verb,
		StoredVerb: saved.StoredVerb,
		VerbLoc:    saved.VerbLoc,
		LineNumber: max(saved.FirstLine, 1),
	})

	s.QueueTask(t)
	for {
		current := atomic.LoadInt64(&s.nextTaskID)
		if current >= saved.ID {
			break
		}
		if atomic.CompareAndSwapInt64(&s.nextTaskID, current, saved.ID) {
			break
		}
	}
	return nil
}
