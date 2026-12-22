package vm

import (
	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

// A warmed call with no observable frame can skip the full VerbView.
// Reassigned player can add a wizard read, so use normal dispatch there.
func (vm *VM) tryMarkedLeaf(site *verbCallSite, obj types.Value, name string, args []types.Value) bool {
	f := vm.CurrentFrame()
	if vm.Store == nil || vm.Context == nil || f.commandSource == nil || f.Program.BuiltinSlots.Player != 0 ||
		vm.Context.ThisValue.CouldHoldFinalizable() || f.ThisValue.CouldHoldFinalizable() ||
		vm.checkFrameLimit() != nil || trace.IsEnabled() {
		return false
	}
	// This call is committed. Observe existence even when two receivers
	// alternate at the same instruction. Nested speculative lookups below
	// must instead use only marks the transaction already holds.
	if tx := vm.Context.StoreTxn; tx == nil || !tx.Valid(obj.ID()) {
		return false
	}
	p, def := vm.markedProgram(site, obj.ID(), name, false)
	if p == nil {
		return false
	}
	v, ok := vm.leafReturn(p, obj, args, def, name)
	if ok {
		vm.Push(v)
	}
	return ok
}

// leafReturn evaluates a pure return expression directly from the call
// operands. Until RETURN, all work is private. A type or bounds error,
// unsupported instruction, or tick checkpoint starts the ordinary frame
// at PC zero with the original arguments and tick balance.
func (vm *VM) leafReturn(p *bytecode.Program, this types.Value, args []types.Value, def types.ObjID, name string) (types.Value, bool) {
	ticks := vm.Ticks
	v, ok := vm.returnExpression(p, this, args, def, name, 1, &ticks)
	if ok {
		vm.Ticks = ticks
	}
	return v, ok
}

func (vm *VM) returnExpression(p *bytecode.Program, this types.Value, args []types.Value, def types.ObjID, name string, depth int, balance *int64) (types.Value, bool) {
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
	var local types.Value
	var assigned int
	sp, ticks := 0, *balance
	forwarded := false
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
				*balance = ticks
				return types.NewInt(0), true
			}
			if op != bytecode.OP_RETURN || sp != 1 {
				return types.None, false
			}
			*balance = ticks
			return stack[0], true
		case fkCallVerb, fkNone:
			// One child per expression bounds work even for recursive
			// calls. Only a previously observed dispatch can be repeated.
			if forwarded || depth >= 4 || this.Type() != types.TYPE_OBJ || this.ID() < 0 ||
				vm.MaxStackDepth > 0 && len(vm.Frames)+depth >= vm.MaxStackDepth || trace.IsEnabled() {
				return types.None, false
			}
			forwarded = true
			callee := name
			switch op {
			case bytecode.OP_CALL_VERB:
				if code[ip] == 255 || int(code[ip]) >= len(p.Constants) || p.Constants[code[ip]].Type() != types.TYPE_STR {
					return types.None, false
				}
				callee = p.Constants[code[ip]].Str()
				ip++
			case bytecode.OP_PASS:
				if def != this.ID() || name == "" || !vm.acceptsDirectPass(p) || vm.Builtins.IsProtectedBuiltinForTask(vm.Context, "pass") {
					return types.None, false
				}
			default:
				return types.None, false
			}
			n := int(code[ip])
			if n > sp {
				return types.None, false
			}
			sp -= n
			params := stack[sp : sp+n]
			if n >= 2 && (params[0].IsNone() || types.ListBytes(params) >= builtins.MinListValueBytesLimit) {
				return types.None, false
			}
			if op == bytecode.OP_CALL_VERB {
				if sp == 0 || stack[sp-1] != this {
					return types.None, false
				}
				sp--
			}
			if sp == len(stack) {
				return types.None, false
			}
			target, owner := vm.markedProgram(callSiteAt(p, ip), this.ID(), callee, op == bytecode.OP_PASS)
			if target == nil {
				return types.None, false
			}
			start := ip - 1
			if op == bytecode.OP_CALL_VERB {
				start--
			}
			ticks += bytecode.DynamicTicks(op, code, start)
			value, ok := vm.returnExpression(target, this, params, owner, callee, depth+1, &ticks)
			if !ok {
				return types.None, false
			}
			stack[sp] = value
			sp++
			ip++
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
		case fkSetVar:
			if sp == 0 || assigned != 0 {
				return types.None, false
			}
			assigned = int(code[ip]) + 1
			if assigned == p.BuiltinSlots.This || assigned == p.BuiltinSlots.Args || assigned == p.BuiltinSlots.Player {
				return types.None, false
			}
			ip++
			sp--
			local = stack[sp]
			ticks++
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
				case assigned:
					stack[sp] = local
				case p.BuiltinSlots.This:
					stack[sp] = this
				case p.BuiltinSlots.Args:
					if ip+1 >= len(code) || !bytecode.IsImmediateInt(bytecode.OpCode(code[ip])) || code[ip+1] != byte(bytecode.OP_INDEX) {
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
