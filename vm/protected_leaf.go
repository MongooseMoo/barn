package vm

import (
	"math"
	"sync/atomic"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

// A protected builtin runs its #0:bf_<name> verb. The usual one looks at its
// arguments, then returns what the real builtin says about them. Its frame
// costs more than its work, and nothing it does can see the frame, so such a
// verb is evaluated from the caller's operands instead.
//
// Until RETURN all work is private. Each step's ticks are charged before it
// runs, as the interpreter charges them, and an error, a tick checkpoint, an
// exhausted budget or an instruction without a step declines: the ordinary
// frame then starts at PC zero with the original arguments and tick balance.
// It repeats only reads the declined attempt already made, so the
// transaction's marks are exactly the ordinary run's.

const (
	wsDecline     uint8 = iota
	wsTicks             // charge only
	wsPush              // push value
	wsArg               // push args[a]
	wsGet               // push local a
	wsSet               // pop into local a
	wsNoArgs            // push whether args is empty
	wsDup               // push the top operand again
	wsPop               // drop the top operand
	wsEqual             // pop two ints, push whether they are equal
	wsNotEqual          // pop two ints, push whether they differ
	wsPower             // pop a number and an int, push the first to the power of the second
	wsJump              // go to next
	wsJumpIfFalse       // pop; go to next if false
	wsUnary             // call builtin id's scalar form on the top operand
	wsCall              // call builtin id with a operands
	wsForward           // call builtin id with the wrapper's own arguments
	wsReturn            // pop and return
)

type wrapperStep struct {
	kind  uint8
	a     uint8
	next  uint8
	ticks int64
	id    int
	pc    int // the call's operand end, its builtin site
	value types.Value
}

const (
	maxWrapperSteps  = 64
	maxWrapperLocals = 16
	maxWrapperStack  = 6
)

// wrapperPlan is program translated to steps. steps is nil when no path from
// the entry reaches a RETURN without declining.
type wrapperPlan struct {
	program *bytecode.Program
	steps   []wrapperStep
}

// protectedSite is a protected builtin's call site and its wrapper's plan.
type protectedSite struct {
	call verbCallSite
	plan atomic.Pointer[wrapperPlan]
}

func protectedSiteIn(slot *atomic.Value) *protectedSite {
	if site, ok := slot.Load().(*protectedSite); ok {
		return site
	}
	fresh := &protectedSite{call: verbCallSite{lookup: dbstore.NewVerbCallSite()}}
	if slot.CompareAndSwap(nil, fresh) {
		return fresh
	}
	return slot.Load().(*protectedSite)
}

// framelessWrapper evaluates the wrapper verb, already looked up on #0, or
// answers false with nothing changed.
func (vm *VM) framelessWrapper(site *protectedSite, verb *dbstore.VerbView, name string, args []types.Value) (types.Value, bool) {
	registry := vm.Builtins.Registry()
	program := site.call.cached(registry.Compiler(), verb.CodeKey)
	if program == nil {
		return types.None, false
	}
	plan := site.plan.Load()
	if plan == nil || plan.program != program {
		plan = &wrapperPlan{program: program, steps: planWrapper(program, vm)}
		site.plan.Store(plan)
	}
	ctx, frame := vm.Context, vm.CurrentFrame()
	// The conditions leafReturn's callers ask for, and nothing recording what
	// a frame does: coverage, tracing, a replay tape, the conflict census.
	if plan.steps == nil || vm.Store == nil || vm.builtinExec == nil || frame == nil || frame.commandSource == nil ||
		ctx.ThisValue.CouldHoldFinalizable() || frame.ThisValue.CouldHoldFinalizable() ||
		ctx.Coverage != nil || ctx.ReplayTape != nil || ctx.BuiltinTicksConsumed != 0 || ctx.ConflictRetryRequested ||
		trace.IsEnabled() || vm.Store.ConflictCensusTracking() || vm.checkFrameLimit() != nil {
		return types.None, false
	}
	for i := range args {
		if args[i].MayHoldFinalizable() {
			return types.None, false
		}
	}
	// The reads an activation makes before its first instruction.
	if !ctx.StoreTxn.Valid(0) {
		return types.None, false
	}
	vm.playerForVerbCall(frame)

	thisObj, thisValue, caller, programmer := ctx.ThisObj, ctx.ThisValue, ctx.Verb, ctx.Programmer
	ctx.ThisObj, ctx.ThisValue, ctx.Verb, ctx.Programmer = 0, types.None, name, verb.Owner
	value, ticks, ok := vm.runWrapper(plan, args)
	ctx.ThisObj, ctx.ThisValue, ctx.Verb, ctx.Programmer = thisObj, thisValue, caller, programmer
	if ok {
		vm.Ticks = ticks
	}
	return value, ok
}

// runWrapper keeps its locals and operands above the borrowed arguments, in
// stack slots no frame owns.
func (vm *VM) runWrapper(plan *wrapperPlan, args []types.Value) (types.Value, int64, bool) {
	base := vm.SP + len(args)
	operands := base + plan.program.NumLocals
	if grow := operands + maxWrapperStack - len(vm.Stack); grow > 0 {
		vm.Stack = append(vm.Stack, make([]types.Value, grow)...)
	}
	locals := vm.Stack[base:operands]
	stack := vm.Stack[operands : operands+maxWrapperStack]
	execution := vm.builtinExec
	var bound uint32
	sp, ticks := 0, vm.Ticks
	for i := 0; ; {
		s := &plan.steps[i]
		i++
		if s.ticks != 0 {
			ticks += s.ticks
			if ticks >= vm.TickLimit || ticks>>10 != vm.Ticks>>10 {
				return types.None, 0, false
			}
		}
		switch s.kind {
		case wsTicks:
		case wsPush:
			stack[sp] = s.value
			sp++
		case wsArg:
			if int(s.a) > len(args) {
				return types.None, 0, false
			}
			stack[sp] = args[s.a-1]
			sp++
		case wsGet:
			if bound&(1<<s.a) == 0 {
				return types.None, 0, false
			}
			stack[sp] = locals[s.a]
			sp++
		case wsSet:
			sp--
			locals[s.a] = stack[sp]
			bound |= 1 << s.a
		case wsNoArgs:
			stack[sp] = types.NewInt(boolInt(len(args) == 0))
			sp++
		case wsDup:
			stack[sp] = stack[sp-1]
			sp++
		case wsPop:
			sp--
		case wsEqual, wsNotEqual:
			a, b := stack[sp-2], stack[sp-1]
			if a.Type() != types.TYPE_INT || b.Type() != types.TYPE_INT {
				return types.None, 0, false
			}
			sp--
			stack[sp-1] = types.NewInt(boolInt((a.Int() == b.Int()) == (s.kind == wsEqual)))
		case wsPower:
			a, b := stack[sp-2], stack[sp-1]
			if b.Type() != types.TYPE_INT {
				return types.None, 0, false
			}
			sp--
			if a.Type() == types.TYPE_FLOAT {
				value := builtins.FloatPower(a.Float(), float64(b.Int()))
				if value == 0 || math.IsNaN(value) || math.IsInf(value, 0) {
					return types.None, 0, false
				}
				stack[sp-1] = types.NewFloat(value)
				continue
			}
			if a.Type() != types.TYPE_INT {
				return types.None, 0, false
			}
			value, ok := intBinary(fkPow, a.Int(), b.Int())
			if !ok {
				return types.None, 0, false
			}
			stack[sp-1] = types.NewInt(value)
		case wsJump:
			i = int(s.next)
		case wsJumpIfFalse:
			sp--
			if !stack[sp].Truthy() {
				i = int(s.next)
			}
		case wsUnary:
			value, ok := vm.Builtins.TryUnaryWithExecution(s.id, vm.Context, stack[sp-1], nil)
			if !ok {
				return types.None, 0, false
			}
			stack[sp-1] = value
		case wsCall, wsForward:
			params := args
			if s.kind == wsCall {
				sp -= int(s.a)
				params = stack[sp : sp+int(s.a)]
				if len(params) >= 2 && vm.checkArgList(params) != nil {
					return types.None, 0, false
				}
			}
			execution.SetBuiltinSite(plan.program, s.pc)
			fn := vm.Builtins.ReadyBuiltin(s.id, execution, params)
			if fn == nil {
				return types.None, 0, false
			}
			result := fn(execution, params)
			if result.Flow != types.FlowNormal || result.Val.IsNone() || result.Val.MayHoldFinalizable() ||
				vm.Context.ConflictRetryRequested {
				return types.None, 0, false
			}
			stack[sp] = result.Val
			sp++
		case wsReturn:
			return stack[sp-1], ticks, true
		default:
			return types.None, 0, false
		}
	}
}

// wrapperPlanner translates the instructions reachable from the entry. Only
// forward jumps are taken, so every plan ends.
type wrapperPlanner struct {
	program  *bytecode.Program
	vm       *VM
	steps    []wrapperStep
	returns  bool
	overflow bool
}

func planWrapper(p *bytecode.Program, vm *VM) []wrapperStep {
	if p.NumLocals > maxWrapperLocals || !vm.Builtins.Registry().Compiler().Accepts(p) {
		return nil
	}
	planner := wrapperPlanner{program: p, vm: vm}
	planner.path(0, 0)
	if !planner.returns || planner.overflow {
		return nil
	}
	return planner.steps
}

func (w *wrapperPlanner) emit(s wrapperStep) int {
	if len(w.steps) >= maxWrapperSteps {
		w.overflow = true
		return 0
	}
	w.steps = append(w.steps, s)
	return len(w.steps) - 1
}

// charge returns the PC past an OP_TICKS prefix at ip, if there is one, and
// the ticks the instruction there costs.
func (w *wrapperPlanner) charge(ip int) (int, int64) {
	code := w.program.Code
	if op := bytecode.OpCode(code[ip]); op != bytecode.OP_TICKS {
		return ip, bytecode.InstructionTicks(op, code, ip)
	}
	return ip + 2, bytecode.PrefixTicks(code[ip+1])
}

// local reports whether slot is an ordinary variable: not one the activation
// binds, whose value a step would have to track.
func (w *wrapperPlanner) local(slot byte) bool {
	s := &w.program.BuiltinSlots
	switch int(slot) + 1 {
	case s.This, s.Player, s.Caller, s.Verb, s.Args, s.Argstr, s.Dobjstr, s.Iobjstr, s.Prepstr, s.Dobj, s.Iobj:
		return false
	}
	for _, constant := range s.TypeConstants {
		if constant.Slot == int(slot)+1 {
			return false
		}
	}
	return true
}

// path emits the steps from ip with depth operands on the stack, following
// both sides of a branch. A side that joins the other repeats its steps.
func (w *wrapperPlanner) path(ip, depth int) {
	code := w.program.Code
	for !w.overflow {
		if depth >= maxWrapperStack {
			w.emit(wrapperStep{kind: wsDecline})
			return
		}
		at, ticks := w.charge(ip)
		op := bytecode.OpCode(code[at])
		step := wrapperStep{ticks: ticks}
		ip = at + bytecode.InstructionLength(code, at)
		switch {
		case bytecode.IsImmediateInt(op):
			step.kind, step.value = wsPush, types.NewInt(int64(bytecode.GetImmediateValue(op)))
			depth++
		case op == bytecode.OP_PUSH:
			step.kind, step.value = wsPush, w.program.Constants[code[at+1]]
			depth++
		case op == bytecode.OP_GET_VAR && int(code[at+1])+1 == w.program.BuiltinSlots.Args:
			var next int
			step, next, depth = w.arguments(step, ip, depth)
			ip = next
		case op == bytecode.OP_GET_VAR:
			step = w.variable(step, code[at+1])
			depth++
		case (op == bytecode.OP_SET_VAR || op == bytecode.OP_SET_LOCAL) && depth > 0 && w.local(code[at+1]):
			step.kind, step.a = wsSet, code[at+1]
			depth--
		case op == bytecode.OP_POP && depth > 0:
			step.kind = wsPop
			depth--
		case op == bytecode.OP_DUP && depth > 0:
			step.kind = wsDup
			depth++
		case op == bytecode.OP_POW && depth > 1:
			step.kind = wsPower
			depth--
		case (op == bytecode.OP_EQ || op == bytecode.OP_NE) && depth > 1:
			step.kind = wsEqual
			if op == bytecode.OP_NE {
				step.kind = wsNotEqual
			}
			depth--
		case op == bytecode.OP_TRY_EXCEPT || op == bytecode.OP_TRY_EXCEPT_WIDE || op == bytecode.OP_TRY_EXCEPT_LOCAL_WIDE ||
			op == bytecode.OP_END_EXCEPT:
			// An error declines, so its handlers never run here.
			step.kind = wsTicks
		case op == bytecode.OP_JUMP_WIDE:
			ip += wideOperand(code, at+1)
			step.kind = wsTicks
		case op == bytecode.OP_JUMP_IF_FALSE_WIDE && depth > 0:
			depth--
			step.kind = wsJumpIfFalse
			branch := w.emit(step)
			w.path(ip, depth)
			if w.overflow {
				return
			}
			w.steps[branch].next = uint8(len(w.steps))
			ip += wideOperand(code, at+1)
			continue
		case op == bytecode.OP_CALL_BUILTIN && code[at+2] != 0xFF && int(code[at+2]) <= depth &&
			w.vm.Builtins.Registry().FramelessByID(int(code[at+1])):
			step.kind, step.id, step.a, step.pc = wsCall, int(code[at+1]), code[at+2], ip
			if step.a == 1 && w.vm.Builtins.HasUnaryValue(code[at+1]) {
				step.kind = wsUnary
			}
			depth += 1 - int(step.a)
		case op == bytecode.OP_RETURN && depth > 0:
			step.kind = wsReturn
			w.returns = true
		case op == bytecode.OP_RETURN_NONE:
			step.kind, step.value = wsPush, types.NewInt(0)
			w.emit(step)
			step = wrapperStep{kind: wsReturn}
			w.returns = true
		default:
			step = wrapperStep{kind: wsDecline}
		}
		w.emit(step)
		if step.kind == wsReturn || step.kind == wsDecline {
			return
		}
	}
}

// variable reads a type constant or an ordinary local.
func (w *wrapperPlanner) variable(step wrapperStep, slot byte) wrapperStep {
	for _, constant := range w.program.BuiltinSlots.TypeConstants {
		if constant.Slot == int(slot)+1 {
			step.kind, step.value = wsPush, constant.Value
			return step
		}
	}
	if !w.local(slot) {
		return wrapperStep{kind: wsDecline}
	}
	step.kind, step.a = wsGet, slot
	return step
}

// arguments translates the three uses of args that need no list: args[N],
// !args, and builtin(@args). ip follows the GET_VAR.
func (w *wrapperPlanner) arguments(step wrapperStep, ip, depth int) (wrapperStep, int, int) {
	code := w.program.Code
	decline := wrapperStep{kind: wsDecline}
	at, ticks := w.charge(ip)
	op := bytecode.OpCode(code[at])
	step.ticks += ticks
	next := at + bytecode.InstructionLength(code, at)
	switch {
	case bytecode.IsImmediateInt(op) && bytecode.GetImmediateValue(op) > 0:
		index, ticks := w.charge(next)
		if bytecode.OpCode(code[index]) != bytecode.OP_INDEX {
			return decline, ip, depth
		}
		step.kind, step.a = wsArg, uint8(bytecode.GetImmediateValue(op))
		step.ticks += ticks
		return step, index + 1, depth + 1
	case op == bytecode.OP_NOT:
		step.kind = wsNoArgs
		return step, next, depth + 1
	case op == bytecode.OP_SPLICE:
		call, ticks := w.charge(next)
		if bytecode.OpCode(code[call]) != bytecode.OP_CALL_BUILTIN || code[call+2] != 0xFF ||
			!w.vm.Builtins.Registry().FramelessByID(int(code[call+1])) {
			return decline, ip, depth
		}
		step.kind, step.id, step.pc = wsForward, int(code[call+1]), call+3
		step.ticks += ticks
		return step, step.pc, depth + 1
	}
	return decline, ip, depth
}
