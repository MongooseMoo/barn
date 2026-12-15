package vm

import (
	"math"
	"strings"

	"github.com/MongooseMoo/barn/types"
)

// buildTraceback emits the innermost activations through the catching
// activation. A builtin row joins two visible activations and does not
// consume the activation bound.
func (vm *VM) buildTraceback(maxDepth int) types.Value {
	if vm.Context == nil || vm.Task == nil {
		return types.NewList([]types.Value{})
	}
	includeVariables := vm.Builtins != nil && vm.Builtins.IncludeRTVars(vm.Context)
	if includeVariables {
		vm.snapshotTaskRuntimeVariables()
	}
	var frames []types.Value
	vm.Task.VisitCallStack(func(stack []types.ActivationFrame) {
		bottom := max(0, len(stack)-maxDepth)
		frames = make([]types.Value, 0, len(stack)-bottom)
		for i := len(stack) - 1; i >= bottom; i-- {
			frame := &stack[i]
			if !frame.ServerInitiated || frame.IsEvalFrame {
				display := *frame
				if i < len(vm.Frames) {
					display.LineNumber = stackFrameLine(vm.Frames[i])
				}
				if display.ThisValue.Type() == types.TYPE_ANON {
					display.ThisValue = types.NewAnon(types.ObjNothing)
				}
				frames = append(frames, display.ToList(true, includeVariables))
			}
			// A command eval has no calling builtin. User eval (including
			// through call_function) has a builtin continuation and can
			// propagate to a handler below its activation.
			if frame.IsEvalFrame && frame.BuiltinCaller == "" {
				break
			}
			if i > bottom && frame.BuiltinCaller != "" {
				builtin := frame.BuiltinActivation()
				frames = append(frames, builtin.ToList(true, includeVariables))
			}
		}
	})
	return types.NewList(frames)
}

// activationFramesForException restores the original stack held across a
// finally block. The live activations have already unwound when it re-raises.
func (vm *VM) activationFramesForException(value types.Value) []types.ActivationFrame {
	if value.Type() != types.TYPE_LIST || value.Len() != 4 || value.Get(4).Type() != types.TYPE_LIST {
		return nil
	}
	traceback := value.Get(4)
	stack := make([]types.ActivationFrame, 0, traceback.Len())
	for i := traceback.Len(); i > 0; i-- {
		entry := traceback.Get(i)
		if entry.Type() != types.TYPE_LIST || entry.Len() < 6 {
			return nil
		}
		frame := types.ActivationFrame{
			This: types.ObjNothing, ThisValue: entry.Get(1),
			Verb: entry.Get(2).Str(), Programmer: entry.Get(3).Obj(),
			VerbLoc: entry.Get(4).Obj(), Player: entry.Get(5).Obj(),
			LineNumber: int(entry.Get(6).Int()),
		}
		if frame.ThisValue.Type() == types.TYPE_OBJ {
			frame.This = frame.ThisValue.Obj()
			frame.ThisValue = types.None
		}
		if entry.Len() >= 7 {
			frame.RuntimeVariables = entry.Get(7)
		}
		if vm.Context != nil && vm.Context.StoreTxn != nil {
			if verb, _, err := vm.Context.StoreTxn.FindVerb(frame.VerbLoc, frame.Verb); err == nil {
				frame.StoredVerbNames = verb.Names
				if frame.LineNumber > 0 && frame.LineNumber <= len(verb.Code) {
					frame.SourceLine = strings.TrimSpace(verb.Code[frame.LineNumber-1])
				}
			}
		}
		stack = append(stack, frame)
	}
	return stack
}

// tracebackBoundary finds the nearest matching except arm. Finally handlers
// do not stop propagation, so the bound is still measured to the catcher.
func (vm *VM) tracebackBoundary(code types.Value) int {
	for i := len(vm.Frames) - 1; i >= 0; i-- {
		frame := vm.Frames[i]
		for j := len(frame.ExceptStack) - 1; j >= 0; j-- {
			if vm.handlerMatches(frame, &frame.ExceptStack[j], code) {
				return len(vm.Frames) - i
			}
		}
	}
	return math.MaxInt
}

// snapshotActivationFrames captures the current VM call chain as activation
// frames for traceback formatting.
func (vm *VM) snapshotActivationFrames(topLine int) []types.ActivationFrame {
	if len(vm.Frames) == 0 {
		return nil
	}

	includeVariables := vm.Builtins != nil && vm.Builtins.IncludeRTVars(vm.Context)
	var taskStack []types.ActivationFrame
	if vm.Task != nil {
		taskStack = vm.Task.GetCallStack()
	}

	stack := make([]types.ActivationFrame, 0, len(vm.Frames))
	for i, frame := range vm.Frames {
		line := 1
		if i == len(vm.Frames)-1 {
			line = topLine
		} else if frame.Program != nil {
			// For caller frames, IP points at the next instruction to execute.
			// Use IP-1 so traceback lines point at the call site that led here.
			ip := frame.IP - 1
			if ip < 0 {
				ip = 0
			}
			line = frame.Program.LineForIP(ip)
		}

		programmer := types.ObjNothing
		serverInitiated := false
		if i < len(taskStack) {
			programmer = taskStack[i].Programmer
			serverInitiated = taskStack[i].ServerInitiated
		}

		var runtimeVariables *types.RuntimeVariableSnapshot
		if includeVariables && frame.Program != nil {
			runtimeVariables = &types.RuntimeVariableSnapshot{
				Names:    frame.Program.VarNames,
				Values:   append([]types.Value(nil), frame.Locals...),
				Builtins: vm.frameBuiltins(i),
				Cleared:  vm.clearedVariables(frame),
			}
		}
		stack = append(stack, types.ActivationFrame{
			This:                    frame.This,
			ThisValue:               frame.ThisValue,
			Player:                  frame.Player,
			Programmer:              programmer,
			Caller:                  frame.Caller,
			Verb:                    frame.Verb,
			StoredVerb:              frame.StoredVerb,
			StoredVerbNames:         frame.StoredVerbNames,
			VerbLoc:                 frame.VerbLoc,
			Args:                    frame.retainedArgs(),
			LineNumber:              line,
			SourceLine:              vm.sourceLineForFrame(frame, line),
			ServerInitiated:         serverInitiated,
			IsEvalFrame:             frame.IsEvalFrame,
			RuntimeVariableSnapshot: runtimeVariables,
			BuiltinCaller:           frame.BuiltinCaller,
			BuiltinPC:               frame.BuiltinPC,
		})
	}

	return types.ExpandBuiltinFrames(stack)
}
