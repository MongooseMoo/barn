package vm

import (
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

func (vm *VM) acceptsDirectPass(p *bytecode.Program) bool {
	registry := vm.Builtins.Registry()
	_, enabled := registry.GetID("pass")
	return enabled && registry.Compiler().Accepts(p)
}

// A registerVerb is a proof obligation, not a cached dispatch decision.
// The interpreter already made the call on the first trip through the loop.
// Check the receiver and transaction again before each batch, including
// after a checkpoint or a call that edited a verb.
type registerVerb struct {
	site                 *verbCallSite
	program              *bytecode.Program
	name                 string
	id, definer          types.ObjID
	receiver             byte
	depth                int
	parent, pass, length bool
}

func (l *registerLoop) admitVerbs(vm *VM, f *StackFrame, regs *[registerCount]types.Value) bool {
	if vm.Store == nil || vm.Context == nil || trace.IsEnabled() || f.commandSource == nil ||
		f.ThisValue.CouldHoldFinalizable() || vm.Context.ThisValue.CouldHoldFinalizable() {
		return false
	}
	if slot := f.Program.BuiltinSlots.Player; slot != 0 {
		if v := f.Locals[slot-1]; v.Type() == types.TYPE_OBJ && v.Obj() != f.Player {
			return false
		}
	}
	// Only bounded scalars can reach argument positions. Four such
	// values are below even the minimum argument-list quota. There are no
	// collections, finalization roots or captured references to release.
	if l.edit.kind != 0 && !f.Locals[l.edit.dst].IsInt() {
		return false
	}
	for _, in := range l.inputs {
		switch regs[in.reg].Type() {
		case types.TYPE_INT, types.TYPE_OBJ:
		case types.TYPE_STR:
			if regs[in.reg].Len() > 64 {
				return false
			}
		default:
			return false
		}
	}
	for _, v := range l.verbs {
		if vm.MaxStackDepth > 0 && len(vm.Frames)+v.depth > vm.MaxStackDepth ||
			v.pass && vm.Builtins.IsProtectedBuiltinForTask(vm.Context, "pass") ||
			v.length && vm.Builtins.IsProtectedBuiltinForTask(vm.Context, "length") {
			return false
		}
		r := regs[v.receiver]
		if r.Type() != types.TYPE_OBJ || r.ID() != v.id {
			return false
		}
		p, def := vm.markedProgram(v.site, v.id, v.name, v.parent)
		if p != v.program || def != v.definer {
			return false
		}
	}
	return true
}

type verbInliner struct {
	loop  *registerLoop
	vm    *VM
	frame *StackFrame
	next  byte
	ticks int64
}

func (l *registerLoop) constant(reg byte) types.Value {
	for _, src := range l.inputs {
		if src.reg == reg && src.slot < 0 {
			return src.value
		}
	}
	return types.None
}

func (in *verbInliner) literal(v types.Value) byte {
	r := in.next
	in.next++
	in.loop.inputs = append(in.loop.inputs, registerInput{slot: -1, reg: r, value: v})
	return r
}

// Translate just the side-effect-free instructions. Parameters and local
// assignments are register aliases, including in a forwarding verb. No
// activation exists until an iteration declines and runs as bytecode.
func (in *verbInliner) call(site *verbCallSite, receiver byte, name string, args []byte, parent types.ObjID, depth int) (byte, bool) {
	l := in.loop
	if len(l.verbs) >= 8 || name == "" {
		return 0, false
	}
	obj := l.constant(receiver)
	for _, src := range l.inputs {
		if src.reg == receiver && src.slot >= 0 {
			obj = in.frame.Locals[src.slot]
		}
	}
	if obj.Type() != types.TYPE_OBJ || obj.ID() < 0 {
		return 0, false
	}
	// Keep pass on a directly defined verb. A different definer would
	// require another lookup key and a different parents observation.
	if parent != types.ObjNothing && parent != obj.ID() {
		return 0, false
	}
	p, def := in.vm.markedProgram(site, obj.ID(), name, parent != types.ObjNothing)
	if p == nil || len(p.Code) > 128 || p.NumLocals > registerCount {
		return 0, false
	}
	index := len(l.verbs)
	l.verbs = append(l.verbs, registerVerb{site: site, program: p, name: name, id: obj.ID(), definer: def,
		receiver: receiver, depth: depth, parent: parent != types.ObjNothing})
	var slots, stack [registerCount]byte
	// Slots hold register plus one. Zero is an unbound local.
	if s := p.BuiltinSlots.This; s != 0 {
		slots[s-1] = receiver + 1
	}
	code := p.Code
	sp := 0
	rangePC := -1
	for ip := 0; ip < len(code) && in.next < registerCount && sp < len(stack); {
		op := bytecode.OpCode(code[ip])
		in.ticks += bytecode.InstructionTicks(op, code, ip)
		ip++
		switch op {
		case bytecode.OP_RETURN:
			return stack[0], sp == 1
		case bytecode.OP_RETURN_NONE:
			return in.literal(types.NewInt(0)), sp == 0
		case bytecode.OP_GET_VAR:
			s := code[ip]
			ip++
			if int(s)+1 == p.BuiltinSlots.Args {
				switch {
				case ip+1 < len(code) && code[ip+1] == byte(bytecode.OP_INDEX) && bytecode.IsImmediateInt(bytecode.OpCode(code[ip])):
					n := bytecode.GetImmediateValue(bytecode.OpCode(code[ip]))
					if n < 1 || n > len(args) {
						return 0, false
					}
					stack[sp] = args[n-1]
					in.ticks++
					ip += 2
				case ip+2 < len(code) && code[ip] == byte(bytecode.OP_CALL_BUILTIN) && code[ip+2] == 1 &&
					l.registry.NameByID(int(code[ip+1])) == "length" && in.vm.Builtins.HasUnaryValue(code[ip+1]) && l.registry.Compiler().Accepts(p):
					l.verbs[index].length = true
					stack[sp] = in.literal(types.NewInt(int64(len(args))))
					in.ticks += bytecode.InstructionTicks(bytecode.OP_CALL_BUILTIN, code, ip)
					ip += 3
				default:
					return 0, false
				}
			} else {
				if s >= registerCount || slots[s] == 0 {
					return 0, false
				}
				stack[sp] = slots[s] - 1
			}
			sp++
		case bytecode.OP_SET_VAR, bytecode.OP_SET_LOCAL:
			s := code[ip]
			ip++
			if sp == 0 || s >= registerCount || int(s)+1 == p.BuiltinSlots.Args || int(s)+1 == p.BuiltinSlots.Player {
				return 0, false
			}
			sp--
			slots[s] = stack[sp] + 1
		case bytecode.OP_POP:
			if sp == 0 {
				return 0, false
			}
			sp--
		case bytecode.OP_CALL_VERB, bytecode.OP_PASS:
			callee, base, target := name, types.ObjNothing, receiver
			if op == bytecode.OP_PASS {
				if !in.vm.acceptsDirectPass(p) || def < 0 {
					return 0, false
				}
				l.verbs[index].pass = true
				base = def
			} else {
				if code[ip] == 255 || int(code[ip]) >= len(p.Constants) || p.Constants[code[ip]].Type() != types.TYPE_STR {
					return 0, false
				}
				callee = p.Constants[code[ip]].Str()
				ip++
			}
			n := int(code[ip])
			if n > registerCallArgs || sp < n {
				return 0, false
			}
			sp -= n
			params := stack[sp : sp+n]
			if op == bytecode.OP_CALL_VERB {
				if sp == 0 {
					return 0, false
				}
				sp--
				target = stack[sp]
			}
			r, ok := in.call(callSiteAt(p, ip), target, callee, params, base, depth+1)
			if !ok {
				return 0, false
			}
			stack[sp] = r
			sp++
			ip++
		case bytecode.OP_JUMP_IF_FALSE_WIDE:
			if sp == 0 {
				return 0, false
			}
			sp--
			l.ops = append(l.ops, registerOp{kind: regRequireFalse, a: stack[sp]})
			ip += 4 + wideOperand(code, ip)
		case bytecode.OP_FOR_RANGE_CHECK_WIDE:
			// A small literal range can be expanded in the same register
			// budget. Charge the last, unsuccessful test as well.
			pc := ip - 1
			if rangePC != -1 || pc+18 > len(code) {
				return 0, false
			}
			a, b, dst := code[ip], code[ip+1], code[pc+10]
			if max(a, b, dst) >= registerCount || !validRangeHeader(code, pc, a, b, dst) {
				return 0, false
			}
			start, end := l.constant(slots[a]-1), l.constant(slots[b]-1)
			if !start.IsInt() || !end.IsInt() || start.Int() > end.Int() || uint64(end.Int())-uint64(start.Int()) >= registerCount {
				return 0, false
			}
			rangePC = pc
			slots[dst] = slots[a]
			ip = pc + 18
		case bytecode.OP_LOOP_WIDE:
			if rangePC < 0 || ip+4-wideOperand(code, ip) != rangePC || rangePC+7+wideOperand(code, rangePC+3) != ip+4 {
				return 0, false
			}
			a, b, dst := code[rangePC+1], code[rangePC+2], code[rangePC+10]
			cur, end := l.constant(slots[a]-1), l.constant(slots[b]-1)
			if !cur.IsInt() || !end.IsInt() {
				return 0, false
			}
			in.ticks++
			if cur.Int() >= end.Int() {
				ip += 4
				rangePC = -1
			} else {
				slots[a] = in.literal(types.NewInt(cur.Int()+1)) + 1
				slots[dst] = slots[a]
				ip = rangePC + 18
			}
		case bytecode.OP_ADD, bytecode.OP_STRING_APPEND, bytecode.OP_SUB, bytecode.OP_MUL, bytecode.OP_DIV, bytecode.OP_MOD,
			bytecode.OP_BITAND, bytecode.OP_BITOR, bytecode.OP_BITXOR,
			bytecode.OP_LT, bytecode.OP_GT, bytecode.OP_EQ, bytecode.OP_NE, bytecode.OP_LE, bytecode.OP_GE:
			if sp < 2 {
				return 0, false
			}
			kind := fastKinds[op]
			if op == bytecode.OP_STRING_APPEND {
				kind = fkAdd
			}
			l.ops = append(l.ops, registerOp{kind, stack[sp-2], stack[sp-1], in.next})
			sp--
			stack[sp-1] = in.next
			in.next++
		default:
			switch {
			case bytecode.IsImmediateInt(op):
				stack[sp] = in.literal(types.NewInt(int64(bytecode.GetImmediateValue(op))))
			case op == bytecode.OP_PUSH && int(code[ip]) < len(p.Constants):
				stack[sp] = in.literal(p.Constants[code[ip]])
				ip++
			default:
				return 0, false
			}
			sp++
		}
	}
	return 0, false
}
