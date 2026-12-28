package engine

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// CallVerb synchronously executes a verb on an object and returns the result
// This is used for server hooks like do_login_command, user_connected, etc.
// Returns a Result with a call stack for traceback formatting
func (s *Runtime) CallVerb(objID types.ObjID, verbName string, args []types.Value, player types.ObjID) (result types.Result) {
	return s.callStandaloneVerb(objID, verbName, args, player, "", true)
}

func (s *Runtime) CallVerbInContext(objID types.ObjID, verbName string, args []types.Value, parent *builtins.Execution) types.Result {
	if parent == nil || parent.Context == nil {
		return types.Err(types.E_INVARG)
	}
	parentCtx := parent.Context
	// This is a separate synchronous VM even though it shares the parent's
	// transaction/context. Count it under the same opaque lease so run_gc cannot
	// exclude the sole owner while both outer and inner VMs hold roots. A
	// sweep-owned hook instead inherits the already-held start barrier.
	if !s.isSweepOwnedContext(parentCtx) {
		if ownerTaskID, claimed, attributable := s.executionContextClaim(parentCtx); claimed {
			if !attributable {
				ownerTaskID = ambiguousExecutionOwnerID
			}
			s.acquireInheritedTaskExecution(ownerTaskID)
			s.acquireExecutionContext(parentCtx, ownerTaskID)
			defer func() {
				s.releaseExecutionContext(parentCtx, ownerTaskID)
				s.releaseTaskExecution(ownerTaskID)
			}()
		}
	}

	var (
		verb     dbstore.VerbView
		defObjID types.ObjID
		err      error
	)
	verb, defObjID, err = parentCtx.StoreTxn.FindCallableVerb(objID, verbName)
	if err != nil {
		return types.Err(types.E_VERBNF)
	}

	prog, diagnostics := s.registry.Compiler().CompileMOOWithKey(verb.Code, verb.CodeKey)
	if len(diagnostics) > 0 {
		slog.Error("verb compile error",
			slog.String("verb", verbName),
			slog.Int64("this", int64(defObjID)),
			slog.String("error", diagnostics[0].Error()))
		return types.Err(types.E_VERBNF)
	}

	player := parentCtx.Player
	if player == types.ObjNothing {
		player = parentCtx.Programmer
	}
	caller := parentCtx.ThisObj

	thisVal := types.Value(types.NewObj(objID))
	frameThisValue := types.None
	var isAnonymous bool
	var anonErr types.ErrorCode
	isAnonymous, anonErr = parentCtx.StoreTxn.ObjectIsAnonymous(objID)
	if anonErr == types.E_NONE && isAnonymous {
		anon := types.NewAnon(objID)
		thisVal = anon
		frameThisValue = anon
	}

	savedThisObj := parentCtx.ThisObj
	savedThisValue := parentCtx.ThisValue
	callerValue := types.NewObj(caller)
	if !savedThisValue.IsNone() {
		callerValue = savedThisValue
	}
	savedVerb := parentCtx.Verb
	savedProgrammer := parentCtx.Programmer
	savedThreadMode := parentCtx.ThreadMode

	parentTask := parent.Task
	stackDepth := 0
	if parentTask != nil {
		_, stackDepth = parentTask.CallStackProgrammer(0)
	}
	// The adapter owns a separate VM, but its first activation and its callees
	// use the remainder of the current task's frame budget.
	stackRemaining := s.session.GetMaxStackDepth(s.store) - stackDepth
	if stackRemaining <= 0 {
		result := types.Err(types.E_MAXREC)
		result.Reason = types.ExceptionReasonFrameDepth
		return result
	}
	// VM.Return restores the caller on normal return. Other exits can leave
	// the hook and its callees on the shared task stack.
	defer func() {
		parentCtx.ThisObj = savedThisObj
		parentCtx.ThisValue = savedThisValue
		parentCtx.Verb = savedVerb
		parentCtx.Programmer = savedProgrammer
		parentCtx.ThreadMode = savedThreadMode
		if parentTask != nil {
			parentTask.TrimCallStack(stackDepth)
		}
	}()

	parentCtx.ThisObj = objID
	parentCtx.ThisValue = frameThisValue
	parentCtx.Verb = verbName
	parentCtx.Programmer = verb.Owner
	parentCtx.ThreadMode = true

	if parentTask != nil {
		parentTask.PushFrame(types.ActivationFrame{
			This:            objID,
			ThisValue:       frameThisValue,
			Player:          player,
			Programmer:      verb.Owner,
			Caller:          caller,
			Verb:            verbName,
			StoredVerbNames: verb.Names,
			VerbLoc:         defObjID,
			Args:            args,
			LineNumber:      1,
		})
	}

	// This adapter is synchronous. Bytecode builtin callbacks that can suspend
	// use continuations on their owning VM through builtinExecution.
	bcVM := vm.AcquireVM(s.store, s.session)
	bcVM.Context = parentCtx
	bcVM.Task = parentTask
	// Its ticks are absorbed into the caller's below, so profile samples taken
	// here bill them, and carry the caller's frames.
	bcVM.SetProfileParent(parent.ProfileParent)
	// A builtin callback is part of the current execution slice. Preserve any
	// earlier callback charges until the outer VM consumes them, and keep this
	// child from consuming those charges a second time.
	remaining := parentCtx.TicksRemaining
	pendingTicks := parentCtx.BuiltinTicksConsumed
	parentCtx.BuiltinTicksConsumed = 0
	bcVM.TickLimit = remaining
	bcVM.MaxStackDepth = stackRemaining

	frame := bcVM.PrepareVerbFrame(prog, objID, player, caller, verbName, defObjID, args)
	frame.ThisValue = frameThisValue
	if !savedThisValue.IsNone() {
		// This VM has no caller frame below the callback activation.
		frame.CallerValue = &callerValue
	}
	frame.IsVerbCall = true
	frame.VerbDebug = verb.Perms.Has(dbstore.VerbDebug)
	frame.StoredVerbNames = verb.Names
	frame.CodeInstall = verb.Install
	frame.SavedThisObj = savedThisObj
	frame.SavedThisValue = savedThisValue
	frame.SavedVerb = savedVerb
	frame.SavedProgrammer = savedProgrammer
	frame.SavedThreadMode = savedThreadMode
	vm.SetLocalByName(frame, prog, "this", thisVal)
	vm.SetLocalByName(frame, prog, "player", types.NewObj(player))
	vm.SetLocalByName(frame, prog, "caller", callerValue)
	vm.SetLocalByName(frame, prog, "verb", types.NewStr(verbName))
	vm.SetLocalByName(frame, prog, "args", types.NewList(args))
	vm.SetLocalByName(frame, prog, "argstr", types.NewStr(""))
	vm.SetLocalByName(frame, prog, "dobjstr", types.NewStr(""))
	vm.SetLocalByName(frame, prog, "iobjstr", types.NewStr(""))
	vm.SetLocalByName(frame, prog, "prepstr", types.NewStr(""))
	vm.SetLocalByName(frame, prog, "dobj", types.NewObj(types.ObjNothing))
	vm.SetLocalByName(frame, prog, "iobj", types.NewObj(types.ObjNothing))

	result := bcVM.ExecuteLoop()
	if parentTask != nil {
		result = s.drainForks(parentTask, bcVM, result)
	}
	parentCtx.TicksRemaining = max(0, remaining-bcVM.Ticks)
	parentCtx.BuiltinTicksConsumed = pendingTicks + bcVM.Ticks
	vm.ReleaseVM(bcVM)
	if result.Flow == types.FlowException {
		trace.Exception(objID, verbName, result.Error)
	} else {
		trace.VerbReturn(objID, verbName, result.Val.Type())
	}
	return result
}

type vmOwnership uint8

const (
	vmOwnershipNone vmOwnership = iota
	vmOwnershipExecution
	vmOwnershipSweep
)

func (s *Runtime) CallVerbWithArgstr(objID types.ObjID, verbName string, args []types.Value, player types.ObjID, argstr string) (result types.Result) {
	return s.callStandaloneVerb(objID, verbName, args, player, argstr, false)
}

// callStandaloneVerb runs a hook that owns its execution. Each attempt is
// admitted by itself, because an attempt's lease ends with its scope.
func (s *Runtime) callStandaloneVerb(objID types.ObjID, verbName string, args []types.Value, player types.ObjID, argstr string, system bool) types.Result {
	roots := s.pinAdmissionRoots(objID, args)
	defer roots.release()
	attempt := func(attempt int) (types.Result, bool) {
		scope, err := s.enterInput(player, system)
		if err != nil {
			return types.Err(types.E_INTRPT), false
		}
		defer scope.Finish()
		return s.callVerbAttempt(types.NewObj(objID), verbName, args, player, argstr, vmOwnershipNone, 0, scope, attempt)
	}
	return retryLostHook(attempt)
}

// callVerbWithArgstr runs a hook under its caller's ownership.
func (s *Runtime) callVerbWithArgstr(receiver types.Value, verbName string, args []types.Value, player types.ObjID, argstr string, ownership vmOwnership, ownerTaskID int64, scope *admission.Scope) types.Result {
	return retryLostHook(func(attempt int) (types.Result, bool) {
		return s.callVerbAttempt(receiver, verbName, args, player, argstr, ownership, ownerTaskID, scope, attempt)
	})
}

// retryLostHook re-runs a hook whose commit lost to another task's, as the
// runtime re-runs a task's slice: the attempt published nothing, and its error
// is one no serial execution gives. Attempts after the first hold the commit
// gate, so they cannot lose, except in a hook nested in another execution.
func retryLostHook(attempt func(attempt int) (result types.Result, lost bool)) types.Result {
	for n := 0; ; n++ {
		result, lost := attempt(n)
		if !lost {
			return result
		}
	}
}

// callVerbAttempt is one attempt of a hook. lost reports that its commit lost
// and that it can run again.
func (s *Runtime) callVerbAttempt(receiver types.Value, verbName string, args []types.Value, player types.ObjID, argstr string, ownership vmOwnership, ownerTaskID int64, scope *admission.Scope, attempt int) (result types.Result, lost bool) {
	// A standalone VM, which can outlive the caller's slice when it suspends,
	// holds the receiver and arguments.
	s.store.MarkFinalizersEscaped(receiver)
	for _, arg := range args {
		s.store.MarkFinalizersEscaped(arg)
	}
	objID := receiver.ID()
	if receiver.Type() == types.TYPE_WAIF {
		objID = receiver.Class()
	}
	// A hook nested in another execution keeps its owner's gate arrangement.
	ownsGate := ownership != vmOwnershipExecution
	if s.beginFinalizationProducer() {
		defer s.finishFinalizationProducer()
	}
	var standaloneLease bool
	var inheritedLease bool
	var ownedCtx *task.Context
	// A sweep runs as a registered task with a row, which its commit ends.
	var ownRow dbstore.TaskRow
	var hasOwnRow bool
	var sweepTask *Task
	var t *Task
	// Recover from panics in compile/execute to avoid crashing the server
	defer func() {
		if r := recover(); r != nil {
			s.noteRecoveredPanic()
			slog.Error("panic in verb call",
				slog.Int64("this", int64(objID)),
				slog.String("verb", verbName),
				slog.Int64("player", int64(player)),
				slog.String("panic", fmt.Sprint(r)),
				slog.String("go_stack", string(debug.Stack())))
			result, lost = types.Err(types.E_NONE), false
			if t != nil && ownedCtx != nil {
				s.discardCreatedForks(t)
				builtins.DiscardPendingEffects(s.session.NewExecution(ownedCtx, &t.State))
			}
			if sweepTask != nil && sweepTask.GetState() != task.TaskCompleted {
				sweepTask.Result = result
				sweepTask.setMetricOutcome(metrics.TaskPanic)
				sweepTask.SetState(task.TaskKilled)
			}
		}
		if ownedCtx != nil {
			switch ownership {
			case vmOwnershipExecution:
				s.releaseExecutionContext(ownedCtx, ownerTaskID)
			case vmOwnershipSweep:
				s.releaseSweepContext(ownedCtx)
			}
		}
		if sweepTask != nil {
			// Terminal status and physical handoff settle the row before Done.
			s.scheduler.ReleaseExecution(sweepTask)
			s.taskManager.NotifyScheduleChange()
			sweepTask.CloseDoneIfSettled()
		}
		if inheritedLease {
			s.releaseTaskExecution(ownerTaskID)
		}
		if standaloneLease {
			s.releaseTaskExecution(ownerTaskID)
			scope.Finish()
			s.flushDeferredGC()
		}
	}()

	// Create the lightweight task without touching the target or arguments, then
	// publish ownership at the earliest safe entry. Anonymous/waif arguments are
	// roots even during trace, lookup, and compile, before a VM frame exists to be
	// scanned by GC.
	t = &Task{State: task.State{
		Owner:       player,
		Programmer:  player, // Will be updated to verb owner if verb found
		CallStack:   make([]types.ActivationFrame, 0),
		TaskLocal:   types.NewEmptyMap(), // Initialize task_local to empty map
		ForkCreator: s,                   // Enable fork support in server hooks
	}}
	switch ownership {
	case vmOwnershipNone:
		ownerTaskID, standaloneLease = s.startTaskExecution(t, true)
		if !standaloneLease {
			return types.Err(types.E_INTRPT), false
		}
		scope.Start()
		ownership = vmOwnershipExecution
	case vmOwnershipExecution:
		s.acquireInheritedTaskExecution(ownerTaskID)
		inheritedLease = true
		defer t.EndSlice()
	case vmOwnershipSweep:
		ticks, seconds := foregroundTaskLimits(s.store)
		t = NewTaskFull(s.newTaskID(), player, nil, ticks, seconds)
		t.ForkCreator = s
	}

	// Trace only after the direct path owns either a physical lease or the
	// caller's sweep barrier.
	trace.VerbCall(objID, verbName, len(args), player, player)

	// Look up the verb to get its owner for programmer permissions
	verb, defObjID, err := s.store.DirectTxn().FindCallableVerb(objID, verbName)
	if err != nil {
		// Verb not found
		result := types.Result{
			Flow:  types.FlowException,
			Error: types.E_VERBNF,
			Val:   types.None,
		}
		// Don't log E_VERBNF for optional hooks
		return result, false
	}

	// Compile verb to bytecode, keyed by the store's content key.
	prog, diagnostics := s.registry.Compiler().CompileMOOWithKey(verb.Code, verb.CodeKey)
	if len(diagnostics) > 0 {
		slog.Error("verb failed to compile",
			slog.String("verb", verbName),
			slog.Int64("verbloc", int64(defObjID)),
			slog.String("diagnostic", diagnostics[0].Error()))
		return types.Result{
			Flow:  types.FlowException,
			Error: types.E_VERBNF,
			Val:   types.None,
		}, false
	}

	// Update programmer to verb owner now that we found the verb
	t.Programmer = verb.Owner

	thisVal := types.NewObj(objID)
	frameThisValue := types.None
	if isAnonymous, errCode := s.store.DirectTxn().ObjectIsAnonymous(objID); errCode == types.E_NONE && isAnonymous {
		anon := types.NewAnon(objID)
		thisVal = anon
		frameThisValue = anon
	}
	if receiver.Type() == types.TYPE_WAIF {
		thisVal = receiver
		frameThisValue = receiver
	}

	ctx := task.NewContext()
	ctx.Player = player
	ctx.Programmer = verb.Owner // Programmer is verb owner, not player
	ctx.ThisObj = objID
	ctx.ThisValue = frameThisValue
	ctx.Verb = verbName
	ctx.ServerInitiated = true // Mark as server-initiated
	ctx.Store = s.store
	gate := sliceGate{holds: &s.gateHolds, key: gateHolderKey{This: objID, Verb: verbName}}
	defer gate.drop()
	if attempt > 0 && ownsGate {
		// Taken before the snapshot, so nothing this attempt reads can be stale.
		gateWait, err := gate.acquire(s.ctx, s.store, gateCauseRetryBudget, "", gateTicksAtLaunch)
		if err != nil {
			return types.Err(types.E_INTRPT), false
		}
		if scope != nil {
			scope.Waited(gateWait)
		}
	}
	startTxn := s.store.BeginRuntimeSnapshot(false)
	ctx.StoreTxn = startTxn
	if gate.held() {
		gate.bind(startTxn)
	}
	defer func() {
		ctx.StoreTxn.ReturnCreatedIDs()
		ctx.StoreTxn = s.store.DirectTxn()
		startTxn.ReturnSliceSnapshot()
	}()
	ctx.StoreTxn.SetConflictLabel(objID, verbName)
	ctx.Admission = scope
	ctx.RuntimeOptions = s.options
	// Forks the hook creates stage their rows in its transaction
	// (CreateForkedTask), so a hook that does not commit discards them.
	t.Context = ctx
	// A standalone or sweep-owned hook crosses the same
	// irreversible-effect boundary as a task attempt: a coarse builtin's live
	// mutation is published at once while the hook's other writes wait for its
	// commit, so the hook holds the commit gate exclusively from there to its
	// commit, which is what marks the snapshots that see its first half
	// (runTask's BeforeIrreversibleEffect). If the renewal loses, the effect has
	// not happened and the hook runs again.
	boundaryCanceled, boundaryLost := false, false
	if ownsGate {
		ctx.BeforeIrreversibleEffect = func(builtin string) bool {
			if gate.held() {
				return false
			}
			gateWait, err := gate.acquire(s.ctx, s.store, fmt.Sprintf("#%d:%s", ctx.ThisObj, ctx.Verb), builtin, gateTicksFromVM)
			if err != nil {
				boundaryCanceled = true
				return true
			}
			if scope != nil {
				scope.Waited(gateWait)
			}
			ctx.StoreTxn.NoteCommitGateWait(gateWait)
			ctx.StoreTxn.NoteBoundary(builtin)
			if _, code := s.renewUnderGate(ctx, &t.State, &gate); code != types.E_NONE && ctx.StoreTxn.ValidationFailed() {
				boundaryLost = true
			}
			return boundaryLost
		}
	}
	if ownership == vmOwnershipSweep {
		ctx.TaskID = t.ID
		ctx.DeferredGC = true
		t.This = objID
		t.Caller = types.ObjNothing
		t.VerbName = verbName
		t.VerbLoc = defObjID
		t.Done = make(chan struct{})
		t.SetState(task.TaskRunning)
		t.StartExecution()
		sweepTask = t
		s.taskManager.registerForeground(t)
		ownRow, hasOwnRow = s.readOwnRow(t, ctx.StoreTxn)
	}
	hookIdentity := metrics.Identity{TaskID: ownerTaskID, This: int64(objID), Verb: verbName}
	if ownership == vmOwnershipSweep {
		hookIdentity.TaskID = t.ID
	} else if ownerTaskID < 0 && ownerTaskID != ambiguousExecutionOwnerID {
		hookIdentity.TaskID = 0
	}
	ctx.StoreTxn.SetCommitWaitObserver(sharedCommitWaitObserver(scope, hookIdentity, nil))

	// Propagate the already-published ownership to nested registry hooks.
	switch ownership {
	case vmOwnershipExecution:
		s.acquireExecutionContext(ctx, ownerTaskID)
	case vmOwnershipSweep:
		s.acquireSweepContext(ctx)
	}
	ownedCtx = ctx

	// Push activation frame for traceback support
	t.PushFrame(types.ActivationFrame{
		This:            objID,
		ThisValue:       frameThisValue,
		Player:          player,
		Programmer:      verb.Owner,
		Caller:          types.ObjNothing, // Toast: server-initiated hooks run with caller = #-1
		Verb:            verbName,
		VerbLoc:         defObjID,
		Args:            args,
		LineNumber:      1,
		ServerInitiated: true,
	})

	// Sweep-owned hooks retain this VM when they suspend. Other synchronous
	// callers release it after execution and publication.
	bcVM := vm.AcquireVM(s.store, s.session)
	bcVM.Context = ctx
	bcVM.Task = &t.State
	bcVM.Resumable = ownership == vmOwnershipSweep
	// This standalone hook owns a fresh foreground slice. Start its budget only
	// after admission and setup, just as the normal task execution path does.
	ticks, seconds := foregroundTaskLimits(s.store)
	t.ResetExecutionBudget(ticks, seconds, time.Now())
	bcVM.TickLimit = ticks
	configureVMStackLimit(bcVM, s.session)

	// Build the initial verb frame explicitly so we can preserve ANON `this`.
	// Toast sets caller = #-1 in server-initiated hook calls (do_command etc.);
	// conformance parser::do_command_sees_command_verb_and_argstr pins this.
	frame := bcVM.PrepareVerbFrame(prog, objID, player, types.ObjNothing, verbName, defObjID, args)
	frame.ThisValue = frameThisValue
	frame.VerbDebug = verb.Perms.Has(dbstore.VerbDebug)
	frame.CodeInstall, frame.CoverageNames = verb.Install, verb.Names
	vm.SetLocalByName(frame, prog, "this", thisVal)
	vm.SetLocalByName(frame, prog, "player", types.NewObj(player))
	vm.SetLocalByName(frame, prog, "caller", types.NewObj(types.ObjNothing))
	vm.SetLocalByName(frame, prog, "verb", types.NewStr(verbName))
	vm.SetLocalByName(frame, prog, "args", types.NewList(args))
	vm.SetLocalByName(frame, prog, "argstr", types.NewStr(argstr))
	result = bcVM.ExecuteLoop()

	// Handle fork yields: create child tasks and resume parent
	result = s.drainForks(&t.State, bcVM, result)
	if boundaryCanceled {
		s.discardCreatedForks(t)
		builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
		vm.ReleaseVM(bcVM)
		return types.Err(types.E_INTRPT), false
	}
	if hasOwnRow && !boundaryLost {
		ctx.StoreTxn.StageTaskRow(t.ID, ownEndRow(t, ownRow, result))
		if result.Flow == types.FlowSuspend && ownership == vmOwnershipSweep {
			s.stageSuspended(t, ctx.StoreTxn, bcVM)
		}
	}
	committed := !boundaryLost
	if committed && ownership == vmOwnershipSweep && thisVal.Type() == types.TYPE_WAIF {
		ctx.StoreTxn.StageRecycled(thisVal)
	}
	lost = boundaryLost
	if committed && ctx.StoreTxn.HasWrites() {
		if errCode := ctx.StoreTxn.Commit(); errCode != types.E_NONE {
			result = types.Err(errCode)
			committed = false
			// A renewed transaction has published part of the hook.
			lost = ctx.StoreTxn == startTxn && ctx.StoreTxn.ValidationFailed() &&
				!ctx.LiveStoreMutated && !ctx.IrreversibleSideEffect && attempt < maxConflictRetryAttempts
		} else if hasOwnRow && result.Flow != types.FlowSuspend {
			t.rowFinished.Store(true)
		}
	}
	gate.release(ctx.StoreTxn)
	if committed {
		ctx.StoreTxn.RecordStaged()
		t.CreatedForks = nil
		builtins.FlushPendingEffects(s.session.NewExecution(ctx, &t.State))
	} else {
		s.discardCreatedForks(t)
		builtins.DiscardPendingEffects(s.session.NewExecution(ctx, &t.State))
	}
	if lost {
		s.store.NoteCommitRetry()
		if sweepTask != nil {
			t.SetState(task.TaskKilled)
		}
		vm.ReleaseVM(bcVM)
		return result, true
	}
	if committed {
		s.releaseHookValues(t, ctx, bcVM, result)
	}
	if ownership == vmOwnershipSweep {
		t.Result = result
		if result.Flow == types.FlowSuspend && committed {
			ctx.DeferredGC = false
			t.SetVM(bcVM)
			if t.GetState() == task.TaskQueued {
				s.scheduler.RequeueYield(t, time.Now())
			}
			return result, false
		}
		if result.Flow == types.FlowException {
			if !result.Unreported {
				t.setMetricOutcome(metrics.TaskMOOError)
			}
			t.SetState(task.TaskKilled)
		} else {
			t.SetState(task.TaskCompleted)
		}
	}
	vm.ReleaseVM(bcVM)

	// Extract call stack BEFORE popping frames
	if result.Flow == types.FlowException && !result.Unreported {
		stack := t.GetCallStack()
		if result.CallStack != nil {
			stack = result.CallStack
		}
		result.CallStack = stack
		// Log traceback to server log
		s.logCallVerbTraceback(objID, verbName, result, player)
		// Trace exception
		trace.Exception(objID, verbName, result.Error)
	} else if !result.Unreported {
		// Trace return value
		trace.VerbReturn(objID, verbName, result.Val.Type())
	}

	// Clean up call stack
	t.PopFrame()

	return result, false
}
