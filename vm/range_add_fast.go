package vm

import (
	"math"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// fastRangeAdd runs complete iterations of a scalar range sum using the
// existing bytecode. Stop before any instruction that can report exhaustion
// or sample/preempt, so the normal dispatcher still owns that instruction.
func (vm *VM) fastRangeAdd(frame *StackFrame, code []byte, ip int) bool {
	const iterationTicks = 3 // range check, addition, assignment
	ticks := min(vm.TickLimit-vm.Ticks-1, 1023-(vm.Ticks&1023))
	if ticks < iterationTicks || len(code)-ip < 26 {
		return false
	}
	next, end, visible := code[ip+1], code[ip+2], code[ip+10]
	if !validScalarRangePrelude(code, ip, next, end, visible) {
		return false
	}
	dst := code[ip+19]
	if dst == next || dst == end || dst == visible ||
		int(max(next, end, visible, dst)) >= len(frame.Locals) {
		return false
	}
	lower, upper := frame.Locals[next], frame.Locals[end]
	if lower.Type() != types.TYPE_INT || upper.Type() != types.TYPE_INT ||
		lower.Int() > upper.Int() || upper.Int() == math.MaxInt64 ||
		frame.Locals[visible].CouldHoldFinalizable() {
		return false
	}
	op := bytecode.OpCode(code[ip+20])
	sum := frame.Locals[dst]
	var rhs types.Value
	var useCursor bool
	add := ip + 21
	switch {
	case bytecode.IsImmediateInt(op):
		rhs = types.NewInt(int64(bytecode.GetImmediateValue(op)))
	case op == bytecode.OP_PUSH:
		index := int(code[ip+21])
		if index >= len(frame.Program.Constants) {
			return false
		}
		rhs = frame.Program.Constants[index]
		add++
	case op == bytecode.OP_GET_VAR:
		slot := code[ip+21]
		if slot == dst || slot == next || int(slot) >= len(frame.Locals) {
			return false
		}
		useCursor = slot == visible
		rhs = frame.Locals[slot]
		add++
	default:
		return false
	}
	back := add + 3
	if len(code)-back < 5 ||
		bytecode.OpCode(code[add]) != bytecode.OP_STRING_APPEND ||
		bytecode.OpCode(code[add+1]) != bytecode.OP_SET_VAR || code[add+2] != dst ||
		bytecode.OpCode(code[back]) != bytecode.OP_LOOP_WIDE ||
		wideOperand(code, back+1) != back+5-ip ||
		wideOperand(code, ip+3) != back+5-(ip+7) {
		return false
	}

	start, cursor, bound := lower.Int(), lower.Int(), upper.Int()
	count := ticks / iterationTicks
	switch {
	case sum.IsInt() && (useCursor || rhs.IsInt()):
		// The inclusive range can be wider than MaxInt64. Compare its
		// unsigned distance to the tick budget before adding one.
		if distance := uint64(bound) - uint64(start); distance < uint64(count) {
			count = int64(distance) + 1
		}
		sum = types.NewInt(sum.Int() + rangeAddDelta(start, count, rhs, useCursor))
		cursor += count
	case sum.Type() == types.TYPE_FLOAT && !useCursor && rhs.Type() == types.TYPE_FLOAT:
		total, addend := sum.Float(), rhs.Float()
		for ; count > 0 && cursor <= bound; count-- {
			next := total + addend
			if math.IsInf(next, 0) || math.IsNaN(next) {
				break
			}
			total = next
			cursor++
		}
		sum = types.NewFloat(total)
	default:
		return false
	}
	if cursor == start {
		return false
	}
	frame.Locals[dst] = sum
	frame.Locals[visible] = types.NewInt(cursor - 1)
	frame.Locals[next] = types.NewInt(cursor)
	vm.Ticks += (cursor - start) * iterationTicks
	return true
}

// Both executors stop before the next checkpoint, so count <= 1023.
// Only the triangular term needs exact arithmetic before division.
// Multiplication and addition wrap just like repeated MOO integer sums.
func rangeAddDelta(start, count int64, rhs types.Value, useCursor bool) int64 {
	if useCursor {
		return count*start + count*(count-1)/2
	}
	return count * rhs.Int()
}

func validScalarRangePrelude(code []byte, ip int, next, end, visible byte) bool {
	return bytecode.OpCode(code[ip+18]) == bytecode.OP_GET_VAR &&
		validRangeHeader(code, ip, next, end, visible)
}

func validRangeHeader(code []byte, ip int, next, end, visible byte) bool {
	return bytecode.OpCode(code[ip+7]) == bytecode.OP_GET_VAR && code[ip+8] == next &&
		bytecode.OpCode(code[ip+9]) == bytecode.OP_SET_LOCAL &&
		bytecode.OpCode(code[ip+11]) == bytecode.OP_FOR_RANGE_NEXT_WIDE &&
		code[ip+12] == next && code[ip+13] == end && wideOperand(code, ip+14) == 0 &&
		next != end && visible != next && visible != end
}

func scalarRangeNumericTarget(frame *StackFrame, code []byte, ip int) bool {
	if bytecode.OpCode(code[ip+18]) != bytecode.OP_GET_VAR || int(code[ip+19]) >= len(frame.Locals) {
		return false
	}
	target := frame.Locals[code[ip+19]]
	return target.IsInt() || target.Type() == types.TYPE_FLOAT
}
