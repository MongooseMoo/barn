package vm

import (
	"encoding/binary"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// propertyAssignment decodes the temporary loads and stores of one assignment
// (compiler/lower_assignments.go). No control flow, callbacks or expressions
// with side effects participate. Each execution reads the current operands,
// edits the current value and publishes a single write to the transaction.
type propertyAssignment struct {
	program          *bytecode.Program
	pc, end          int
	ticks            int64
	object           byte
	name             string
	dynamic          bool
	nameSlot         byte
	nameSource       slotop.Operand
	builtin, discard bool
	rhs              slotop.Operand
	path             []propertyIndex
	edits            types.ListEdits
}

type propertyIndex struct {
	base, key byte
	index     slotop.Operand
	// Scratch for this execution only, overwritten before every use.
	list, at types.Value
}

func (a *propertyAssignment) decode(f *StackFrame, pc int) {
	p := f.Program
	*a = propertyAssignment{program: p, pc: pc, path: a.path[:0]}
	c := p.Code
	ip := pc
	var temps [256]bool
	take := func(op bytecode.OpCode) bool {
		if ip >= len(c) || c[ip] != byte(op) {
			return false
		}
		ip++
		return true
	}
	temp := func(dst *byte) bool {
		if !take(bytecode.OP_SET_LOCAL) || ip >= len(c) || int(c[ip]) >= len(f.Locals) || temps[c[ip]] {
			return false
		}
		*dst = c[ip]
		temps[*dst] = true
		ip++
		return true
	}
	local := func(op bytecode.OpCode, slot byte) bool {
		if !take(op) || ip >= len(c) || c[ip] != slot {
			return false
		}
		ip++
		return true
	}
	operand := func(dst *slotop.Operand) bool {
		if take(bytecode.OP_GET_VAR) {
			if ip >= len(c) || temps[c[ip]] || int(c[ip]) >= len(f.Locals) {
				return false
			}
			dst.Slot = int(c[ip]) + 1
			ip++
			return true
		}
		v, next := mapLiteralOperand(f, ip, a.object)
		if next == ip {
			return false
		}
		dst.Value, ip = v, next
		return true
	}
	var keyed bool
	property := func(short, wide bytecode.OpCode) int {
		if !keyed && take(short) {
			if ip >= len(c) || c[ip] == 255 {
				return -1
			}
			ip++
			return int(c[ip-1])
		}
		if take(wide) && ip+2 <= len(c) {
			ip += 2
			return int(binary.BigEndian.Uint16(c[ip-2:]))
		}
		return -1
	}
	if !temp(&a.object) {
		return
	}
	read := -1
	if ip+1 < len(c) && c[ip] == byte(bytecode.OP_GET_VAR) && c[ip+1] == a.object {
		ip += 2
		keyed = ip < len(c) && c[ip] == byte(bytecode.OP_GET_PROP_KEYBASE)
		if keyed {
			read = property(bytecode.OP_GET_PROP, bytecode.OP_GET_PROP_KEYBASE)
		} else {
			read = property(bytecode.OP_GET_PROP, bytecode.OP_GET_PROP_WIDE)
		}
		if read < 0 {
			return
		}
		for {
			var x propertyIndex
			if !temp(&x.base) || !operand(&x.index) || !temp(&x.key) {
				return
			}
			a.path = append(a.path, x)
			if ip+1 >= len(c) || c[ip] != byte(bytecode.OP_GET_VAR) || c[ip+1] != x.base {
				break
			}
			ip += 2
			if keyed || !local(bytecode.OP_GET_VAR, x.key) || !take(bytecode.OP_PUSH_REF) {
				return
			}
		}
	}
	if !operand(&a.rhs) {
		return
	}
	if !take(bytecode.OP_DUP) {
		// A dynamic target captures its name before evaluating the RHS.
		if read >= 0 || !temp(&a.nameSlot) {
			return
		}
		a.nameSource, a.rhs = a.rhs, slotop.Operand{}
		if !operand(&a.rhs) || !take(bytecode.OP_DUP) {
			return
		}
		a.dynamic = true
	}
	for i := len(a.path) - 1; i >= 0; i-- {
		x := &a.path[i]
		if !local(bytecode.OP_GET_VAR, x.key) || !local(bytecode.OP_INDEX_SET, x.base) || !local(bytecode.OP_GET_VAR, x.base) {
			return
		}
	}
	if keyed && !local(bytecode.OP_GET_VAR, a.path[0].key) {
		return
	}
	if !local(bytecode.OP_GET_VAR, a.object) {
		return
	}
	if a.dynamic {
		if !local(bytecode.OP_GET_VAR, a.nameSlot) || !take(bytecode.OP_SET_PROP_DYNAMIC) {
			return
		}
	} else {
		var name int
		if keyed {
			name = property(bytecode.OP_SET_PROP, bytecode.OP_SET_PROP_KEYED)
		} else {
			name = property(bytecode.OP_SET_PROP, bytecode.OP_SET_PROP_WIDE)
		}
		if name < 0 || name >= len(p.Constants) || p.Constants[name].Type() != types.TYPE_STR || read >= 0 && name != read {
			return
		}
		a.name = p.Constants[name].Str()
		key, builtin := bytecode.BuiltinPropertyKey(a.name)
		if builtin && (key != "name" || read >= 0) {
			return
		}
		a.builtin = builtin
	}
	a.discard = take(bytecode.OP_POP)
	for at := pc; at < ip; at += bytecode.InstructionLength(c, at) {
		a.ticks += bytecode.InstructionTicks(bytecode.OpCode(c[at]), c, at)
	}
	a.end = ip
}

func (a *propertyAssignment) execute(vm *VM, f *StackFrame, pc int, obj types.Value) int {
	if a.pc != pc || a.program != f.Program {
		a.decode(f, pc)
	}
	t := vm.Ticks + a.ticks
	if a.end == 0 || t >= vm.TickLimit || t>>10 != vm.Ticks>>10 || vm.Store == nil || vm.Context == nil ||
		f.argsOnStack || f.Locals[a.object].CouldHoldFinalizable() {
		return 0
	}
	ctx := vm.Context
	tx := ctx.StoreTxn
	if !tx.CanReusePropertyRead() {
		return 0
	}
	name := a.name
	var dynamic types.Value
	if a.dynamic {
		dynamic = a.nameSource.Value
		if a.nameSource.Slot != 0 {
			dynamic = f.Locals[a.nameSource.Slot-1]
		}
		if dynamic.Type() != types.TYPE_STR || f.Locals[a.nameSlot].CouldHoldFinalizable() {
			return 0
		}
		name = dynamic.Str()
		if bytecode.IsBuiltinPropertyName(name) {
			return 0
		}
	}
	rhs := a.rhs.Value
	if a.rhs.Slot != 0 {
		rhs = f.Locals[a.rhs.Slot-1]
	}
	if rhs.IsUnbound() || rhs.MayHoldFinalizable() {
		return 0
	}
	value := rhs
	if len(a.path) > 0 {
		base, found := tx.CachedProperty(obj.ID(), a.name, ctx.Programmer)
		if !found || base.MayHoldFinalizable() {
			return 0
		}
		for i := range a.path {
			x := &a.path[i]
			if base.Type() != types.TYPE_LIST || f.Locals[x.base].MayHoldFinalizable() || f.Locals[x.key].CouldHoldFinalizable() {
				return 0
			}
			x.list = base
			x.at = x.index.Value
			if x.index.Slot != 0 {
				x.at = f.Locals[x.index.Slot-1]
			}
			if !x.at.IsInt() {
				return 0
			}
			if i+1 < len(a.path) {
				base = base.Get(int(x.at.Int()))
			}
		}
		limit := vm.Builtins.ListValueLimitForTask(ctx)
		for i := len(a.path) - 1; i >= 0; i-- {
			x := &a.path[i]
			next, ok := a.edits.Set(x.list, int(x.at.Int()), value, limit)
			if !ok {
				return 0
			}
			x.list, value = next, next
		}
	}
	if a.builtin {
		if !tx.WriteCachedName(obj.ID(), ctx.Programmer, value) {
			return 0
		}
	} else if !tx.WriteCachedProperty(obj.ID(), name, ctx.Programmer, value) {
		return 0
	}
	f.Locals[a.object] = obj
	if a.dynamic {
		f.Locals[a.nameSlot] = dynamic
	}
	for i := range a.path {
		x := &a.path[i]
		f.setLocal(int(x.base), x.list)
		f.Locals[x.key] = x.at // proven integer
	}
	if !a.discard {
		vm.Push(rhs)
	}
	vm.Ticks = t
	return a.end
}
