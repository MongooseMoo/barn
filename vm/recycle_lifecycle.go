package vm

import (
	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/types"
)

type recycleContinuation struct {
	request      builtins.RecycleLifecycleRequest
	exitCallback bool
}

func (vm *VM) startRecycleLifecycle(request builtins.RecycleLifecycleRequest) types.Result {
	state := &recycleContinuation{request: request}
	if vm.Context == nil || vm.Context.StoreTxn == nil {
		return vm.resumeRecycleLifecycle(state, recycleHookAbsent)
	}
	if _, _, err := findCallableVerbForRead(vm.Context.StoreTxn, request.Object.ID(), "recycle"); err != nil {
		return vm.resumeRecycleLifecycle(state, recycleHookAbsent)
	}
	if err := vm.startVerbCall(request.Object, "recycle", nil); err != nil {
		// Toast continues cleanup when call_verb refuses the hook at the frame
		// limit, just as when no hook exists. An error raised inside a running
		// hook still follows the ordinary continuation error path.
		if ec := errorCode(err); ec == types.E_VERBNF || ec == types.E_MAXREC {
			return vm.resumeRecycleLifecycle(state, recycleHookAbsent)
		}
		return moveLifecycleErrorResult(err)
	}
	frame := vm.CurrentFrame()
	frame.DiscardReturn = true
	frame.RecycleContinuation = state
	vm.markBuiltinCaller("recycle", 2)
	return types.Result{Flow: types.FlowBuiltinPush}
}

// recycleHookAbsent resumes cleanup when no recycle hook ran. Toast's
// bf_recycle falls through to the moves when call_verb returns E_VERBNF or
// E_MAXREC; a hook that ran and raised E_VERBNF takes the raise path instead.
var recycleHookAbsent = types.Ok(types.NewInt(0))

// finishRecycleAfterRaise completes recycle() after the recycle hook or an
// :exitfunc raised. Toast's unwind_stack (execute.cc, FIN_RAISE) re-enters
// bf_recycle with zero: it still moves every content and the object itself to
// #-1 and destroys the object, but each :exitfunc activation move_to_nothing
// pushes is freed without running, the builtin's own errors are discarded, and
// the original error propagates.
func (vm *VM) finishRecycleAfterRaise(execution *builtins.Execution, state *recycleContinuation, raised types.Result) types.Result {
	for {
		target, _, result := builtins.NextRecycleExit(execution, state.request.Object)
		if result.Flow == types.FlowAbortAttempt {
			return result
		}
		if result.IsError() {
			vm.Builtins.EndRecycle(state.request.Object)
			return raised
		}
		if target.IsNone() {
			break
		}
	}
	request := state.request
	request.OldContents = nil
	request.OldLocation = types.ObjNothing
	if result := builtins.FinishRecycleLifecycle(execution, request, raised); result.Flow == types.FlowAbortAttempt {
		return result
	}
	return raised
}

// abortAttempt yields FlowAbortAttempt: the runtime is abandoning this attempt
// at its irreversible-effect boundary and re-runs the task. No handler runs
// and nothing the attempt did is kept.
func (vm *VM) abortAttempt() {
	vm.yielded = true
	vm.yieldResult = types.Result{Flow: types.FlowAbortAttempt}
}

func (vm *VM) resumeRecycleLifecycle(state *recycleContinuation, hookResult types.Result) types.Result {
	execution := vm.Builtins.NewExecution(vm.Context, vm.Task)
	if hookResult.IsError() {
		return vm.finishRecycleAfterRaise(execution, state, hookResult)
	}
	for {
		target, content, result := builtins.NextRecycleExit(execution, state.request.Object)
		if result.Flow == types.FlowAbortAttempt {
			return result
		}
		if result.IsError() {
			vm.Builtins.EndRecycle(state.request.Object)
			return result
		}
		if target.IsNone() {
			request := state.request
			request.OldContents = nil
			request.OldLocation = types.ObjNothing
			return builtins.FinishRecycleLifecycle(execution, request, hookResult)
		}
		if _, _, err := findCallableVerbForRead(vm.Context.StoreTxn, target.ID(), "exitfunc"); err != nil {
			continue
		}
		if err := vm.startVerbCall(target, "exitfunc", []types.Value{content}); err != nil {
			vm.Builtins.EndRecycle(state.request.Object)
			return moveLifecycleErrorResult(err)
		}
		state.exitCallback = true
		frame := vm.CurrentFrame()
		frame.DiscardReturn = true
		frame.RecycleContinuation = state
		vm.markBuiltinCaller("recycle", 2)
		return types.Result{Flow: types.FlowBuiltinPush}
	}
}
