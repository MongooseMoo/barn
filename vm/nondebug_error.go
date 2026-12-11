package vm

import (
	"encoding/binary"
	"slices"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

func nonDebugErrorValue(err error) types.Value {
	if exception, ok := asVMException(err); ok {
		return raisedCode(exception.Code, exception.Value)
	}
	if mooErr, ok := err.(MooError); ok {
		return types.NewErr(mooErr.Code)
	}
	code := errorCode(err)
	if code == types.E_NONE {
		code = types.E_EXEC
	}
	return types.NewErr(code)
}

// recoverNonDebugInstruction delivers the error where the successful operation
// would leave its result. Some stores have already kept a separate RHS on the
// stack, while collection updates write their intermediate result into a local.
func (vm *VM) recoverNonDebugInstruction(frame *StackFrame, code []byte, ip int, err error) {
	value := nonDebugErrorValue(err)
	if bytecode.OpCode(code[ip]) == bytecode.OP_TICKS {
		ip += 2
	}
	wide := bytecode.OpCode(code[ip]) == bytecode.OP_WIDE_LOCALS
	if wide {
		ip++
	}
	switch bytecode.OpCode(code[ip]) {
	case bytecode.OP_INDEX_SET, bytecode.OP_RANGE_SET:
		slot := int(code[ip+1])
		if wide {
			slot = int(binary.BigEndian.Uint16(code[ip+1:]))
		}
		vm.releaseLocal(frame.Locals[slot])
		frame.setLocal(slot, value)
	case bytecode.OP_SET_PROP, bytecode.OP_SET_PROP_DYNAMIC, bytecode.OP_SET_PROP_WIDE:
		if _, plain := slices.BinarySearch(frame.Program.PropertyAssignmentResults, ip); plain {
			vm.replaceNonDebugOperand(frame, value)
		}
	case bytecode.OP_SET_PROP_KEYED:
		// Indexed property writeback discards its result and keeps the RHS.
	case bytecode.OP_SCATTER, bytecode.OP_CHECK_MAP_LIMIT:
		vm.replaceNonDebugOperand(frame, value)
	default:
		vm.Push(value)
	}
}

func (vm *VM) replaceNonDebugOperand(frame *StackFrame, value types.Value) {
	if vm.SP > frame.BasePointer {
		vm.releaseLocal(vm.Stack[vm.SP-1])
		vm.Stack[vm.SP-1] = value
	}
}
