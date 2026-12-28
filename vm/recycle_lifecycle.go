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
		return vm.resumeRecycleLifecycle(state)
	}
	if _, _, err := findCallableVerbForRead(vm.Context.StoreTxn, request.Object.ID(), "recycle"); err != nil {
		return vm.resumeRecycleLifecycle(state)
	}
	if err := vm.startVerbCall(request.Object, "recycle", nil); err != nil {
		// Toast continues cleanup when call_verb refuses the hook at the frame
		// limit, just as when no hook exists. An error raised inside a running
		// hook still follows the ordinary continuation error path.
		if ec := errorCode(err); ec == types.E_VERBNF || ec == types.E_MAXREC {
			return vm.resumeRecycleLifecycle(state)
		}
		return moveLifecycleErrorResult(err)
	}
	frame := vm.CurrentFrame()
	frame.DiscardReturn = true
	frame.RecycleContinuation = state
	vm.markBuiltinCaller("recycle", 2)
	return types.Result{Flow: types.FlowBuiltinPush}
}

// finishRecycleAfterUnwind completes recycle() after the recycle hook or an
// :exitfunc raised, or ended the task by killing it or exhausting its budget.
// Toast's unwind_stack (execute.cc, FIN_RAISE and FIN_ABORT) re-enters
// bf_recycle with zero: it still moves every content and the object itself to
// #-1 and destroys the object, but each :exitfunc activation move_to_nothing
// pushes is freed without running, and the builtin's own errors are discarded.
// Only FlowAbortAttempt in the result concerns the caller.
func (vm *VM) finishRecycleAfterUnwind(state *recycleContinuation) types.Result {
	execution := vm.Builtins.NewExecution(vm.Context, vm.Task)
	execution.ReleaseFinalizable = vm.collectPendingFinalizationsFromValue
	for {
		target, _, result := builtins.NextRecycleExit(execution, state.request.Object)
		if result.Flow == types.FlowAbortAttempt {
			return result
		}
		if result.IsError() {
			vm.Builtins.EndRecycle(state.request.Object)
			return result
		}
		if target.IsNone() {
			return finishRecycle(execution, state)
		}
	}
}

// finishRecycle destroys the object once NextRecycleExit has moved everything.
func finishRecycle(execution *builtins.Execution, state *recycleContinuation) types.Result {
	request := state.request
	request.OldContents = nil
	request.OldLocation = types.ObjNothing
	return builtins.FinishRecycleLifecycle(execution, request, types.Ok(types.NewInt(0)))
}

// abortAttempt yields FlowAbortAttempt: the runtime is abandoning this attempt
// at its irreversible-effect boundary and re-runs the task. No handler runs
// and nothing the attempt did is kept.
func (vm *VM) abortAttempt() {
	vm.yielded = true
	vm.yieldResult = types.Result{Flow: types.FlowAbortAttempt}
}

func (vm *VM) resumeRecycleLifecycle(state *recycleContinuation) types.Result {
	execution := vm.Builtins.NewExecution(vm.Context, vm.Task)
	execution.ReleaseFinalizable = vm.collectPendingFinalizationsFromValue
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
			return finishRecycle(execution, state)
		}
		if _, _, err := findCallableVerbForRead(vm.Context.StoreTxn, target.ID(), "exitfunc"); err != nil {
			continue
		}
		if err := vm.startVerbCall(target, "exitfunc", []types.Value{content}); err != nil {
			// Toast's move_to_nothing goes on without an :exitfunc that
			// call_verb refuses, at the frame limit too.
			continue
		}
		state.exitCallback = true
		frame := vm.CurrentFrame()
		frame.DiscardReturn = true
		frame.RecycleContinuation = state
		vm.markBuiltinCaller("recycle", 2)
		return types.Result{Flow: types.FlowBuiltinPush}
	}
}
