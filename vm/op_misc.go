package vm

import (
	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func (vm *VM) acceptsBuiltinLayout(frame *StackFrame) bool {
	if frame.builtinLayoutProgram != frame.Program || frame.builtinLayoutSession != vm.Builtins {
		return vm.checkBuiltinLayout(frame)
	}
	return frame.builtinLayoutAccepted
}

func (vm *VM) checkBuiltinLayout(frame *StackFrame) bool {
	accepted := vm.Builtins.Registry().Compiler().Accepts(frame.Program)
	frame.builtinLayoutProgram = frame.Program
	frame.builtinLayoutSession = vm.Builtins
	frame.builtinLayoutAccepted = accepted
	return accepted
}

func (vm *VM) fastUnaryBuiltin(frame *StackFrame, id, pc int) bool {
	ctx := vm.Context
	if vm.SP == 0 || vm.Builtins == nil || ctx == nil ||
		ctx.BuiltinTicksConsumed != 0 || ctx.ConflictRetryRequested ||
		(ctx.Store != nil && ctx.StoreTxn == nil) || !vm.acceptsBuiltinLayout(frame) {
		return false
	}
	arg := vm.Stack[vm.SP-1]
	switch arg.Type() {
	case types.TYPE_FLOAT, types.TYPE_LIST, types.TYPE_STR:
		if vm.builtinExec == nil {
			vm.builtinExecution()
		}
		vm.builtinExec.SetBuiltinSite(frame.Program, pc)
	}
	value, ok := vm.Builtins.TryUnaryWithExecution(id, ctx, arg, vm.builtinExec)
	if !ok {
		return false
	}
	vm.Stack[vm.SP-1] = value
	return true
}

// fastUnaryBuiltinOpcode handles a native unary call when its two ticks stay
// within the current interval. A declined call leaves the stack and ticks for
// generic dispatch, including any protected redirection or budget check.
//
//go:noinline
func (vm *VM) fastUnaryBuiltinOpcode(frame *StackFrame, code []byte, ip int) bool {
	id := code[ip+1]
	if code[ip+2] != 1 || !vm.Builtins.HasUnaryValue(id) {
		return false
	}
	before := vm.Ticks
	next := before + 2
	if next >= vm.TickLimit || next>>10 != before>>10 {
		return false
	}
	vm.Ticks = next
	if vm.fastUnaryBuiltin(frame, int(id), ip+3) {
		return true
	}
	vm.Ticks = before
	return false
}

// builtinExecution returns the VM's reusable Execution, bound to the current
// session, context, and task. The service closures are allocated once per VM.
// The DeferredGC-dependent PendingFinalizations hook is re-selected per call.
func (vm *VM) builtinExecution() *builtins.Execution {
	execution := vm.builtinExec
	if execution == nil {
		execution = vm.Builtins.NewExecution(vm.Context, vm.Task)
		execution.ProfileParent = vm
		execution.PushEval = vm.pushEval
		execution.PushPass = func(args []types.Value) types.Result {
			// Builtin operands may borrow storage on the VM stack. A verb
			// activation keeps its arguments until it returns.
			if err := vm.startPass(append([]types.Value(nil), args...), types.None, false); err != nil {
				result := types.Err(errorCode(err))
				result.Reason = exceptionReason(err)
				return result
			}
			return types.Result{Flow: types.FlowBuiltinPush}
		}
		execution.PushProtectedVerb = vm.pushProtectedVerb
		execution.PushMoveLifecycle = vm.startMoveLifecycle
		execution.PushRecycleLifecycle = vm.startRecycleLifecycle
		execution.PushInitialize = vm.pushInitialize
		execution.CollectAnonymousRefs = func(out map[types.ObjID]struct{}) {
			CollectAnonymousRefsFromVM(vm, out)
		}
		execution.ReleaseFinalizable = vm.collectPendingFinalizationsFromValue
		vm.builtinPendingFinalizations = func() []types.Value {
			return CollectPendingFinalizationValues(vm.Store, vm)
		}
		vm.builtinExec = execution
	} else {
		if execution.Session != vm.Builtins {
			execution.Session = vm.Builtins
			execution.Registry = vm.Builtins.Registry()
		}
		execution.Rebind(vm.Context, vm.Task)
	}
	execution.CanSuspend = vm.Resumable
	execution.ExternalIO = vm.ExternalIO
	if vm.Context == nil || !vm.Context.DeferredGC {
		execution.PendingFinalizations = vm.builtinPendingFinalizations
	} else {
		execution.PendingFinalizations = nil
	}
	return execution
}

// executeCallBuiltin runs OP_CALL_BUILTIN and OP_CALL_BUILTIN_WIDE once the
// caller has fetched the function ID operand. Deliberately not inlined: when a
// PGO profile made it hot enough to inline into Execute, every builtin call
// (typeof x1M in BenchmarkVM) ran 9% slower than with it out of line.
//
//go:noinline
func (vm *VM) executeCallBuiltin(funcID int) error {
	argc := vm.FetchByte()
	frame := vm.CurrentFrame()
	if argc == 1 && funcID >= 0 && funcID <= 255 &&
		vm.Builtins.HasUnaryValue(byte(funcID)) && vm.fastUnaryBuiltin(frame, funcID, frame.IP) {
		return nil
	}

	var args []types.Value
	if argc == 0xFF {
		// Splice mode: args list is on top of stack
		listVal := vm.Pop()
		if listVal.Type() != types.TYPE_LIST {
			return newMooError(types.E_TYPE, "expected list for spliced builtin args")
		}
		args = splicedArgs(listVal)
	} else {
		n := int(argc)
		if vm.SP < n {
			panic("stack underflow")
		}
		if n > 0 {
			args = vm.Stack[vm.SP-n : vm.SP]
			vm.SP -= n
		}
		if n >= 2 {
			if err := vm.checkArgList(args); err != nil {
				return err
			}
		}
	}

	// Non-debug frames resume after errors, so consume operands and args first.
	if !vm.acceptsBuiltinLayout(frame) {
		return VMException{Code: types.E_INVARG}
	}

	// A line-less callers() does not need to resolve or write source lines.
	registry := vm.Builtins.Registry()
	if registry.NeedsLineSyncByID(funcID) {
		if registry.NameByID(funcID) != "callers" || (len(args) == 1 && args[0].Truthy()) {
			vm.syncTaskLineNumbers()
		}
	}

	execution := vm.builtinExecution()
	execution.SetBuiltinSite(frame.Program, frame.IP)
	var result types.Result
	if fn := vm.Builtins.ReadyBuiltin(funcID, execution, args); fn != nil {
		result = fn(execution, args)
	} else {
		result = vm.Builtins.CallByIDWithExecution(funcID, execution, args)
	}
	if execution.SplitIO {
		execution.SplitIO = false
		vm.ExternalIO.EndExternalIO(vm)
		vm.checkpointIO = result.Flow != types.FlowSuspend
	}
	if vm.Context != nil && vm.Context.BuiltinTicksConsumed != 0 {
		vm.Ticks += vm.Context.BuiltinTicksConsumed
		vm.Context.BuiltinTicksConsumed = 0
		vm.syncContextTicks()
	}

	if result.Flow == types.FlowException {
		if result.Unreported {
			return unreportedAbort{skipFinally: true}
		}
		if result.Error == types.E_MAXREC && result.Reason == types.ExceptionReasonSecondsBudget {
			// The task ran out of seconds (make_space_pack's abort included).
			return secondsAbort{}
		}
		// Propagate builtin exceptions to executeLoop() so traceback capture
		// happens before any stack unwinding.
		return VMException{Code: result.Error, Value: result.Val, Reason: result.Reason}
	}

	// The runtime is abandoning this attempt at its irreversible-effect boundary
	// (see Context.BeforeIrreversibleEffect): unwind without running any
	// handler. Nothing the attempt did is kept. The flag also catches a stop
	// that happened inside a nested verb-call VM, whose result went back to the
	// builtin that ran it rather than to the runtime.
	if result.Flow == types.FlowAbortAttempt || (vm.Context != nil && vm.Context.ConflictRetryRequested) {
		vm.abortAttempt()
		return nil
	}

	// Handle FlowEvalPush: eval() pushed a frame on this VM.
	// The new frame is already on vm.Frames — just continue execution.
	if result.Flow == types.FlowEvalPush {
		// call_function("eval", ...) names the eval activation's builtin entry
		// call_function, as it does a callback's.
		vm.nameBuiltinCaller(vm.Builtins.Registry().NameByID(funcID))
		return nil
	}
	if result.Flow == types.FlowBuiltinPush {
		vm.nameBuiltinCaller(vm.Builtins.Registry().NameByID(funcID))
		return nil
	}

	// Handle FlowSuspend: yield control back to the execution engine.
	// Push 0 onto the stack first as the return value of suspend() — when
	// Resume() is called, execution continues after the builtin call with
	// this value already on the stack.
	if result.Flow == types.FlowSuspend {
		vm.Push(types.NewInt(0)) // suspend() returns 0 in MOO
		vm.forgetUncaughtError()
		vm.yielded = true
		vm.yieldResult = result
		return nil
	}

	vm.Push(result.Val)
	return nil
}

// getVerbPrototypeFromStore reads the numbered prototype configured for a
// primitive or invalid numbered receiver, or returns ObjNothing.
func getVerbPrototypeFromStore(txn *dbstore.StoreTxn, val types.Value) types.ObjID {
	var propName string
	switch val.Type() {
	case types.TYPE_INT:
		propName = "int_proto"
	case types.TYPE_OBJ:
		propName = "obj_proto"
	case types.TYPE_FLOAT:
		propName = "float_proto"
	case types.TYPE_STR:
		propName = "str_proto"
	case types.TYPE_LIST:
		propName = "list_proto"
	case types.TYPE_MAP:
		propName = "map_proto"
	case types.TYPE_ERR:
		propName = "err_proto"
	case types.TYPE_BOOL:
		propName = "bool_proto"
	default:
		return types.ObjNothing
	}

	propValue, errCode := txn.PropertyValue(0, propName)
	if errCode != types.E_NONE {
		return types.ObjNothing
	}

	if propValue.Type() == types.TYPE_OBJ {
		protoID := propValue.ID()
		if txn.Valid(protoID) {
			return protoID
		}
	}

	return types.ObjNothing
}
