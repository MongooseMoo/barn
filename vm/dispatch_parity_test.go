package vm

import (
	"reflect"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/coverage"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// The dispatch fast path in executeLoop handles the hottest opcodes inline and
// falls through to Execute for everything else. Step drives Execute only, so
// running the same program both ways and comparing the observable end state
// (result, ticks, locals, operand stack) pins the two paths to each other.
//
// The corpus deliberately exercises every fast-path guard's negative branch:
// unbound variables, non-int arithmetic, float overflow, the MaxInt64 range
// end, object ranges, finalizable overwrites, and empty-stack shapes never
// appear in compiled code but are covered by the SP guards.
var dispatchParityCorpus = []struct {
	name string
	code string
}{
	{"int_loop", "x = 0; for i in [1..500]; x = x + i; endfor; return x;"},
	{"nested_loop", "c = 0; for i in [1..30]; for j in [1..30]; c = c + 1; endfor; endfor; return c;"},
	{"float_loop", "x = 0.0; for i in [1..200]; x = x + 1.5; endfor; return x;"},
	{"native_unary_call", "x = 0; for i in [1..500]; x = typeof(i); endfor; return {x, ticks_left()};"},
	{"small_unary_opcodes", `x = 0; for i in [1..500]; x = x + (i != 1) + (i <= 200) + (i >= 400) + !i + -i; endfor; return {x, ticks_left()};`},
	{"unary_builtin_calls", `x = toint("23") + length("界a") + length({1}) + typeof([]); return {x, ticks_left()};`},
	{"unary_builtin_errors", "return {`length(42) ! E_TYPE => 11', `toint({}) ! E_TYPE => 23'};"},
	{"list_and_duplicate", `a = {}; b = (a = {1}); return {a, b};`},
	{"return_through_finally", `try return 17; finally 0; endtry`},
	{"implicit_return", `x = 1;`},
	{"mixed_add_promotes_or_errors", "x = 1; return x + 2.5;"},
	{"string_add", `s = "a"; for i in [1..50]; s = s + "b"; endfor; return s;`},
	{"list_build", "l = {}; for i in [1..100]; l = {@l, i}; endfor; return l;"},
	{"list_index", "l = {1, 2, 3, 4, 5}; x = 0; for i in [1..100]; x = x + l[1 + (i % 5)]; endfor; return x;"},
	{"list_modulo_index_assignment", "l = {1, 2, 3, 4, 5}; x = 0; for i in [-20..20]; x = l[1 + (i % 5)]; endfor; return x;"},
	{"list_modulo_index_out_of_range", "l = {1}; x = l[1 + (3 % 5)]; return x;"},
	{"list_modulo_index_zero_divisor", "l = {1}; x = l[1 + (3 % 0)]; return x;"},
	{"while_loop", "i = 0; while (i < 100) i = i + 1; endwhile; return i;"},
	{"if_chain", "c = 0; for i in [1..20]; if (i % 2 == 0) c = c + 1; elseif (i > 5) c = c - 1; else c = c * 2; endif; endfor; return c;"},
	{"for_in_list", "s = 0; for x in ({1, 2, 3, 4, 5, 6}); s = s + x; endfor; return s;"},
	{"for_in_list_indexed", "s = 0; for x, k in ({10, 20, 30}); s = s + x + k; endfor; return s;"},
	{"for_in_map", `s = {}; for x in (["b" -> {2}, "a" -> {1}]); s = {@s, x}; endfor; return s;`},
	{"for_in_map_indexed", `s = {}; for x, k in (["b" -> 2, "a" -> 1]); s = {@s, {x, k}}; endfor; return s;`},
	{"for_in_duplicate_names", `s = {}; for x, x in ({10, 20, 30}); s = {@s, x}; endfor; return s;`},
	{"for_in_unicode_indexed", `s = {}; for x, k in ("a界😀"); s = {@s, {x, k}}; endfor; return s;`},
	{"unbound_var", "for i in [1..3]; x = y; endfor; return x;"},
	{"unbound_range_accumulator", "n = 1;; for Z in [0..n] t = t + x; endfor rett = 1;"},
	{"unbound_range_addend", "t = 1; for Z in [0..1] t = t + x; endfor"},
	{"int_plus_string_errors", `x = 1; for i in [1..3]; x = x + "a"; endfor; return x;`},
	{"float_overflow_errors", "x = 1.0e308; for i in [1..5]; x = x + x; endfor; return x;"},
	{"maxint_range_end", "c = 0; for i in [9223372036854775805..9223372036854775807]; c = c + 1; endfor; return c;"},
	{"object_range", "c = 0; for o in [#1..#5]; c = c + 1; endfor; return c;"},
	{"empty_range", "c = 0; for i in [5..1]; c = c + 1; endfor; return c;"},
	{"negative_step_via_sub", "x = 100; for i in [1..10]; x = x - i; endfor; return x;"},
	{"overwrite_list_local", "l = {1, 2}; for i in [1..20]; l = {i}; endfor; return l;"},
	{"nested_call_in_loop", "x = 0; for i in [1..50]; x = x + abs(-i); endfor; return x;"},
	{"break_continue", "c = 0; for i in [1..50]; if (i == 10) break; endif; if (i % 2) continue; endif; c = c + i; endfor; return c;"},
	{"try_in_loop", "c = 0; for i in [1..10]; try; c = c + i / (i - 5); except (E_DIV); c = c - 1; endtry; endfor; return c;"},
	{"return_in_loop", "for i in [1..100]; if (i == 42) return i; endif; endfor; return -1;"},
	{"comment_statements", `"one"; "two"; x = 1; "three"; return x;`},
	{"equality_types", `v = {1, 1.0, #1, E_TYPE, "a", "A", {1, "b"}, {1, "B"}, [1 -> 2], true}; r = {}; for a in (v) for b in (v) r = {@r, a == b, a != b}; endfor endfor return r;`},
	{"membership", "v = {1, 1.0, #1, E_TYPE, \"a\", {\"B\"}, [1 -> 2]}; r = {}; for a in ({@v, \"A\", {\"b\"}, 7, \"z\"}) r = {@r, a in v, a in {}, a in [\"k\" -> a]}; endfor return {r, \"b\" in \"abc\", `1 in 2 ! E_TYPE'};"},
	{"splice_operand", "x = {1, 2}; return {max(@x), {@x, 3}, `max(@3) ! E_TYPE'};"},
	{"catch_expressions", "r = {}; for i in [1..5] r = {@r, `1 / 0 ! E_DIV => i', `1 / 0 ! ANY', `1 / 0 ! E_TYPE, E_DIV => 2', `i ! E_DIV'}; endfor return r;"},
	{"catch_computed_codes", "c = {E_DIV}; r = {}; for i in [1..3] r = {@r, `1 / 0 ! @c => i'}; endfor return r;"},
	{"try_named_and_nested", `r = {}; try try x = 1 / 0; except (E_TYPE) r = 1; endtry except e (E_DIV, E_RANGE) r = {e[1], e[2]}; endtry return r;`},
	{"try_two_clauses", `try x = 1 / 0; except (E_TYPE) return 1; except e (ANY) return e[1]; endtry`},
	{"scatter", `r = {}; for v in ({{1, 2}, {3, 4}}) {a, b} = v; r = {@r, b, a}; endfor {a, ?b = 9, @c} = {1}; {d, ?e = 8, @f} = {1, 2, 3, 4}; {g} = {{5}}; return {r, a, b, c, d, e, f, g};`},
	{"scatter_value_and_repeat", `v = {1, 2}; x = ({a, a} = v); {v, b} = v; return {x, a, v, b};`},
	{"scatter_count_error", `v = {1}; {a, b} = v; return a;`},
	{"scatter_type_error", "a = 5; v = 1; x = `({a, b} = v) ! ANY'; return {x, a};"},
	{"loop_setup_reuse", `r = {}; for i in [1..3] for x in ({i, {i}}) for y in ({}) r = 0; endfor r = {@r, x}; endfor endfor for x in ("ab") r = {@r, x}; endfor return r;`},
	{"loop_over_scalar", `for x in (5) return 1; endfor return 2;`},
}

type parityState struct {
	flow   types.ControlFlow
	errc   types.ErrorCode
	val    types.Value
	ticks  int64
	locals []types.Value
	stack  []types.Value
}

func newParityVM(t *testing.T) (*VM, func(string) *bytecode.Program) {
	t.Helper()
	registry := BuildVMRegistry()
	store := dbstore.NewStore()
	compile := func(code string) *bytecode.Program {
		prog, diagnostics := registry.Compiler().CompileMOO([]string{code})
		if len(diagnostics) > 0 {
			t.Fatalf("compile failed: %v", diagnostics)
		}
		return prog
	}
	ctx := task.NewContext()
	ctx.Store = store
	ctx.TicksRemaining = 1 << 40
	m := NewVM(store, newTestSession(registry))
	m.Context = ctx
	// Parity programs (including the 1M-iteration benchmark workloads) must
	// finish under -race on a loaded runner, so neither budget is a limit.
	m.Task = task.NewState(1, types.ObjID(0), ctx.TicksRemaining, 3600)
	m.TickLimit = 1 << 40
	return m, compile
}

func snapshotLocals(m *VM, frame *StackFrame) []types.Value {
	if frame == nil {
		return nil
	}
	out := make([]types.Value, len(frame.Locals))
	copy(out, frame.Locals)
	return out
}

// runFast executes prog through Run (fast path + generic fallback).
func runFast(t *testing.T, code string) parityState {
	t.Helper()
	m, compile := newParityVM(t)
	prog := compile(code)
	var initial *StackFrame
	m.beginProgram(prog)
	initial = m.frame
	res := m.executeLoop()
	return parityState{
		flow:   res.Flow,
		errc:   res.Error,
		val:    res.Val,
		ticks:  m.Ticks,
		locals: snapshotLocals(m, initial),
		stack:  append([]types.Value(nil), m.Stack[:m.SP]...),
	}
}

// runStepped executes prog one Execute at a time, bypassing the fast path.
// Errors are reported as the raw error code at the point Step returns them;
// Run reports the same code after unwinding, unless the program catches it.
func runStepped(t *testing.T, code string) parityState {
	t.Helper()
	m, compile := newParityVM(t)
	prog := compile(code)
	m.beginProgram(prog)
	initial := m.frame
	for m.frame != nil {
		if err := m.Step(); err != nil {
			handled, exceptionValue := m.HandleError(err)
			if handled {
				continue
			}
			return parityState{
				flow:   types.FlowException,
				errc:   extractErrorCode(err),
				val:    exceptionValue,
				ticks:  m.Ticks,
				locals: snapshotLocals(m, initial),
				stack:  append([]types.Value(nil), m.Stack[:m.SP]...),
			}
		}
		if m.yielded {
			t.Fatalf("parity corpus must not yield")
		}
	}
	st := parityState{flow: types.FlowReturn, ticks: m.Ticks, locals: snapshotLocals(m, initial)}
	if m.SP > 0 {
		st.val = m.Pop()
	} else {
		st.val = types.NewInt(0)
	}
	st.stack = append([]types.Value(nil), m.Stack[:m.SP]...)
	return st
}

func TestDispatchFastPathParity(t *testing.T) {
	for _, c := range dispatchParityCorpus {
		t.Run(c.name, func(t *testing.T) {
			fast := runFast(t, c.code)
			slow := runStepped(t, c.code)
			if fast.flow != slow.flow || fast.errc != slow.errc {
				t.Fatalf("flow/error differ: fast=%v/%v slow=%v/%v", fast.flow, fast.errc, slow.flow, slow.errc)
			}
			if fast.flow == types.FlowReturn && !fast.val.Equal(slow.val) {
				t.Fatalf("result differs: fast=%v slow=%v", fast.val, slow.val)
			}
			if fast.ticks != slow.ticks {
				t.Fatalf("ticks differ: fast=%d slow=%d", fast.ticks, slow.ticks)
			}
			if len(fast.locals) != len(slow.locals) {
				t.Fatalf("local count differs: %d vs %d", len(fast.locals), len(slow.locals))
			}
			for i := range fast.locals {
				if fast.locals[i].IsUnbound() != slow.locals[i].IsUnbound() ||
					(!fast.locals[i].IsUnbound() && !fast.locals[i].Equal(slow.locals[i])) {
					t.Fatalf("local %d differs: fast=%v slow=%v", i, fast.locals[i], slow.locals[i])
				}
			}
			if len(fast.stack) != len(slow.stack) {
				t.Fatalf("operand stack depth differs: %d vs %d", len(fast.stack), len(slow.stack))
			}
		})
	}
}

func BenchmarkDispatchCommonOpcodes(b *testing.B) {
	runVMBench(b, []struct{ name, code string }{
		{"int_loop", `x = 0; for i in [1..20000]; x = x + i; endfor; return x;`},
		{"literals", `i=0; while(i<20000) a=-10; b=0; c=143; d=144; e=-11; i=i+1; endwhile return a+b+c+d+e;`},
		{"scalar_ops", `x = 0; for i in [1..20000]; x = x + (i != 1) + (i <= 8000) + (i >= 16000) + !i + -i; endfor; return x;`},
		{"compiled_typeof", `x = 0; for i in [1..20000]; x = x + typeof(i); endfor; return x;`},
		{"length_and_toint", `x = 0; for i in [1..20000]; x = x + length("abc") + toint(i); endfor; return x;`},
		{"empty_and_singleton", `for i in [1..20000]; x = {}; y = {i}; endfor; return {x, y};`},
	})
}

func TestForListLoadReleasesPreviousLoopValue(t *testing.T) {
	for _, fast := range []bool{false, true} {
		name := "generic"
		if fast {
			name = "fast"
		}
		t.Run(name, func(t *testing.T) {
			store := dbstore.NewStore()
			if err := store.Add(testObject(4, true)); err != nil {
				t.Fatalf("add anonymous object: %v", err)
			}

			code := []byte{byte(bytecode.OP_FOR_LIST_LOAD), 0, 1, 2, 3}
			frame := &StackFrame{
				Program: &bytecode.Program{Code: code},
				Locals: []types.Value{
					types.NewList([]types.Value{types.NewInt(7)}),
					types.NewInt(1),
					types.NewAnon(4),
					types.NewInt(0),
				},
			}
			m := NewVM(store, newTestSession(BuildVMRegistry()))
			m.Frames = []*StackFrame{frame}
			m.frame = frame

			if fast {
				if !m.fastForListLoad(frame, code, 0) {
					t.Fatal("fastForListLoad rejected list iteration")
				}
			} else {
				frame.IP = 1
				if err := m.Execute(bytecode.OP_FOR_LIST_LOAD); err != nil {
					t.Fatalf("Execute(OP_FOR_LIST_LOAD): %v", err)
				}
			}

			if got := frame.Locals[2]; !got.Equal(types.NewInt(7)) {
				t.Fatalf("loop value = %v, want 7", got)
			}
			if len(m.PendingFinalizations) != 1 || !m.PendingFinalizations[0].Equal(types.NewAnon(4)) {
				t.Fatalf("pending finalizations = %v, want {*anonymous* #4}", m.PendingFinalizations)
			}
		})
	}
}

func TestForListLoadKVReleasesBothPreviousLoopValues(t *testing.T) {
	store := dbstore.NewStore()
	for _, id := range []types.ObjID{4, 5} {
		if err := store.Add(testObject(id, true)); err != nil {
			t.Fatalf("add anonymous object %d: %v", id, err)
		}
	}

	frame := &StackFrame{
		Program: &bytecode.Program{Code: []byte{byte(bytecode.OP_FOR_LIST_LOAD_KV), 0, 1, 2, 3}},
		Locals: []types.Value{
			types.NewList([]types.Value{types.NewList([]types.Value{types.NewInt(7), types.NewInt(1)})}),
			types.NewInt(1),
			types.NewAnon(4),
			types.NewAnon(5),
		},
		IP: 1,
	}
	m := NewVM(store, newTestSession(BuildVMRegistry()))
	m.Frames = []*StackFrame{frame}
	m.frame = frame

	if err := m.Execute(bytecode.OP_FOR_LIST_LOAD_KV); err != nil {
		t.Fatalf("Execute(OP_FOR_LIST_LOAD_KV): %v", err)
	}
	if got := frame.Locals[2]; !got.Equal(types.NewInt(7)) {
		t.Fatalf("loop value = %v, want 7", got)
	}
	if got := frame.Locals[3]; !got.Equal(types.NewInt(1)) {
		t.Fatalf("loop index = %v, want 1", got)
	}
	if len(m.PendingFinalizations) != 2 ||
		!m.PendingFinalizations[0].Equal(types.NewAnon(4)) ||
		!m.PendingFinalizations[1].Equal(types.NewAnon(5)) {
		t.Fatalf("pending finalizations = %v, want anonymous objects 4 and 5", m.PendingFinalizations)
	}
}

// The fast-path back-edges charge ticks and enforce the limit themselves;
// the raise must land on the exact tick and leave the loop variable where the
// generic path would.
func TestDispatchFastPathTickLimitExact(t *testing.T) {
	for _, c := range []struct {
		name  string
		code  string
		limit int64
	}{
		{"for_range", "c = 0; for i in [1..1000]; c = c + 1; endfor; return c;", 100},
		{"while", "i = 0; while (i < 1000) i = i + 1; endwhile; return i;", 100},
		{"native_unary", "return typeof(1);", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, compile := newParityVM(t)
			m.TickLimit = c.limit
			m.Context.TicksRemaining = c.limit
			res := m.Run(compile(c.code))
			if res.Flow != types.FlowException || res.Error != types.E_MAXREC {
				t.Fatalf("expected E_MAXREC, got %v/%v", res.Flow, res.Error)
			}
			if m.Ticks != c.limit {
				t.Fatalf("raised at tick %d, want exactly %d", m.Ticks, c.limit)
			}
			if m.Context.TicksRemaining != 0 {
				t.Fatalf("context TicksRemaining = %d, want 0", m.Context.TicksRemaining)
			}
		})
	}
}

// Line coverage sends every instruction to the generic path of the same loop,
// which tests the tick budget too, so stopping at every tick pins where each
// fast path charges and what it has done by then.
func TestDispatchFastPathStopsAtEveryTick(t *testing.T) {
	run := func(t *testing.T, code string, limit int64, generic bool) (types.Result, *VM, *StackFrame) {
		m, compile := newParityVM(t)
		prog := compile(code)
		m.TickLimit = limit
		if generic {
			m.Context.Coverage = new(coverage.Recording)
		}
		m.beginProgram(prog)
		frame := m.frame
		return m.executeLoop(), m, frame
	}
	for _, c := range dispatchParityCorpus {
		_, whole, _ := run(t, c.code, 1<<40, true)
		if whole.Ticks > 300 {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			for limit := int64(1); limit <= whole.Ticks+1; limit++ {
				fast, fastVM, fastFrame := run(t, c.code, limit, false)
				slow, slowVM, slowFrame := run(t, c.code, limit, true)
				if fast.Flow != slow.Flow || fast.Error != slow.Error || fast.Reason != slow.Reason || fast.Val.String() != slow.Val.String() {
					t.Fatalf("limit %d: result differs: fast=%+v slow=%+v", limit, fast, slow)
				}
				if fastVM.Ticks != slowVM.Ticks || fastVM.SP != slowVM.SP || len(fastVM.Frames) != len(slowVM.Frames) {
					t.Fatalf("limit %d: ticks, stack or frames differ: fast=%d/%d/%d slow=%d/%d/%d", limit,
						fastVM.Ticks, fastVM.SP, len(fastVM.Frames), slowVM.Ticks, slowVM.SP, len(slowVM.Frames))
				}
				if fastFrame.IP != slowFrame.IP || !reflect.DeepEqual(fastFrame.ExceptStack, slowFrame.ExceptStack) {
					t.Fatalf("limit %d: stopped at %d with handlers %v, want %d with %v", limit,
						fastFrame.IP, fastFrame.ExceptStack, slowFrame.IP, slowFrame.ExceptStack)
				}
				for i := range fastFrame.Locals {
					if fastFrame.Locals[i].String() != slowFrame.Locals[i].String() {
						t.Fatalf("limit %d: local %d = %v, want %v", limit, i, fastFrame.Locals[i], slowFrame.Locals[i])
					}
				}
			}
		})
	}
}
