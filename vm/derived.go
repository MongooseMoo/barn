package vm

import (
	"encoding/binary"
	"math"
	"strings"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// registerLoop translates a range body on its first back edge.
// The program stays immutable. Every exit maps to the canonical range check:
// scratch results become visible together only after a complete iteration.
// The dispatcher executes any declined iteration, including the first one
// containing a tick limit, preemption point, native error or quota failure.
type registerLoop struct {
	program            *bytecode.Program
	registry           *builtins.Registry
	pc                 int
	ticks              int64
	next, end, visible byte
	typeFailed         bool
	branches           bool
	inputs             []registerInput
	ops                []registerOp
	stores             []registerStore
	calls              []registerCall
	verbs              []registerVerb
	edit               registerOp
	property           registerProperty
}

type registerInput struct {
	slot  int // -1 for a constant
	value types.Value
	reg   byte
}

type registerOp struct{ kind, a, b, dst byte }
type registerStore struct{ slot, reg, src byte }

// registerCall is a call of a repeatable builtin: one that only reads, so a
// declined iteration may make it again. Its op's dst is the index in calls.
type registerCall struct {
	id   int
	pc   int
	argc int
	dst  byte
	args [registerCallArgs]byte
	// admitted holds for the current batch only.
	admitted builtins.RepeatableCall
}

const (
	regMove = 128 + iota
	regListAppend
	regStringAppend
	regStringPrepend
	regIndexSet
	regRequireFalse
	regJump
	regJumpFalse
	regJumpTrue
	regPropertyRead
	regListRef
	regListPut
	registerCount    = 32
	registerCallArgs = 4
)

// Reserve register zero for the visible range variable. Loads and DUP
// become register references. Results are single-assignment until the
// parallel writeback at the back edge. A private accumulator can only appear
// as the base of one terminal edit, never as another instruction's operand.
func (l *registerLoop) derive(vm *VM, frame *StackFrame, pc int) bool {
	p := frame.Program
	registry := vm.Builtins.Registry()
	*l = registerLoop{program: p, registry: registry, pc: pc, inputs: l.inputs[:0], ops: l.ops[:0], stores: l.stores[:0], calls: l.calls[:0], verbs: l.verbs[:0]}
	code := p.Code
	if len(code)-pc < 24 {
		return false
	}
	stop := pc + 7 + wideOperand(code, pc+3) - 5
	l.next, l.end, l.visible = code[pc+1], code[pc+2], code[pc+10]
	if int(max(l.next, l.end, l.visible)) >= p.NumLocals || stop <= pc+18 || stop > len(code)-5 || stop-pc > 256 ||
		code[stop] != byte(bytecode.OP_LOOP_WIDE) || wideOperand(code, stop+1) != stop+5-pc ||
		!validRangeHeader(code, pc, l.next, l.end, l.visible) {
		return false
	}

	var bindings, current [256]byte
	var stack [registerCount]byte
	sp, next := 0, byte(1)
	ticks := int64(1)
	base := -1
	for at := pc + 18; at < stop; {
		if next >= registerCount || sp >= len(stack) {
			return false
		}
		op := bytecode.OpCode(code[at])
		at++
		switch op {
		case bytecode.OP_TICKS:
			if at+2 >= stop || bytecode.OpCode(code[at+1]) != bytecode.OP_INDEX_SET {
				return false
			}
			ticks += bytecode.PrefixTicks(code[at])
			at += 2
			op = bytecode.OP_INDEX_SET
		case bytecode.OP_CALL_BUILTIN, bytecode.OP_CALL_VERB, bytecode.OP_CALL_VERB_DYNAMIC:
			ticks += bytecode.DynamicTicks(op, code, at-1)
		default:
			if bytecode.TickKind(op) == bytecode.TickDynamic {
				return false
			}
			ticks += bytecode.StaticTicks(bytecode.TickKind(op))
		}
		switch op {
		case bytecode.OP_JUMP_IF_FALSE_WIDE, bytecode.OP_AND_WIDE, bytecode.OP_OR_WIDE, bytecode.OP_NOT:
			if l.property.name != "" {
				return false
			}
			return l.deriveBranches(frame, pc+18, stop)
		case bytecode.OP_GET_PROP, bytecode.OP_GET_PROP_WIDE, bytecode.OP_GET_PROP_KEYBASE:
			if sp != 1 || l.property.name != "" || !l.property.slot(p, op, &at) || l.property.builtin {
				return false
			}
			l.property.receiver, l.property.read = stack[0], next
			l.ops = append(l.ops, registerOp{kind: regPropertyRead, dst: next})
			stack[0] = next
			next++
		case bytecode.OP_PUSH_REF:
			if l.property.read == 0 || sp != 2 {
				return false
			}
			l.ops = append(l.ops, registerOp{regListRef, stack[0], stack[1], next})
			stack[0] = next
			next++
			sp--
		case bytecode.OP_SET_PROP, bytecode.OP_SET_PROP_WIDE, bytecode.OP_SET_PROP_KEYED:
			if !l.property.slot(p, op, &at) || at+1 != stop || code[at] != byte(bytecode.OP_POP) ||
				(op == bytecode.OP_SET_PROP_KEYED && sp != 4) || (op != bytecode.OP_SET_PROP_KEYED && sp != 3) {
				return false
			}
			if l.property.read != 0 && l.property.receiver != stack[sp-1] {
				return false
			}
			l.property.receiver, l.property.write = stack[sp-1], true
			l.property.value = stack[1]
			at++
			sp = 0
		case bytecode.OP_GET_VAR:
			slot := code[at]
			at++
			if slot == l.next || slot == l.end || int(slot) >= p.NumLocals || int(slot) == base {
				return false
			}
			if slot != l.visible && bindings[slot] == 0 {
				bindings[slot], current[slot] = next, next
				l.inputs = append(l.inputs, registerInput{slot: int(slot), reg: next})
				next++
			}
			stack[sp] = current[slot]
			sp++
		case bytecode.OP_POP, bytecode.OP_SPLICE:
			// A compiler-emitted check of the collection base. No reference
			// escapes into the expression that supplies its index or value.
			if sp != 1 || at != pc+21 || code[pc+18] != byte(bytecode.OP_GET_VAR) {
				return false
			}
			base = int(code[pc+19])
			if byte(base) == l.visible {
				return false
			}
			if op == bytecode.OP_POP {
				sp--
			}
		case bytecode.OP_DUP:
			if sp < 1 {
				return false
			}
			stack[sp] = stack[sp-1]
			sp++
		case bytecode.OP_INDEX_SET:
			if l.property.read != 0 && sp == 3 {
				l.ops = append(l.ops, registerOp{regListPut, stack[1], stack[2], current[code[at]]})
				at++
				sp = 1
				break
			}
			if sp != 3 || stack[0] != stack[1] || at+2 != stop || code[at+1] != byte(bytecode.OP_POP) ||
				base != int(code[at]) || code[pc+20] != byte(bytecode.OP_POP) {
				return false
			}
			l.edit = registerOp{regIndexSet, stack[2], stack[1], byte(base)}
			sp = 0
			at += 2
		case bytecode.OP_LIST_APPEND, bytecode.OP_STRING_APPEND:
			if sp != 2 || at+2 != stop || code[at] != byte(bytecode.OP_SET_VAR) {
				return false
			}
			dst := code[at+1]
			kind := byte(regListAppend)
			if op == bytecode.OP_STRING_APPEND {
				// Self-add is also emitted for numeric variables. Select the
				// operation when the incoming type is available.
				if base >= 0 || dst == l.visible || bindings[dst] == 0 || bindings[dst] != stack[0] {
					return false
				}
				kind = regStringAppend
			} else if int(dst) != base || code[pc+20] != byte(bytecode.OP_SPLICE) || bindings[dst] != stack[0] {
				return false
			}
			l.edit = registerOp{kind, stack[0], stack[1], dst}
			ticks++
			at += 2
			sp = 0
		case bytecode.OP_SET_LOCAL, bytecode.OP_SET_VAR:
			slot := code[at]
			at++
			// A computed name is saved to a compiler temporary above its receiver.
			if sp == 0 || (sp != 1 && op != bytecode.OP_SET_LOCAL) || slot == l.visible || slot == l.next || slot == l.end || int(slot) == base || int(slot) >= p.NumLocals {
				return false
			}
			// A terminal s = prefix + s uses ordinary ADD. Keep the
			// accumulator private under the same escape checks as s + tail.
			// Both ADD and the store have already been charged.
			if sp == 1 && at == stop && base < 0 && bindings[slot] != 0 && len(l.ops) > 0 {
				last := l.ops[len(l.ops)-1]
				if last.kind == fkAdd && last.dst == stack[0] && last.b == bindings[slot] {
					l.ops = l.ops[:len(l.ops)-1]
					l.edit = registerOp{regStringPrepend, last.b, last.a, slot}
					sp = 0
					break
				}
			}
			if bindings[slot] == 0 {
				bindings[slot] = next
				next++
			}
			// A move captures the old value if a later store overlaps its source.
			if next >= registerCount {
				return false
			}
			sp--
			l.ops = append(l.ops, registerOp{regMove, stack[sp], 0, next})
			current[slot] = next
			l.stores = append(l.stores, registerStore{slot, bindings[slot], next})
			next++
		case bytecode.OP_CALL_VERB, bytecode.OP_CALL_VERB_DYNAMIC:
			var name string
			if op == bytecode.OP_CALL_VERB_DYNAMIC {
				if sp < 1 {
					return false
				}
				sp--
				reg := stack[sp]
				for _, op := range l.ops {
					if op.kind == regMove && op.dst == reg {
						reg = op.a
						break
					}
				}
				v := l.constant(reg)
				if v.Type() != types.TYPE_STR {
					return false
				}
				name = v.Str()
			} else {
				if code[at] == 255 || int(code[at]) >= len(p.Constants) || p.Constants[code[at]].Type() != types.TYPE_STR {
					return false
				}
				name = p.Constants[code[at]].Str()
				at++
			}
			argc := int(code[at])
			if argc > registerCallArgs || sp <= argc {
				return false
			}
			sp -= argc + 1
			in := verbInliner{loop: l, vm: vm, frame: frame, next: next, ticks: ticks}
			r, ok := in.call(callSiteAt(p, at), stack[sp], name, stack[sp+1:sp+1+argc], types.ObjNothing, 1)
			if !ok {
				return false
			}
			stack[sp], next, ticks = r, in.next, in.ticks
			sp++
			at++
		case bytecode.OP_CALL_BUILTIN:
			call := registerCall{id: int(code[at]), pc: at + 2, argc: int(code[at+1]), dst: next}
			at += 2
			if call.argc > registerCallArgs || sp < call.argc || !registry.RepeatableByID(call.id) {
				return false
			}
			sp -= call.argc
			copy(call.args[:], stack[sp:sp+call.argc])
			l.ops = append(l.ops, registerOp{kind: fkCallBuiltin, dst: byte(len(l.calls))})
			l.calls = append(l.calls, call)
			stack[sp] = next
			next++
			sp++
		case bytecode.OP_CHECK_ARGS:
			// The call checks its whole argument list. When that is over the
			// limit the iteration declines, and this check runs in its place.
			at++
		case bytecode.OP_NEG, bytecode.OP_BITNOT:
			if sp < 1 || next >= registerCount-1 {
				return false
			}
			kind, left := uint8(fkSub), int64(0)
			if op == bytecode.OP_BITNOT {
				kind, left = fkBitXor, -1
			}
			l.inputs = append(l.inputs, registerInput{slot: -1, value: types.NewInt(left), reg: next})
			l.ops = append(l.ops, registerOp{kind, next, stack[sp-1], next + 1})
			stack[sp-1] = next + 1
			next += 2
		case bytecode.OP_ADD, bytecode.OP_SUB, bytecode.OP_MUL, bytecode.OP_DIV, bytecode.OP_MOD,
			bytecode.OP_BITAND, bytecode.OP_BITOR, bytecode.OP_BITXOR,
			bytecode.OP_SHL, bytecode.OP_SHR, bytecode.OP_POW,
			bytecode.OP_LT, bytecode.OP_GT, bytecode.OP_EQ, bytecode.OP_NE, bytecode.OP_LE, bytecode.OP_GE:
			if sp < 2 {
				return false
			}
			l.ops = append(l.ops, registerOp{fastKinds[op], stack[sp-2], stack[sp-1], next})
			sp--
			stack[sp-1] = next
			next++
		default:
			var v types.Value
			switch {
			case bytecode.IsImmediateInt(op):
				v = types.NewInt(int64(bytecode.GetImmediateValue(op)))
			case op == bytecode.OP_PUSH && int(code[at]) < len(p.Constants):
				v = p.Constants[code[at]]
				at++
			case op == bytecode.OP_PUSH_INT && at+8 <= stop:
				v = types.NewInt(int64(binary.BigEndian.Uint64(code[at:])))
				at += 8
			default:
				return false
			}
			l.inputs = append(l.inputs, registerInput{slot: -1, value: v, reg: next})
			stack[sp] = next
			next++
			sp++
		}
		if at > stop {
			return false
		}
	}
	if sp != 0 || base >= 0 && l.edit.kind == 0 {
		return false
	}
	if l.property.name != "" && !l.independentProperty() {
		return false
	}
	if l.edit.kind != 0 {
		for _, op := range l.ops {
			if op.kind != fkCallBuiltin && (op.a == bindings[l.edit.dst] || op.b == bindings[l.edit.dst]) {
				return false
			}
		}
		for _, call := range l.calls {
			for _, arg := range call.args[:call.argc] {
				if bindings[l.edit.dst] != 0 && arg == bindings[l.edit.dst] {
					return false
				}
			}
		}
		for _, st := range l.stores {
			if st.slot == l.edit.dst {
				return false
			}
		}
		if l.edit.b == bindings[l.edit.dst] {
			return false
		}
	}
	if len(l.verbs) != 0 {
		// No mutable collection, builtin result, or reassigned receiver
		// can enter the inlined expressions.
		if len(l.calls) != 0 || l.edit.kind == regListAppend || l.edit.kind == regIndexSet {
			return false
		}
		for _, st := range l.stores {
			if int(st.slot)+1 == p.BuiltinSlots.Player {
				return false
			}
			for _, v := range l.verbs {
				if v.receiver == st.reg {
					return false
				}
			}
		}
	}
	l.ticks = ticks
	return true
}

func (l *registerLoop) run(vm *VM, frame *StackFrame, pc int) {
	// Registers are loaded from Locals.
	frame.publishArgs()
	registry := vm.Builtins.Registry()
	if l.pc != pc || l.program != frame.Program || l.registry != registry {
		// The ordinary iteration at a clock checkpoint ends here. Keep
		// a scalar sum on the same path as the initial batch.
		if vm.fastRangeAdd(frame, frame.Program.Code, pc) {
			return
		}
		l.derive(vm, frame, pc)
	}
	if l.ticks != 0 {
		l.runBatch(vm, frame, pc)
	}
}

// Keep the register file off the stack for cached declines.
func (l *registerLoop) runBatch(vm *VM, frame *StackFrame, pc int) {
	budget := min(vm.TickLimit-vm.Ticks-1, 1023-(vm.Ticks&1023))
	locals := frame.Locals
	first, last := locals[l.next], locals[l.end]
	if l.typeFailed {
		// The final back edge ends this activation. A later invocation
		// of the same range may have different operand types.
		l.typeFailed = first.IsInt() && last.IsInt() && first.Int() <= last.Int()
		return
	}
	if budget < l.ticks || !first.IsInt() || !last.IsInt() || first.Int() >= last.Int() ||
		last.Int() == math.MaxInt64 || locals[l.visible].CouldHoldFinalizable() {
		return
	}
	for _, st := range l.stores {
		if locals[st.slot].CouldHoldFinalizable() {
			return
		}
	}
	var regs [registerCount]types.Value
	for _, in := range l.inputs {
		v := in.value
		if in.slot >= 0 {
			v = locals[in.slot]
		}
		if (!l.branches && v.IsUnbound()) || v.MayHoldFinalizable() {
			return
		}
		regs[in.reg] = v
	}
	if l.branches {
		l.runBranches(vm, frame, &regs, first.Int(), last.Int(), budget)
		return
	}
	if len(l.verbs) != 0 && !l.admitVerbs(vm, frame, &regs) {
		return
	}
	var execution *builtins.Execution
	if len(l.calls) != 0 {
		if execution = l.admitCalls(vm, frame, pc); execution == nil {
			return
		}
	}
	var edit localEdit
	count := budget / l.ticks
	if remaining := uint64(last.Int()) - uint64(first.Int()); remaining < uint64(count) {
		count = int64(remaining) + 1
	}
	if l.property.name != "" {
		l.runProperty(vm, frame, &regs, first.Int(), count)
		return
	}
	if l.edit.kind != 0 && !edit.begin(locals[l.edit.dst], l.edit.kind, int(count)) {
		return
	}
	cursor := first.Int()
	// With no other operations or stores, a non-cursor input is constant
	// throughout the batch. Check each logical concatenation, but build
	// the repeated bytes just once, up to the first declined iteration.
	if len(l.ops) == 0 && l.edit.b != 0 && edit.base.Type() == types.TYPE_STR && regs[l.edit.b].Type() == types.TYPE_STR {
		part := regs[l.edit.b].Str()
		size := edit.base.Len()
		for ; count > 0; count-- {
			size += len(part)
			if vm.Builtins.CheckStringLengthForTask(vm.Context, size) != types.E_NONE {
				break
			}
			cursor++
		}
		edit.base = edit.joinString(strings.Repeat(part, int(cursor-first.Int())))
		count = 0
	}
batch:
	for ; count > 0 && cursor <= last.Int(); count-- {
		regs[0] = types.NewInt(cursor)
		for _, op := range l.ops {
			a, b := regs[op.a], regs[op.b]
			if op.kind == regMove {
				regs[op.dst] = a
				continue
			}
			if op.kind == regRequireFalse {
				if a.Truthy() {
					break batch
				}
				continue
			}
			if !a.IsInt() || !b.IsInt() {
				r, ok := vm.registerCompare(op.kind, a, b)
				if !ok {
					l.typeFailed = true
					break batch
				}
				regs[op.dst] = types.NewInt(r)
				continue
			}
			r, ok := intBinary(op.kind, a.Int(), b.Int())
			if ok {
				regs[op.dst] = types.NewInt(r)
				continue
			}
			// A call's operands name the cursor, an integer, so that testing
			// for one costs the arithmetic above nothing.
			if op.kind != fkCallBuiltin || !l.call(vm, execution, &l.calls[op.dst], &regs) {
				break batch
			}
		}
		if l.edit.kind != 0 && !edit.update(vm, regs[l.edit.a], regs[l.edit.b]) {
			break
		}
		for _, st := range l.stores {
			regs[st.reg] = regs[st.src]
		}
		cursor++
	}
	if cursor != first.Int() {
		locals[l.next], locals[l.visible] = types.NewInt(cursor), types.NewInt(cursor-1)
		for _, st := range l.stores {
			frame.setLocal(int(st.slot), regs[st.reg])
		}
		if l.edit.kind != 0 {
			frame.setLocal(int(l.edit.dst), edit.freeze())
		}
		vm.Ticks += (cursor - first.Int()) * l.ticks
	} else if edit.appendList {
		// Return the reservation even if the first suffix value failed.
		edit.list.Freeze()
	}
}

// admitCalls prepares a batch's builtin calls, or returns nil when the
// interpreter must make them. The frame's IP is stored as it is before an
// interpreted call.
func (l *registerLoop) admitCalls(vm *VM, frame *StackFrame, pc int) *builtins.Execution {
	ctx := vm.Context
	if ctx == nil || ctx.BuiltinTicksConsumed != 0 || ctx.ConflictRetryRequested || !vm.acceptsBuiltinLayout(frame) {
		return nil
	}
	execution := vm.builtinExecution()
	for i := range l.calls {
		call := &l.calls[i]
		var ok bool
		execution.SetBuiltinSite(frame.Program, call.pc)
		if call.admitted, ok = vm.Builtins.AdmitRepeatable(call.id, call.argc, execution); !ok {
			return nil
		}
	}
	// The arguments borrow the stack above SP, as an interpreted call's do.
	for len(vm.Stack) < vm.SP+registerCallArgs {
		vm.Stack = append(vm.Stack, types.None)
	}
	frame.IP = pc
	return execution
}

// call makes one admitted call and keeps its value in regs. It answers false,
// with nothing kept, for every outcome other than an ordinary value: refused
// or oversized arguments, an error, or a value the collector tracks. The
// interpreter then makes the call again and handles that outcome. Out of line,
// so the loop around it stays as tight as one without calls.
//
//go:noinline
func (l *registerLoop) call(vm *VM, execution *builtins.Execution, call *registerCall, regs *[registerCount]types.Value) bool {
	if unary := call.admitted.DirectUnary(); unary != nil {
		if value, ok := unary(regs[call.args[0]&(registerCount-1)]); ok && !value.MayHoldFinalizable() {
			regs[call.dst&(registerCount-1)] = value
			return true
		}
	}
	args := vm.Stack[vm.SP : vm.SP+call.argc : vm.SP+call.argc]
	for i := range args {
		args[i] = regs[call.args[i]&(registerCount-1)]
	}
	if len(args) < 2 || vm.checkArgList(args) == nil {
		if value, ok := call.admitted.Call(execution, args); ok && !value.MayHoldFinalizable() {
			regs[call.dst&(registerCount-1)] = value
			return true
		}
	}
	l.typeFailed = true
	return false
}

// Use the interpreter's equality and ordering rules, including numeric
// promotion. Leave errors to the original instruction and its stack.
func (vm *VM) registerCompare(kind byte, a, b types.Value) (int64, bool) {
	switch kind {
	case fkEq, fkNe:
		return boolInt(vm.valuesEqual(a, b) == (kind == fkEq)), true
	case fkLt, fkGt, fkLe, fkGe:
		order, err := compareValues(a, b, vm.promoting())
		if err == nil {
			return intBinary(kind, int64(order), 0)
		}
	}
	return 0, false
}

// localEdit is never a MOO value. Only a completed prefix is frozen and
// assigned, before any call, checkpoint, throw, alias or other observation.
type localEdit struct {
	base       types.Value
	size       int
	items      []types.Value
	tail       strings.Builder
	head       []byte
	prepend    bool
	index      types.MapBatch
	list       types.ListBatch
	appendList bool
}

func (e *localEdit) begin(base types.Value, kind byte, count int) bool {
	e.base = base
	switch kind {
	case regStringAppend, regStringPrepend:
		e.prepend = kind == regStringPrepend
		return base.Type() == types.TYPE_STR || base.IsInt()
	case regListAppend:
		e.list, e.appendList = base.BeginListBatch(count)
		return e.appendList
	case regIndexSet:
		if base.Type() == types.TYPE_LIST {
			// Keep large indexed lists on their existing persistent path.
			if base.Len() >= 256 {
				return false
			}
			e.size = base.ByteSize()
			e.items = append([]types.Value(nil), base.Elements()...)
			return true
		}
		var ok bool
		e.index, ok = base.BeginMapBatch()
		return ok
	}
	return false
}

func (e *localEdit) update(vm *VM, key, value types.Value) bool {
	switch e.base.Type() {
	case types.TYPE_INT:
		if !value.IsInt() {
			return false
		}
		e.base = types.NewInt(e.base.Int() + value.Int())
	case types.TYPE_STR:
		if value.Type() != types.TYPE_STR || vm.Builtins.CheckStringLengthForTask(vm.Context, e.base.Len()+e.size+value.Len()) != types.E_NONE {
			return false
		}
		part := value.Str()
		if e.prepend {
			// Fill from the end, preserving the byte order within each chunk.
			needed := e.size + len(part)
			if needed > len(e.head) {
				buf := make([]byte, max(needed, 2*len(e.head)))
				copy(buf[len(buf)-e.size:], e.head[len(e.head)-e.size:])
				e.head = buf
			}
			copy(e.head[len(e.head)-needed:], part)
		} else {
			e.tail.WriteString(part)
		}
		e.size += len(part)
	case types.TYPE_LIST:
		limit := vm.Builtins.ListValueLimitForTask(vm.Context)
		if e.appendList {
			return e.list.Append(value, limit)
		}
		if !key.IsInt() || key.Int() < 1 || key.Int() > int64(len(e.items)) {
			return false
		}
		next := e.size + types.ValueBytes(value) - types.ValueBytes(e.items[key.Int()-1])
		if limit > 0 && next > limit {
			return false
		}
		e.size = next
		e.items[key.Int()-1] = value
	case types.TYPE_MAP:
		return e.index.Put(key, value, vm.Builtins.MapValueLimitForTask(vm.Context))
	}
	return true
}

func (e *localEdit) joinString(part string) types.Value {
	if e.prepend {
		return types.NewStr(part).StrAppend(e.base)
	}
	return e.base.StrAppend(types.NewStr(part))
}

func (e *localEdit) freeze() types.Value {
	switch e.base.Type() {
	case types.TYPE_INT:
		return e.base
	case types.TYPE_STR:
		if e.size == 0 {
			return e.base
		}
		if e.prepend {
			return e.joinString(string(e.head[len(e.head)-e.size:]))
		}
		return e.joinString(e.tail.String())
	case types.TYPE_LIST:
		if e.appendList {
			return e.list.Freeze()
		}
		return types.NewList(e.items)
	}
	return e.index.Freeze()
}
