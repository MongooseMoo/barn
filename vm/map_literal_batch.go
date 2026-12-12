package vm

import (
	"encoding/binary"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// tryBatchMapLiteral recognizes the compiler's tick-free literal sequence.
// Leave the frame and stack untouched unless all inserts are known to succeed.
// The ordinary instructions own errors, side effects, finalization and yields.
func (vm *VM) tryBatchMapLiteral(frame *StackFrame) bool {
	code := frame.Program.Code
	ip := frame.IP
	if len(code)-ip < 3 || code[ip] != 0 || bytecode.OpCode(code[ip+1]) != bytecode.OP_SET_LOCAL {
		return false
	}
	slot := code[ip+2]
	if int(slot) >= len(frame.Locals) || frame.Locals[slot].MayHoldFinalizable() {
		return false
	}
	ip += 3
	limit := vm.Builtins.MapValueLimitForTask(vm.Context)
	// Counting every pair, even an overwritten one, bounds every prefix.
	remaining := limit - types.ValueBytes(types.NewEmptyMap())
	var small [16][2]types.Value
	pairs := small[:0]
	for {
		if len(code)-ip >= 3 && bytecode.OpCode(code[ip]) == bytecode.OP_GET_VAR &&
			code[ip+1] == slot && bytecode.OpCode(code[ip+2]) == bytecode.OP_CHECK_MAP_LIMIT {
			if len(pairs) == 0 {
				return false
			}
			result := types.NewMap(pairs)
			frame.setLocal(int(slot), result)
			frame.IP = ip + 3
			vm.Push(result)
			return true
		}
		if len(pairs) == 255 {
			return false
		}
		value, next := mapLiteralOperand(frame, ip, slot)
		if next == ip || value.CouldHoldFinalizable() {
			return false
		}
		key, end := mapLiteralOperand(frame, next, slot)
		if end == next || !types.IsValidMapKey(key) || key.CouldHoldFinalizable() ||
			len(code)-end < 4 || bytecode.OpCode(code[end]) != bytecode.OP_TICKS ||
			code[end+1] != 0 || bytecode.OpCode(code[end+2]) != bytecode.OP_INDEX_SET || code[end+3] != slot {
			return false
		}
		if limit > 0 {
			remaining -= types.MapEntryOverhead
			keyBytes, valueBytes := types.ValueBytes(key), types.ValueBytes(value)
			if keyBytes > remaining || valueBytes > remaining-keyBytes {
				return false
			}
			remaining -= keyBytes + valueBytes
		}
		pairs = append(pairs, [2]types.Value{key, value})
		ip = end + 4
	}
}

// mapLiteralOperand reads one tick-free operand without advancing the frame.
// A read from the accumulator would observe intermediate state, so it falls back.
func mapLiteralOperand(frame *StackFrame, ip int, slot byte) (types.Value, int) {
	code := frame.Program.Code
	if ip >= len(code) {
		return types.None, ip
	}
	op := bytecode.OpCode(code[ip])
	if bytecode.IsImmediateInt(op) {
		return types.NewInt(int64(bytecode.GetImmediateValue(op))), ip + 1
	}
	switch op {
	case bytecode.OP_GET_VAR:
		if len(code)-ip >= 2 && code[ip+1] != slot && int(code[ip+1]) < len(frame.Locals) {
			value := frame.Locals[code[ip+1]]
			if !value.IsUnbound() {
				return value, ip + 2
			}
		}
	case bytecode.OP_PUSH:
		if len(code)-ip >= 2 && int(code[ip+1]) < len(frame.Program.Constants) {
			return frame.Program.Constants[code[ip+1]], ip + 2
		}
	case bytecode.OP_PUSH_WIDE:
		if len(code)-ip >= 3 {
			index := int(binary.BigEndian.Uint16(code[ip+1:]))
			if index < len(frame.Program.Constants) {
				return frame.Program.Constants[index], ip + 3
			}
		}
	case bytecode.OP_PUSH_INT:
		if len(code)-ip >= 9 {
			return types.NewInt(int64(binary.BigEndian.Uint64(code[ip+1:]))), ip + 9
		}
	}
	return types.None, ip
}
