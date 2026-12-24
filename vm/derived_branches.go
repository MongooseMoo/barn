package vm

import (
	"encoding/binary"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// With forward branches each stack depth must denote the same register at a
// join. Stack registers grow down, locals and literals grow up. A skipped
// assignment leaves its local register untouched. Calls and edits stay in the
// interpreter because this path can roll back only local computations.
func (l *registerLoop) deriveBranches(f *StackFrame, start, stop int) bool {
	p := f.Program
	code := p.Code
	l.inputs, l.stores, l.ops = l.inputs[:0], l.stores[:0], l.ops[:0]
	l.calls, l.verbs, l.edit = l.calls[:0], l.verbs[:0], registerOp{}
	var bindings [256]byte
	var written [256]bool
	var depths [257]int // depth plus one, zero for no incoming edge
	var positions [257]int
	for i := range positions {
		positions[i] = -1
	}
	var jumps []int
	next, sp, maxDepth := 1, 0, 0
	ticks := int64(1)
	for at := start; at < stop; {
		if d := depths[at-start]; d != 0 {
			if sp >= 0 && sp != d-1 {
				return false
			}
			sp = d - 1
		}
		if sp < 0 {
			return false
		}
		positions[at-start] = len(l.ops)
		op := bytecode.OpCode(code[at])
		at++
		if bytecode.TickKind(op) == bytecode.TickDynamic {
			return false
		}
		ticks += bytecode.StaticTicks(bytecode.TickKind(op))
		top := byte(registerCount - sp)
		var ins registerOp
		switch op {
		case bytecode.OP_GET_VAR, bytecode.OP_SET_VAR:
			if at >= stop {
				return false
			}
			slot := code[at]
			at++
			if slot == l.next || slot == l.end || int(slot) >= p.NumLocals {
				return false
			}
			if slot != l.visible && bindings[slot] == 0 {
				bindings[slot] = byte(next)
				l.inputs = append(l.inputs, registerInput{slot: int(slot), reg: byte(next)})
				next++
			}
			r := bindings[slot]
			if op == bytecode.OP_GET_VAR {
				ins = registerOp{regMove, r, 0, top - 1}
				sp++
			} else {
				if sp < 1 || r == 0 {
					return false
				}
				if !written[slot] {
					l.stores = append(l.stores, registerStore{slot: slot, reg: r})
					written[slot] = true
				}
				ins = registerOp{fkSetVar, top, 0, r}
				sp--
			}
		case bytecode.OP_AND_WIDE, bytecode.OP_OR_WIDE, bytecode.OP_JUMP_IF_FALSE_WIDE, bytecode.OP_JUMP_WIDE:
			if at+4 > stop {
				return false
			}
			delta := wideOperand(code, at)
			at += 4
			if delta < 0 || delta > stop-at {
				return false
			}
			target := at + delta - start
			kind := byte(regJump)
			depth := sp
			if op == bytecode.OP_JUMP_WIDE {
				sp = -1
			} else {
				if sp < 1 {
					return false
				}
				sp--
				kind = regJumpFalse
				if op == bytecode.OP_OR_WIDE {
					kind = regJumpTrue
				}
				if op == bytecode.OP_JUMP_IF_FALSE_WIDE {
					depth--
				}
			}
			if depths[target] != 0 && depths[target] != depth+1 {
				return false
			}
			depths[target] = depth + 1
			jumps = append(jumps, len(l.ops))
			ins = registerOp{kind, top, 0, byte(target)}
		case bytecode.OP_NOT:
			if sp < 1 {
				return false
			}
			ins = registerOp{fkNot, top, 0, top}
		default:
			switch kind := fastKinds[op]; kind {
			case fkAdd, fkSub, fkMul, fkDiv, fkMod, fkBitAnd, fkBitOr, fkBitXor, fkLt, fkGt, fkEq, fkNe, fkLe, fkGe:
				if sp < 2 {
					return false
				}
				ins = registerOp{kind, top + 1, top, top + 1}
				sp--
			default:
				var v types.Value
				switch {
				case bytecode.IsImmediateInt(op):
					v = types.NewInt(int64(bytecode.GetImmediateValue(op)))
				case op == bytecode.OP_PUSH && at < stop && int(code[at]) < len(p.Constants):
					v = p.Constants[code[at]]
					at++
				case op == bytecode.OP_PUSH_INT && at+8 <= stop:
					v = types.NewInt(int64(binary.BigEndian.Uint64(code[at:])))
					at += 8
				default:
					return false
				}
				l.inputs = append(l.inputs, registerInput{slot: -1, value: v, reg: byte(next)})
				ins = registerOp{regMove, byte(next), 0, top - 1}
				next++
				sp++
			}
		}
		// A later literal must survive even the deepest earlier expression
		// on every trip around the loop.
		maxDepth = max(maxDepth, sp)
		if next+maxDepth > registerCount {
			return false
		}
		l.ops = append(l.ops, ins)
	}
	if sp != 0 || depths[stop-start] > 1 || len(jumps) == 0 {
		return false
	}
	positions[stop-start] = len(l.ops)
	for _, i := range jumps {
		dst := positions[l.ops[i].dst]
		if dst <= i {
			return false
		}
		l.ops[i].dst = byte(dst)
	}
	l.branches, l.ticks = true, ticks
	return true
}

// Reserve the longest path before starting, but charge only executed ops.
// Locals are committed per complete iteration so a declined iteration can
// resume at the original range check even after writing scratch registers.
func (l *registerLoop) runBranches(vm *VM, f *StackFrame, regs *[registerCount]types.Value, first, last, budget int64) {
	for cursor := first; cursor <= last && budget >= l.ticks; cursor++ {
		regs[0] = types.NewInt(cursor)
		used := int64(1)
		for i := 0; i < len(l.ops); {
			op := l.ops[i]
			i++
			switch op.kind {
			case regMove:
				if regs[op.a].IsUnbound() {
					return
				}
				regs[op.dst] = regs[op.a]
				continue
			case regJump:
				i = int(op.dst)
				continue
			case regJumpFalse, regJumpTrue:
				if regs[op.a].Truthy() == (op.kind == regJumpTrue) {
					i = int(op.dst)
				}
			case fkSetVar:
				regs[op.dst] = regs[op.a]
			case fkNot:
				regs[op.dst] = types.NewInt(boolInt(!regs[op.a].Truthy()))
			default:
				a, b := regs[op.a], regs[op.b]
				var r int64
				var ok bool
				if a.IsInt() && b.IsInt() {
					r, ok = intBinary(op.kind, a.Int(), b.Int())
				} else {
					r, ok = vm.registerCompare(op.kind, a, b)
				}
				if !ok {
					return
				}
				regs[op.dst] = types.NewInt(r)
			}
			used++
		}
		for _, st := range l.stores {
			f.setLocal(int(st.slot), regs[st.reg])
		}
		f.Locals[l.next], f.Locals[l.visible] = types.NewInt(cursor+1), regs[0]
		vm.Ticks += used
		budget -= used
	}
}
