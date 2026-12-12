package vm

import (
	"encoding/binary"
	"math"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// fastRangeIndex runs a completed chunk of reads from an immutable scalar
// list. Once every index is in bounds, only the final assignment survives.
func (vm *VM) fastRangeIndex(frame *StackFrame, code []byte, ip int) bool {
	const iterationTicks = 5 // range check, modulo, addition, index, assignment
	ticks := min(vm.TickLimit-vm.Ticks-1, 1023-(vm.Ticks&1023))
	if ticks < iterationTicks || len(code)-ip < 34 {
		return false
	}
	next, end, visible := code[ip+1], code[ip+2], code[ip+10]
	if !validScalarRangePrelude(code, ip, next, end, visible) ||
		bytecode.OpCode(code[ip+21]) != bytecode.OP_GET_VAR || code[ip+22] != visible {
		return false
	}
	offsetOp := bytecode.OpCode(code[ip+20])
	if !bytecode.IsImmediateInt(offsetOp) {
		return false
	}
	offset := int64(bytecode.GetImmediateValue(offsetOp))
	divisorOp := bytecode.OpCode(code[ip+23])
	mod := ip + 24
	var divisor int64
	switch {
	case bytecode.IsImmediateInt(divisorOp):
		divisor = int64(bytecode.GetImmediateValue(divisorOp))
	case divisorOp == bytecode.OP_PUSH:
		index := int(code[ip+24])
		if index >= len(frame.Program.Constants) || frame.Program.Constants[index].Type() != types.TYPE_INT {
			return false
		}
		divisor = frame.Program.Constants[index].Int()
		mod++
	case divisorOp == bytecode.OP_PUSH_INT:
		divisor = int64(binary.BigEndian.Uint64(code[ip+24 : ip+32]))
		mod += 8
	default:
		return false
	}
	back := mod + 5
	if len(code)-back < 5 ||
		bytecode.OpCode(code[mod]) != bytecode.OP_MOD ||
		bytecode.OpCode(code[mod+1]) != bytecode.OP_ADD ||
		bytecode.OpCode(code[mod+2]) != bytecode.OP_INDEX ||
		bytecode.OpCode(code[mod+3]) != bytecode.OP_SET_VAR ||
		bytecode.OpCode(code[back]) != bytecode.OP_LOOP_WIDE ||
		wideOperand(code, back+1) != back+5-ip ||
		wideOperand(code, ip+3) != back+5-(ip+7) {
		return false
	}
	collection, dst := code[ip+19], code[mod+4]
	if dst == collection || dst == next || dst == end || dst == visible ||
		collection == next || collection == visible ||
		int(max(next, end, visible, dst, collection)) >= len(frame.Locals) {
		return false
	}
	lower, upper, list := frame.Locals[next], frame.Locals[end], frame.Locals[collection]
	if lower.Type() != types.TYPE_INT || upper.Type() != types.TYPE_INT ||
		lower.Int() > upper.Int() || upper.Int() == math.MaxInt64 ||
		list.Type() != types.TYPE_LIST || list.MayHoldFinalizable() ||
		frame.Locals[visible].CouldHoldFinalizable() || frame.Locals[dst].CouldHoldFinalizable() {
		return false
	}
	if offset < 1 || divisor < 1 || divisor > int64(list.Len())-offset+1 {
		return false
	}

	count := int64(min(uint64(ticks/iterationTicks), uint64(upper.Int())-uint64(lower.Int())+1))
	last := lower.Int() + count - 1
	remainder := last % divisor
	if remainder < 0 {
		remainder += divisor
	}
	frame.setLocal(int(dst), list.Get(int(offset+remainder)))
	frame.Locals[visible] = types.NewInt(last)
	frame.Locals[next] = types.NewInt(last + 1)
	vm.Ticks += count * iterationTicks
	return true
}
