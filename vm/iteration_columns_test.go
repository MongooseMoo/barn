package vm

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestLazyStringLoopOriginalBytesAndPositions(t *testing.T) {
	input := "aé\xff界🙂"
	for _, tc := range []struct {
		name, bindings, appendResult string
	}{
		{"value", "ch", "out = {@out, ch};"},
		{"indexed", "ch, i", "out = {@out, {ch, i}}; i = 99;"},
		{"duplicate", "i, i", "out = {@out, i}; i = 99;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := BuildVMRegistry()
			source := fmt.Sprintf("s = args[1]; out = {}; for %s in (s) s[1..$] = \"x\"; %s continue; endfor return out;", tc.bindings, tc.appendResult)
			program, diagnostics := registry.Compiler().CompileMOO([]string{source})
			if len(diagnostics) != 0 {
				t.Fatal(diagnostics)
			}
			m := NewVM(dbstore.NewStore(), newTestSession(registry))
			result := m.RunWithVerbContext(program, 0, 0, 0, "iterate", 0, []types.Value{types.NewStr(input)})
			if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_LIST || result.Val.Len() != 5 {
				t.Fatalf("result = %+v", result)
			}
			for i, want := range []string{"a", "é", "\xff", "界", "🙂"} {
				value := result.Val.Get(i + 1)
				switch tc.name {
				case "indexed":
					if value.Get(2).Int() != int64(i+1) {
						t.Fatalf("position %d: %v", i+1, value)
					}
					value = value.Get(1)
				case "duplicate":
					if value.Type() != types.TYPE_INT || value.Int() != int64(i+1) {
						t.Fatalf("position %d: %v", i+1, value)
					}
					continue
				}
				if value.Type() != types.TYPE_STR || value.Str() != want {
					t.Fatalf("position %d: got %q, want %q", i+1, value, want)
				}
			}
		})
	}
}

func TestLazyStringLoopSurvivesCheckpoint(t *testing.T) {
	source := `s = "éa界"; out = {}; for ch, i in (s) s = ""; suspend(0); out = {@out, {ch, i}}; endfor return out;`
	checkLazyLoopCheckpoint(t, source)
}

func checkLazyLoopCheckpoint(t *testing.T, source string) {
	t.Helper()
	for _, tc := range []struct {
		name       string
		checkpoint checkpointFunc
	}{
		{"Barn", checkpointSuspendedVMInBarnForm},
		{"native", checkpointSuspendedVM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			difference, skip := checkpointResumeDifference(t, source, tc.checkpoint, sourceFuzzTicks, false)
			if difference != "" || skip != "" {
				t.Fatalf("difference %q, skip %q; want neither", difference, skip)
			}
		})
	}
}

func BenchmarkStringLoop(b *testing.B) {
	for _, tc := range []struct{ name, code string }{
		{"first", "for ch in (args[1]) return ch; endfor return 0;"},
		{"first_indexed", "for ch, i in (args[1]) return ch; endfor return 0;"},
		{"full", "for ch in (args[1]) endfor return ch;"},
		{"full_indexed", "for ch, i in (args[1]) endfor return ch;"},
		{"direct", "return args[1][1];"},
	} {
		for _, size := range []int{64, 4096, 65536} {
			b.Run(fmt.Sprintf("%s/%d", tc.name, size), func(b *testing.B) {
				program, registry := compileBench(b, tc.code)
				store := newBenchStore(b)
				args := []types.Value{types.NewStr(strings.Repeat("a", size))}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					m := NewVM(store, newTestSession(registry))
					m.Context = task.NewContext()
					m.Context.TicksRemaining = 1 << 30
					m.TickLimit = 1 << 30
					result := m.RunWithVerbContext(program, 0, 0, 0, "iter", 0, args)
					if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_STR || result.Val.Str() != "a" {
						b.Fatalf("result = %+v", result)
					}
				}
			})
		}
	}
}

func BenchmarkMapLoop(b *testing.B) {
	for _, tc := range []struct {
		name, binding, exit string
		loops, want         int
	}{
		{"break", "v", "break;", 10000, 10000},
		{"full", "v", "", 30, 30 * 3000 * 3001 / 2},
		{"indexed", "v, k", "", 30, 30 * 3000 * 3001 / 2},
	} {
		b.Run(tc.name, func(b *testing.B) {
			// Include construction and the first ordered lookup, as in #2420.
			source := fmt.Sprintf(`m = [];
for i in [1..3000]
  m[i] = i;
endfor
x = 0;
for i in [1..%d]
  for %s in (m)
    x = x + v;
    %s
  endfor
endfor
return x;`, tc.loops, tc.binding, tc.exit)
			program, registry := compileBench(b, source)
			store := newBenchStore(b)
			b.ReportAllocs()
			for b.Loop() {
				m := NewVM(store, newTestSession(registry))
				m.Context = task.NewContext()
				m.Context.TicksRemaining = 1 << 30
				m.TickLimit = 1 << 30
				result := m.Run(program)
				if result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(int64(tc.want))) {
					b.Fatalf("result = %+v, want %d", result, tc.want)
				}
			}
		})
	}
}

func TestLazyMapLoopSurvivesCheckpoint(t *testing.T) {
	source := `m = ["c" -> 3, "a" -> 1, "b" -> 2]; out = {};
for v, k in (m)
  m = [];
  suspend(0);
  out = {@out, {k, v}};
endfor
return out;`
	checkLazyLoopCheckpoint(t, source)
}

func TestLazyMapLoopNestedSnapshots(t *testing.T) {
	registry := BuildVMRegistry()
	program, diagnostics := registry.Compiler().CompileMOO([]string{
		"m = [3 -> 30, 1 -> 10, 2 -> 20]; out = {};",
		"for v, k in (m)",
		"  m[1] = k;",
		"  for x in (m) out = {@out, {k, v, x}}; break; endfor",
		"endfor",
		"return out;",
	})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	result := NewVM(dbstore.NewStore(), newTestSession(registry)).Run(program)
	if result.Flow != types.FlowReturn || result.Val.String() != "{{1, 10, 1}, {2, 20, 2}, {3, 30, 3}}" {
		t.Fatalf("nested map result = %+v", result)
	}
}

func TestValueOnlyMapIterationRetainsKeyRoots(t *testing.T) {
	key := types.NewWaif(0, 0)
	input := types.NewMap([][2]types.Value{{key, types.NewInt(7)}})
	registry := BuildVMRegistry()
	program, diagnostics := registry.Compiler().CompileMOO([]string{
		"source = args[1]; args = {}; for value in (source) source = []; suspend(); endfor return 0;",
	})
	if len(diagnostics) > 0 {
		t.Fatal(diagnostics)
	}
	store := dbstore.NewStore()
	ctx := task.NewContext()
	ctx.Store = store
	m := NewVM(store, newTestSessionWithTaskManager(registry))
	m.Context = ctx
	m.Task = task.NewState(1, 0, ctx.TicksRemaining, 1)
	result := m.RunWithVerbContext(program, 0, 0, 0, "roots", 0, []types.Value{input})
	if result.Flow != types.FlowSuspend {
		t.Fatalf("result = %+v", result)
	}
	frame := m.CurrentFrame()
	if frame == nil {
		t.Fatal("no active frame")
	}
	roots := types.NewWaifSet(nil)
	// Inspect the hidden iteration state itself, excluding the original args.
	heldMap := false
	for _, value := range frame.Locals[len(program.VarNames):] {
		heldMap = heldMap || types.SameMapValue(value, input)
		roots.AddReachable(value, true)
	}
	if !heldMap {
		t.Fatal("loop did not retain the original map in its hidden locals")
	}
	if roots.Len() != 1 || !roots.Values[0].Equal(key) {
		t.Fatalf("hidden iteration roots = %v, want map key", roots.Values)
	}
}

// Saved programs keep the earlier pair representation and instruction widths.
func TestPairIterationBytecodeStillExecutes(t *testing.T) {
	for _, input := range []types.Value{
		types.NewList([]types.Value{types.NewInt(7)}),
		types.NewMap([][2]types.Value{{types.NewInt(1), types.NewInt(7)}}),
	} {
		p := &bytecode.Program{NumLocals: 5, Constants: []types.Value{input}, Code: []byte{
			byte(bytecode.OP_PUSH), 0, byte(bytecode.OP_ITER_PREP), 1,
			byte(bytecode.OP_SET_LOCAL), 1, byte(bytecode.OP_SET_LOCAL), 0,
			byte(bytecode.OP_IMM_BASE) + byte(1-bytecode.OP_IMM_MIN), byte(bytecode.OP_SET_LOCAL), 2,
			byte(bytecode.OP_FOR_LIST_LOAD_KV), 0, 2, 3, 4,
			byte(bytecode.OP_GET_VAR), 3, byte(bytecode.OP_GET_VAR), 4,
			byte(bytecode.OP_MAKE_LIST), 2, byte(bytecode.OP_RETURN),
		}}
		if err := bytecode.VerifyProgram(p); err != nil {
			t.Fatal(err)
		}
		m := NewVM(dbstore.NewStore(), newTestSession(BuildVMRegistry()))
		result := m.Run(p)
		if result.Flow != types.FlowReturn || result.Val.String() != "{7, 1}" {
			t.Fatalf("saved bytecode result = %+v", result)
		}
	}
}

func TestColumnLoadReleasesBothPreviousLoopValues(t *testing.T) {
	store := dbstore.NewStore()
	for _, id := range []types.ObjID{4, 5} {
		if err := store.Add(testObject(id, true)); err != nil {
			t.Fatal(err)
		}
	}
	frame := &StackFrame{Program: &bytecode.Program{Code: []byte{byte(bytecode.OP_FOR_LIST_LOAD_COLUMNS), 0, 1, 2, 3, 4}}, Locals: []types.Value{
		types.NewList([]types.Value{types.NewInt(7)}), types.NewInt(1), types.NewAnon(4), types.NewAnon(5), types.NewInt(0),
	}, IP: 1}
	m := NewVM(store, newTestSession(BuildVMRegistry()))
	m.pushFrame(frame)
	if m.CurrentFrame() != frame {
		t.Fatal("frame installation failed")
	}
	if err := m.Execute(bytecode.OP_FOR_LIST_LOAD_COLUMNS); err != nil {
		t.Fatal(err)
	}
	if !frame.Locals[2].Equal(types.NewInt(7)) || !frame.Locals[3].Equal(types.NewInt(1)) {
		t.Fatal("incorrect loop bindings")
	}
	if len(m.PendingFinalizations) != 2 {
		t.Fatalf("pending finalizations=%v", m.PendingFinalizations)
	}
}
