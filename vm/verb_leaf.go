package vm

import (
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// leafReturn evaluates a pure return expression directly from the call
// operands. Until RETURN, all work is private. A type or bounds error,
// unsupported instruction, or tick checkpoint starts the ordinary frame
// at PC zero with the original arguments and tick balance.
func (vm *VM) leafReturn(p *bytecode.Program, this types.Value, args []types.Value) (types.Value, bool) {
	// Bound speculative work on large verbs and splices. Larger inputs
	// keep ordinary dispatch and its normal checkpoint frequency.
	if len(p.Code) > 64 || len(args) > 4 {
		return types.None, false
	}
	for _, arg := range args {
		if arg.CouldHoldFinalizable() {
			return types.None, false
		}
	}
	var stack [4]types.Value
	sp, ticks := 0, vm.Ticks
	code := p.Code
	for ip := 0; ip < len(code); {
		op := bytecode.OpCode(code[ip])
		ip++
		kind := fastKinds[op]
		switch kind {
		case fkReturn:
			if ticks >= vm.TickLimit || ticks>>10 != vm.Ticks>>10 {
				return types.None, false
			}
			if op == bytecode.OP_RETURN_NONE && sp == 0 {
				vm.Ticks = ticks
				return types.NewInt(0), true
			}
			if op != bytecode.OP_RETURN || sp != 1 {
				return types.None, false
			}
			vm.Ticks = ticks
			return stack[0], true
		case fkAdd, fkSub, fkMul, fkDiv, fkMod, fkBitAnd, fkBitOr, fkBitXor, fkLt, fkGt, fkEq, fkNe, fkLe, fkGe:
			if sp < 2 || stack[sp-2].Type() != types.TYPE_INT || stack[sp-1].Type() != types.TYPE_INT {
				return types.None, false
			}
			v, ok := intBinary(kind, stack[sp-2].Int(), stack[sp-1].Int())
			if !ok {
				return types.None, false
			}
			sp--
			stack[sp-1] = types.NewInt(v)
			ticks++
		case fkJumpIfFalse:
			if sp == 0 {
				return types.None, false
			}
			sp--
			if !stack[sp].Truthy() {
				ip += wideOperand(code, ip)
			}
			ip += 4
			ticks++
		case fkJump:
			ip += 4 + wideOperand(code, ip)
		case fkImm, fkPush, fkGetVar:
			if sp == len(stack) {
				return types.None, false
			}
			switch kind {
			case fkImm:
				stack[sp] = types.NewInt(int64(bytecode.GetImmediateValue(op)))
			case fkPush:
				stack[sp] = p.Constants[code[ip]]
				ip++
			case fkGetVar:
				slot := int(code[ip]) + 1
				ip++
				switch slot {
				case p.BuiltinSlots.This:
					stack[sp] = this
				case p.BuiltinSlots.Args:
					if ip+1 >= len(code) || code[ip+1] != byte(bytecode.OP_INDEX) {
						return types.None, false
					}
					index := bytecode.GetImmediateValue(bytecode.OpCode(code[ip]))
					if index < 1 || index > len(args) {
						return types.None, false
					}
					stack[sp] = args[index-1]
					ip += 2
					ticks++
				default:
					return types.None, false
				}
			}
			sp++
		default:
			return types.None, false
		}
	}
	return types.None, false
}
