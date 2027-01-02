package vm

import (
	"encoding/binary"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// propertyAssignment decodes the temporary loads and stores of one local or property assignment
// (compiler/lower_assignments.go). No control flow, callbacks or expressions
// with side effects participate. Each execution reads the current operands,
// edits the current value and stores the result back in the local or property.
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
	rangePair        bool
	endKey           byte
	upper, second    slotop.Operand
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
	// Each additional level saves the indexed child as the next base.
	path := func(base byte) bool {
		for {
			x := propertyIndex{base: base}
			if !operand(&x.index) || !temp(&x.key) {
				return false
			}
			a.path = append(a.path, x)
			if ip+1 >= len(c) || c[ip] != byte(bytecode.OP_GET_VAR) || c[ip+1] != base {
				return true
			}
			ip += 2
			if keyed || !local(bytecode.OP_GET_VAR, x.key) || !take(bytecode.OP_PUSH_REF) || !temp(&base) {
				return false
			}
		}
	}
	if take(bytecode.OP_GET_VAR) {
		// prepareCollectionBase emits a tick-free check of the base.
		// Only accept a complete chain back to that same local.
		if ip >= len(c) || int(c[ip]) >= len(f.Locals) {
			return
		}
		a.object = c[ip]
		ip++
		if !take(bytecode.OP_POP) {
			return
		}
		temps[a.object] = true
		if !path(a.object) || len(a.path) < 2 || !operand(&a.rhs) {
			return
		}
		if !take(bytecode.OP_DUP) {
			// A nested range with a two-element list literal.
			a.upper, a.rhs = a.rhs, slotop.Operand{}
			if !temp(&a.endKey) || !operand(&a.rhs) || !local(bytecode.OP_MAKE_LIST, 1) ||
				!operand(&a.second) || !take(bytecode.OP_LIST_APPEND) || !take(bytecode.OP_DUP) {
				return
			}
			a.rangePair = true
		}
		for i := len(a.path) - 1; i >= 0; i-- {
			x := &a.path[i]
			if !local(bytecode.OP_GET_VAR, x.key) {
				return
			}
			if a.rangePair && i == len(a.path)-1 {
				if !local(bytecode.OP_GET_VAR, a.endKey) || !local(bytecode.OP_RANGE_SET, x.base) {
					return
				}
			} else {
				if i == 0 && !local(bytecode.OP_TICKS, 2) {
					return
				}
				if !local(bytecode.OP_INDEX_SET, x.base) {
					return
				}
			}
			if i > 0 && !local(bytecode.OP_GET_VAR, x.base) {
				return
			}
		}
		a.discard = take(bytecode.OP_POP)
		if a.rangePair && !a.discard {
			return
		}
		// The outer INDEX_SET has a two-tick prefix replacing its
		// normal one-tick charge. All other instructions use defaults.
		for at := pc; at < ip; at += bytecode.InstructionLength(c, at) {
			if bytecode.OpCode(c[at]) == bytecode.OP_TICKS {
				a.ticks += bytecode.PrefixTicks(c[at+1])
				at += 2
				continue
			}
			a.ticks += bytecode.InstructionTicks(bytecode.OpCode(c[at]), c, at)
		}
		a.end = ip
		return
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
		var base byte
		if read < 0 || !temp(&base) || !path(base) {
			return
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

func assignmentOperand(f *StackFrame, source slotop.Operand) types.Value {
	if source.Slot != 0 {
		return f.Locals[source.Slot-1]
	}
	return source.Value
}

// executeLocal stages each edited collection before changing any local.
// Fallback therefore starts at the original instruction, including when a
// parent quota fails after a child was built.
func (a *propertyAssignment) executeLocal(vm *VM, f *StackFrame, pc int, base types.Value) int {
	if a.pc != pc || a.program != f.Program {
		a.decode(f, pc)
	}
	t := vm.Ticks + a.ticks
	if a.end == 0 || t >= vm.TickLimit || t>>10 != vm.Ticks>>10 || f.argsOnStack || base.MayHoldFinalizable() {
		return 0
	}
	rhs := assignmentOperand(f, a.rhs)
	if rhs.IsUnbound() || rhs.MayHoldFinalizable() {
		return 0
	}
	last := len(a.path) - 1
	for i := range a.path {
		x := &a.path[i]
		if f.Locals[x.key].MayHoldFinalizable() || (i != 0 && f.Locals[x.base].MayHoldFinalizable()) {
			return 0
		}
		x.list = base
		x.at = assignmentOperand(f, x.index)
		switch base.Type() {
		case types.TYPE_LIST:
			if !x.at.IsInt() {
				return 0
			}
			if i < last {
				if x.at.Int() < 1 || x.at.Int() > int64(base.Len()) {
					return 0
				}
				base = base.Get(int(x.at.Int()))
			}
		case types.TYPE_MAP:
			if x.at.IsUnbound() || !types.IsValidMapKey(x.at) || x.at.MayHoldFinalizable() {
				return 0
			}
			if i < last {
				var ok bool
				base, ok = base.MapGet(x.at)
				if !ok || x.at.IsNaNFloat() {
					return 0
				}
			}
		default:
			return 0
		}
	}
	limit := vm.Builtins.ListValueLimitForTask(vm.Context)
	value := rhs
	var upper types.Value
	if a.rangePair {
		x := &a.path[last]
		upper = assignmentOperand(f, a.upper)
		second := assignmentOperand(f, a.second)
		if base.Type() != types.TYPE_LIST || !upper.IsInt() || !rhs.IsInt() || !second.IsInt() ||
			f.Locals[a.endKey].MayHoldFinalizable() || x.at.Int() > int64(base.Len())+1 || upper.Int() < 0 ||
			(limit > 0 && types.ListBytes([]types.Value{rhs, second}) > limit) {
			return 0
		}
		prefix := int(max(1, x.at.Int()) - 1)
		suffix := listRangeSuffixOffset(upper.Int(), base.Len())
		if prefix == 0 && suffix == base.Len() {
			return 0
		}
		value = base.ReplaceListRangeWithIntPair(prefix, suffix, rhs.Int(), second.Int())
		if limit > 0 && value.ByteSize() > limit {
			return 0
		}
		x.list = value
		last--
	}
	for i := last; i >= 0; i-- {
		x := &a.path[i]
		if x.list.Type() == types.TYPE_LIST {
			var ok bool
			value, ok = a.edits.Set(x.list, int(x.at.Int()), value, limit)
			if !ok {
				return 0
			}
		} else {
			var err types.ErrorCode
			value, err = setAtIndex(vm.Builtins, vm.Context, x.list, x.at, value)
			if err != types.E_NONE {
				return 0
			}
		}
		x.list = value
	}
	for i := range a.path {
		x := &a.path[i]
		f.setLocal(int(x.base), x.list)
		f.setLocal(int(x.key), x.at)
	}
	if a.rangePair {
		f.Locals[a.endKey] = upper
	}
	if !a.discard {
		vm.Push(rhs)
	}
	vm.Ticks = t
	return a.end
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
		dynamic = assignmentOperand(f, a.nameSource)
		if dynamic.Type() != types.TYPE_STR || f.Locals[a.nameSlot].CouldHoldFinalizable() {
			return 0
		}
		name = dynamic.Str()
		if bytecode.IsBuiltinPropertyName(name) {
			return 0
		}
	}
	rhs := assignmentOperand(f, a.rhs)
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
			x.at = assignmentOperand(f, x.index)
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
