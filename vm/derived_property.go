package vm

import (
	"encoding/binary"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

type registerProperty struct {
	name                  string
	receiver, read, value byte
	builtin, write        bool
}

func (p *registerProperty) slot(program *bytecode.Program, op bytecode.OpCode, at *int) bool {
	index := int(program.Code[*at])
	if op == bytecode.OP_GET_PROP || op == bytecode.OP_SET_PROP {
		if index == 255 {
			return false
		}
		*at++
	} else {
		index = int(binary.BigEndian.Uint16(program.Code[*at:]))
		*at += 2
	}
	if index >= len(program.Constants) || program.Constants[index].Type() != types.TYPE_STR {
		return false
	}
	name := program.Constants[index].Str()
	if name == "" || p.name != "" && name != p.name {
		return false
	}
	p.name = name
	p.builtin = program.IsBuiltinPropertyConstant(index)
	return !p.builtin || program.BuiltinPropertyConstantKey(index) == "name"
}

// Only copies may surround the access. Inputs are never assigned, and the
// cursor may supply the replacement but never the receiver or a subscript.
// An indexed write must rebuild the exact path it descended, inside out,
// with no copy of an intermediate list escaping into another local.
func (l *registerLoop) independentProperty() bool {
	if len(l.calls) != 0 || len(l.verbs) != 0 || l.edit.kind != 0 {
		return false
	}
	var fixed [registerCount]bool
	for _, in := range l.inputs {
		for _, st := range l.stores {
			if in.slot == int(st.slot) {
				return false
			}
		}
		fixed[in.reg] = true
	}
	p := l.property
	var path [registerCount]registerOp
	depth := 0
	var pending, base, child byte
	for _, op := range l.ops {
		switch op.kind {
		case regMove:
			fixed[op.dst] = fixed[op.a]
			if pending != 0 && op.a == pending {
				base, pending = op.dst, 0
			} else if !fixed[op.a] && op.a != 0 {
				return false
			}
		case regPropertyRead:
			pending = op.dst
		case regListRef:
			if base == 0 || op.a != base || !fixed[op.b] || child != 0 {
				return false
			}
			path[depth] = op
			depth++
			base, pending = 0, op.dst
		case regListPut:
			if base == 0 || op.dst != base || !fixed[op.b] {
				return false
			}
			if child == 0 {
				if !fixed[op.a] && op.a != 0 {
					return false
				}
			} else {
				if depth == 0 || op.a != child || op.b != path[depth-1].b {
					return false
				}
				depth--
			}
			child, base = base, 0
			if depth > 0 {
				base = path[depth-1].a
			}
		default:
			return false
		}
	}
	if !fixed[p.receiver] || depth != 0 || pending != 0 {
		return false
	}
	if p.read != 0 && p.write {
		return child != 0 && child == p.value
	}
	return child == 0
}

// Between checkpoints only the last assignment survives. Lists keep the
// same length and all cursor values have the same byte size, so the same
// bounds and quota checks apply on every trip. Keep scratch values private
// until the real setter succeeds. A decline leaves the range check in charge.
func (l *registerLoop) runProperty(vm *VM, f *StackFrame, regs *[registerCount]types.Value, first, count int64) {
	if vm.Store == nil || vm.Context == nil || !vm.Context.StoreTxn.CanBatchProperty() {
		return
	}
	tx, p := vm.Context.StoreTxn, l.property
	last := first + count - 1
	regs[0] = types.NewInt(last)
	for _, op := range l.ops {
		a, b := regs[op.a], regs[op.b]
		switch op.kind {
		case regMove:
			regs[op.dst] = a
		case regPropertyRead:
			obj := regs[p.receiver]
			if obj.Type() != types.TYPE_OBJ {
				return
			}
			view, ok := tx.RepeatedProperty(obj.ID(), p.name, first, last)
			if !ok || view.Value.MayHoldFinalizable() || vm.checkPropertyReadPerm(view) != nil {
				return
			}
			regs[op.dst] = view.Value
		case regListRef:
			if a.Type() != types.TYPE_LIST || !b.IsInt() || b.Int() < 1 || b.Int() > int64(a.Len()) {
				return
			}
			regs[op.dst] = a.Get(int(b.Int()))
		case regListPut:
			base := regs[op.dst]
			if base.Type() != types.TYPE_LIST {
				return
			}
			v, ec := setAtIndex(vm.Builtins, vm.Context, base, b, a)
			if ec != types.E_NONE {
				return
			}
			regs[op.dst] = v
		}
	}
	if p.write {
		obj, value := regs[p.receiver], regs[p.value]
		if obj.Type() != types.TYPE_OBJ {
			return
		}
		if p.builtin {
			if tx.ObjectExists(obj.ID()) != types.E_NONE {
				return
			}
			if ok, ec := setBuiltinProperty(vm.Builtins, tx, obj.ID(), p.name, value, vm.Context); !ok || ec != types.E_NONE {
				return
			}
		} else {
			if p.read == 0 {
				view, ok := tx.RepeatedProperty(obj.ID(), p.name, first, last)
				if !ok || view.Value.MayHoldFinalizable() {
					return
				}
			}
			if _, outcome, _, _ := tx.WriteLocalProperty(obj.ID(), p.name, value, vm.checkPropertyWritePerm); outcome != dbstore.LocalWriteDone {
				return
			}
		}
	}
	for _, st := range l.stores {
		f.setLocal(int(st.slot), regs[st.src])
	}
	f.Locals[l.next], f.Locals[l.visible] = types.NewInt(last+1), regs[0]
	vm.Ticks += count * l.ticks
}
