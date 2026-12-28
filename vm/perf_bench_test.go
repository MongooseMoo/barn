package vm

// Micro-benchmarks for the VM hot loop, mirroring the bench/bench.py workloads
// used to compare barn against ToastStunt. Drives the VM directly (no socket) so
// profiles isolate interpreter cost from network/protocol.
//
//   go test ./vm -run=^$ -bench=BenchmarkVM -benchmem
//   go test ./vm -run=^$ -bench=BenchmarkVM/int_arith -cpuprofile=/tmp/cpu.prof -memprofile=/tmp/mem.prof
//   go tool pprof -top -nodecount=25 /tmp/cpu.prof

import (
	"os"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/replay"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

var vmBenchWorkloads = []struct {
	name string
	code string
}{
	{"int_arith_1M", "x = 0; for i in [1..1000000]; x = x + i; endfor; return x;"},
	{"float_arith_1M", "x = 0.0; for i in [1..1000000]; x = x + 1.5; endfor; return x;"},
	{"string_concat_10k", `s = ""; for i in [1..10000]; s = s + "x"; endfor; return length(s);`},
	{"list_append_10k", "l = {}; for i in [1..10000]; l = {@l, i}; endfor; return length(l);"},
	{"list_index_1M", "l = {}; for i in [1..1000]; l = {@l, i}; endfor; x = 0; for i in [1..1000000]; x = l[1 + (i % 1000)]; endfor; return x;"},
	// Indexed and range assignment to a variable, flat and nested.
	{"list_index_set_1M", "l = {0, 0, 0, 0, 0, 0, 0, 0, 0, 0}; for i in [1..1000000]; l[1 + (i % 10)] = i; endfor; return l[1];"},
	{"map_index_set_1M", "m = []; for i in [1..1000000]; m[i % 1000] = i; endfor; return length(m);"},
	{"list_range_set_1M", "l = {0, 0, 0}; for i in [1..1000000]; l[1..2] = {i, i}; endfor; return l[1];"},
	{"nested_index_set_1M", "l = {{0, 0}, {0, 0}}; for i in [1..1000000]; l[2][1] = i; endfor; return l[2][1];"},
	{"builtin_abs_200k", "x = 0; for i in [1..200000]; x = x + abs(-i); endfor; return x;"},
	{"builtin_two_args_200k", "m = [1 -> 2]; x = 0; for i in [1..200000]; x = x + maphaskey(m, i); endfor; return x;"},
	{"builtin_three_args_200k", "m = [1 -> 2]; c = 0; x = 0; for i in [1..200000]; x = x + maphaskey(m, i, c); endfor; return x;"},
	{"builtin_three_args_expr_200k", "m = [1 -> 2]; c = 0; x = 0; for i in [1..200000]; x = x + maphaskey(m, i, -c); endfor; return x;"},
	{"tostr_200k", "n = 0; for i in [1..200000]; n = n + length(tostr(i)); endfor; return n;"},
	{"nested_1k", "c = 0; for i in [1..1000]; for j in [1..1000]; c = c + 1; endfor; endfor; return c;"},
	// MOO has no list-range literal (the parser rejects {1..n}, as Toast does),
	// so build a 1000-element list and iterate it 1000 times.
	{"list_iter_1M", "l = {}; for i in [1..1000]; l = {@l, i}; endfor; s = 0; for k in [1..1000]; for x in (l); s = s + x; endfor; endfor; return s;"},
	{"while_lt_1M", "i = 0; while (i < 1000000) i = i + 1; endwhile; return i;"},
	{"if_chain_1M", "c = 0; for i in [1..1000000]; if (i % 2 == 0) c = c + 1; elseif (i > 500000) c = c - 1; else c = c * 2; endif; endfor; return c;"},
	// prop_access_1M mirrors bench_differ's workload; the next three split it
	// into its parts (builtin call alone, built-in property alone, defined
	// property alone) so a regression can be attributed.
	{"prop_access_1M", "n = #0; x = 0; for i in [1..1000000]; x = typeof(n.name); endfor; return x;"},
	{"typeof_1M", "x = 0; for i in [1..1000000]; x = typeof(i); endfor; return x;"},
	{"prop_name_1M", "n = #0; x = 0; for i in [1..1000000]; x = n.name; endfor; return x;"},
	{"prop_defined_1M", "n = #0; x = 0; for i in [1..1000000]; x = n.benchprop; endfor; return x;"},
	// The fixed cost of a builtin call: a zero-argument builtin that does
	// almost nothing, and a one-argument math builtin on a constant.
	{"task_id_1M", "x = 0; for i in [1..1000000]; x = task_id(); endfor; return x;"},
	{"sin_1M", "x = 0.0; for i in [1..1000000]; x = sin(0.5); endfor; return x;"},
	{"loop_1M", "x = 0; for i in [1..1000000]; x = i; endfor; return x;"},
	{"try_finally_1M", "for i in [1..1000000] try finally endtry endfor return i;"},
	// Statements verbs are full of, in while loops so that the interpreter, not
	// a register loop, runs them.
	{"comments_200k", `i = 0; while (i < 200000) i = i + 1; "one"; "two"; "three"; "four"; endwhile return i;`},
	{"object_equality_200k", "i = 0; a = #1; b = #2; while (i < 200000) i = i + 1; x = a == b; x = a != b; endwhile return x;"},
	{"tests_200k", "i = 0; a = #1; b = #2; x = 0; while (i < 200000) i = i + 1; if (a == b) x = 1; endif if (!b) x = 2; endif if (a != a) x = 3; endif endwhile return x;"},
	{"catch_200k", "i = 0; while (i < 200000) i = i + 1; x = `i ! E_PROPNF, E_INVIND'; endwhile return x;"},
	{"scatter_200k", "i = 0; v = {1, 2}; while (i < 200000) i = i + 1; {a, b} = v; endwhile return b;"},
	{"membership_200k", "i = 0; v = {#1, #2, #3}; while (i < 200000) i = i + 1; x = #3 in v; endwhile return x;"},
	{"splice_argument_200k", "i = 0; v = {1, 2}; while (i < 200000) i = i + 1; x = max(@v); endwhile return x;"},
	{"short_list_loop_200k", "i = 0; v = {#1, #2}; while (i < 200000) i = i + 1; for x in (v) endfor endwhile return x;"},
}

// vmMathBenchWorkloads call each math builtin 200k times on a float argument
// that steps across the builtin's domain; float_abs is the same loop with a
// builtin that does no arithmetic, so the difference is the function's cost.
var vmMathBenchWorkloads = []struct {
	name string
	code string
}{
	{"float_abs_200k", "y = -1.0; for i in [1..200000]; y = y + 0.0000099; x = abs(y); endfor; return x;"},
	{"exp_200k", "y = -700.0; for i in [1..200000]; y = y + 0.007; x = exp(y); endfor; return x;"},
	{"log_200k", "y = 0.001; for i in [1..200000]; y = y + 0.01; x = log(y); endfor; return x;"},
	{"log10_200k", "y = 0.001; for i in [1..200000]; y = y + 0.01; x = log10(y); endfor; return x;"},
	{"sin_200k", "y = 0.0; for i in [1..200000]; y = y + 0.0001; x = sin(y); endfor; return x;"},
	{"cos_200k", "y = 0.0; for i in [1..200000]; y = y + 0.0001; x = cos(y); endfor; return x;"},
	{"tan_200k", "y = 0.0; for i in [1..200000]; y = y + 0.0001; x = tan(y); endfor; return x;"},
	{"asin_200k", "y = -1.0; for i in [1..200000]; y = y + 0.0000099; x = asin(y); endfor; return x;"},
	{"acos_200k", "y = -1.0; for i in [1..200000]; y = y + 0.0000099; x = acos(y); endfor; return x;"},
}

// newBenchStore returns a store holding #0 with one defined property so the
// property workloads have something to read.
func newBenchStore(b *testing.B) *dbstore.Store {
	b.Helper()
	store := dbstore.NewStore()
	txn := store.DirectTxn()
	obj, errCode := txn.CreateObject(nil, 0)
	if errCode != types.E_NONE || obj != 0 {
		b.Fatalf("CreateObject = #%d, %v; want #0", obj, errCode)
	}
	if errCode := txn.SetObjectName(obj, "bench"); errCode != types.E_NONE {
		b.Fatalf("SetObjectName: %v", errCode)
	}
	if errCode := txn.DefineProperty(obj, "benchprop", dbstore.NewProperty(types.NewInt(42), 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
		b.Fatalf("DefineProperty: %v", errCode)
	}
	return store
}

func compileBench(b *testing.B, code string) (*bytecode.Program, *builtins.Registry) {
	b.Helper()
	registry := BuildVMRegistry()
	prog, diagnostics := registry.Compiler().CompileMOO([]string{code})
	if len(diagnostics) > 0 {
		b.Fatalf("compile failed: %v", diagnostics)
	}
	return prog, registry
}

func BenchmarkVM(b *testing.B) { runVMBench(b, vmBenchWorkloads) }

// BenchmarkVMMath times the math builtins through the VM.
func BenchmarkVMMath(b *testing.B) { runVMBench(b, vmMathBenchWorkloads) }

func runVMBench(b *testing.B, workloads []struct{ name, code string }) {
	traceReplay := os.Getenv("BARN_VM_BENCH_REPLAY_CAPTURE") == "1"
	for _, w := range workloads {
		w := w
		b.Run(w.name, func(b *testing.B) {
			prog, registry := compileBench(b, w.code)
			store := newBenchStore(b)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ctx := task.NewContext()
				ctx.Store = store
				if traceReplay {
					ctx.StoreTxn = store.BeginSnapshot(0)
					ctx.StoreTxn.TraceReplayReads(nil)
					ctx.ReplayTape = new(replay.Tape)
				}
				ctx.TicksRemaining = 1 << 60
				m := NewVM(store, newTestSession(registry))
				m.Context = ctx
				// Measure the whole operation even when a large holdout takes
				// more than the ordinary short foreground budget.
				m.Task = task.NewState(1, types.ObjID(0), ctx.TicksRemaining, 30)
				m.TickLimit = 1 << 60
				res := m.Run(prog)
				if traceReplay {
					ctx.StoreTxn.Release()
				}
				if res.Flow == types.FlowException {
					b.Fatalf("%s raised: %v", w.name, res.Error)
				}
			}
		})
	}
}
