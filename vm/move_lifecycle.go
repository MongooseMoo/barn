package vm

import (
	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

const (
	moveAwaitAccept = iota + 1
	moveAwaitExit
	moveAwaitEnter
)

func (vm *VM) startMoveLifecycle(request builtins.MoveLifecycleRequest) types.Result {
	state := &task.MoveContinuationSnapshot{
		Stage:         moveAwaitAccept,
		What:          request.What,
		Where:         request.Where,
		OldLocation:   types.None,
		Position:      request.Position,
		Decentralized: !vm.Context.LiveStoreMutated,
	}
	if request.Where.ID() == types.ObjNothing {
		return vm.resumeMoveLifecycle(state, types.Err(types.E_VERBNF))
	}
	return vm.startOrSkipMoveLifecycleVerb(state, request.Where, "accept")
}

func (vm *VM) startOrSkipMoveLifecycleVerb(state *task.MoveContinuationSnapshot, target types.Value, verbName string) types.Result {
	started, err := vm.pushMoveLifecycleVerb(state, target, verbName)
	if err != nil {
		return moveLifecycleErrorResult(err)
	}
	if started {
		return types.Result{Flow: types.FlowBuiltinPush}
	}
	return vm.resumeMoveLifecycle(state, types.Err(types.E_VERBNF))
}

func (vm *VM) pushMoveLifecycleVerb(state *task.MoveContinuationSnapshot, target types.Value, verbName string) (bool, error) {
	if vm.Context == nil || vm.Context.StoreTxn == nil {
		return false, newMooError(types.E_INVARG, "move lifecycle has no transaction")
	}
	if _, _, err := findCallableVerbForRead(vm.Context.StoreTxn, target.ID(), verbName); err != nil {
		return false, nil
	}
	if err := vm.startVerbCall(target, verbName, []types.Value{state.What}); err != nil {
		if errorCode(err) == types.E_VERBNF {
			return false, nil
		}
		return false, err
	}
	frame := vm.CurrentFrame()
	if frame == nil {
		return false, newMooError(types.E_INVARG, "move lifecycle verb created no frame")
	}
	frame.DiscardReturn = true
	frame.MoveContinuation = cloneMoveContinuation(state)
	vm.markBuiltinCaller("move", state.Stage+1)
	return true, nil
}

func (vm *VM) resumeMoveLifecycle(state *task.MoveContinuationSnapshot, hookResult types.Result) types.Result {
	switch state.Stage {
	case moveAwaitAccept:
		// No :accept verb counts as a refusal, except for a move to #-1.
		accepted := state.Where.ID() == types.ObjNothing ||
			hookResult.Flow != types.FlowException && hookResult.Val.Truthy()
		if errCode := vm.moveAfterAccept(state, accepted, vm.Context.Programmer); errCode != types.E_NONE {
			return types.Err(errCode)
		}
		oldLocation := state.OldLocation
		if oldLocation.IsNone() || oldLocation.ID() == state.Where.ID() {
			return types.Ok(types.NewInt(0))
		}
		if oldLocation.ID() != types.ObjNothing && vm.Context.StoreTxn.Valid(oldLocation.ID()) {
			state.Stage = moveAwaitExit
			return vm.startOrSkipMoveLifecycleVerb(state, oldLocation, "exitfunc")
		}
		return vm.continueMoveLifecycleAfterExit(state)

	case moveAwaitExit:
		if hookResult.Flow == types.FlowException && hookResult.Error != types.E_VERBNF {
			return hookResult
		}
		return vm.continueMoveLifecycleAfterExit(state)

	case moveAwaitEnter:
		if hookResult.Flow == types.FlowException && hookResult.Error != types.E_VERBNF {
			return hookResult
		}
		return types.Ok(types.NewInt(0))

	default:
		return types.Err(types.E_INVARG)
	}
}

// moveAfterAccept makes the move once :accept has answered. Only a wizard's
// move goes on after a refusal. state.OldLocation stays None when :accept left
// nothing to move.
func (vm *VM) moveAfterAccept(state *task.MoveContinuationSnapshot, accepted bool, programmer types.ObjID) types.ErrorCode {
	if !accepted && !vm.Context.StoreTxn.IsWizard(programmer) {
		return types.E_NACC
	}
	// accept may have recycled either object; Toast then returns 0 without moving.
	if !vm.Context.StoreTxn.Valid(state.What.ID()) ||
		(state.Where.ID() != types.ObjNothing && !vm.Context.StoreTxn.Valid(state.Where.ID())) {
		return types.E_NONE
	}
	oldLocation, errCode := builtins.ApplyMoveLifecycle(
		vm.Builtins.NewExecution(vm.Context, vm.Task),
		state.What,
		state.Where,
		state.Position,
	)
	if errCode == types.E_NONE {
		state.OldLocation = oldLocation
	}
	return errCode
}

// finishMoveAfterUnwind completes move() after its callback raised, or ended
// the task by killing it or exhausting its budget. Toast's unwind_stack
// (execute.cc, FIN_RAISE and FIN_ABORT) re-enters bf_move with zero as the
// callback's answer and the callback's programmer as its own, discards the
// builtin's errors, and frees any :exitfunc or :enterfunc activation it pushes
// without running it. So a raising :accept refuses the move unless a wizard's
// verb raised, and after :exitfunc or :enterfunc nothing is left to do.
func (vm *VM) finishMoveAfterUnwind(state *task.MoveContinuationSnapshot, programmer types.ObjID) {
	if state.Stage == moveAwaitAccept {
		vm.moveAfterAccept(state, false, programmer)
	}
}

func (vm *VM) continueMoveLifecycleAfterExit(state *task.MoveContinuationSnapshot) types.Result {
	execution := vm.Builtins.NewExecution(vm.Context, vm.Task)
	if !builtins.MoveLifecycleAtDestination(execution, state.What, state.Where) {
		return types.Ok(types.NewInt(0))
	}
	state.Stage = moveAwaitEnter
	return vm.startOrSkipMoveLifecycleVerb(state, state.Where, "enterfunc")
}

func moveLifecycleErrorResult(err error) types.Result {
	errCode := errorCode(err)
	if errCode == types.E_NONE {
		errCode = types.E_INVARG
	}
	result := types.Err(errCode)
	result.Reason = exceptionReason(err)
	return result
}
