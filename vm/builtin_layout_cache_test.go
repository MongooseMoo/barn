package vm

import (
	"bytes"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestBuiltinLayoutChangesDuringFrame(t *testing.T) {
	full := BuildVMRegistry()
	// Disable an unrelated family so both call targets retain their IDs but
	// the layouts are incompatible.
	restricted, err := builtins.NewRegistryFromDescriptors(config.DefaultCapabilities()&^config.SQLite, Descriptors())
	if err != nil {
		t.Fatal(err)
	}
	fullSession := builtins.NewSession(full, builtins.NoHost())
	restrictedSession := builtins.NewSession(restricted, builtins.NoHost())

	for _, test := range []struct {
		name string
		arg  types.Value
		want types.Value
	}{
		{"typeof", types.NewInt(7), types.NewInt(int64(types.TYPE_INT))},
		{"graphemes", types.NewStr("xy"), types.NewList([]types.Value{types.NewStr("x"), types.NewStr("y")})},
	} {
		t.Run(test.name, func(t *testing.T) {
			id, ok := full.GetID(test.name)
			if !ok {
				t.Fatalf("no builtin %q", test.name)
			}
			if otherID, ok := restricted.GetID(test.name); !ok || otherID != id {
				t.Fatalf("restricted %s ID = %d, %t; want %d", test.name, otherID, ok, id)
			}
			op := bytecode.OP_CALL_BUILTIN
			operands := []byte{byte(id), 1}
			if id > 0xff {
				op = bytecode.OP_CALL_BUILTIN_WIDE
				operands = []byte{byte(id >> 8), byte(id), 1}
			}
			compiled, diagnostics := full.Compiler().CompileMOO([]string{"return " + test.name + "(0);"})
			if len(diagnostics) != 0 || !bytes.Contains(compiled.Code, append([]byte{byte(op)}, operands...)) {
				t.Fatalf("compile %s: %v", test.name, diagnostics)
			}
			fullProgram := &bytecode.Program{Code: operands, BuiltinLayout: compiled.BuiltinLayout}
			legacyProgram := &bytecode.Program{Code: operands}
			machine := NewVM(nil, fullSession)
			machine.Context = task.NewContext()
			frame := &StackFrame{Program: fullProgram}
			machine.pushFrame(frame)

			call := func(session *builtins.Session, program *bytecode.Program, wantCode types.ErrorCode) {
				t.Helper()
				machine.Builtins, frame.Program, frame.IP = session, program, 0
				machine.Push(types.NewInt(99))
				machine.Push(test.arg)
				err := machine.Execute(op)
				if wantCode == types.E_NONE {
					if err != nil || machine.SP != 2 || !machine.Pop().Equal(test.want) {
						t.Fatalf("call %s: SP=%d, err=%v, want %v", test.name, machine.SP, err, test.want)
					}
				} else if err == nil || errorCode(err) != wantCode {
					t.Fatalf("call %s: err=%v, want %v", test.name, err, wantCode)
				}
				if frame.IP != len(operands) || machine.SP != 1 || machine.Pop().Int() != 99 {
					t.Fatalf("call %s disturbed surrounding operands: ip=%d, sp=%d", test.name, frame.IP, machine.SP)
				}
			}

			call(fullSession, fullProgram, types.E_NONE)
			call(fullSession, fullProgram, types.E_NONE)
			call(restrictedSession, fullProgram, types.E_INVARG)
			call(restrictedSession, fullProgram, types.E_INVARG)
			call(fullSession, fullProgram, types.E_NONE)
			call(fullSession, legacyProgram, types.E_NONE)
			call(restrictedSession, fullProgram, types.E_INVARG)
			call(restrictedSession, legacyProgram, types.E_NONE)
			call(restrictedSession, fullProgram, types.E_INVARG)
		})
	}
}

func TestRestoredFrameDispatchesBuiltins(t *testing.T) {
	registry := BuildVMRegistry()
	session := newTestSessionWithTaskManager(registry)
	t.Cleanup(func() { _ = session.Close() })
	store := dbstore.NewStore()
	ctx := task.NewContext()
	machine := NewVM(store, session)
	machine.Context = ctx
	machine.Task = task.NewState(1, 0, ctx.TicksRemaining, 1)
	program, diagnostics := registry.Compiler().CompileMOO([]string{
		"suspend();", `return {typeof(7), min(9, 2), graphemes("xy")};`,
	})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	if result := machine.Run(program); result.Flow != types.FlowSuspend {
		t.Fatalf("initial result = %+v, want suspend", result)
	}
	restored, err := RestoreVMSnapshot(machine.PersistenceVMSnapshot(), store, session, task.NewContext())
	if err != nil {
		t.Fatal(err)
	}
	want := types.NewList([]types.Value{
		types.NewInt(int64(types.TYPE_INT)), types.NewInt(2),
		types.NewList([]types.Value{types.NewStr("x"), types.NewStr("y")}),
	})
	if result := restored.Resume(); result.Flow != types.FlowReturn || !result.Val.Equal(want) {
		t.Fatalf("resumed result = %+v, want %v", result, want)
	}
}

func BenchmarkBuiltinProgramLayoutDispatch(b *testing.B) {
	registry := BuildVMRegistry()
	session := builtins.NewSession(registry, builtins.NoHost())
	for _, test := range []struct {
		name string
		body string
	}{
		{"fast_unary", "typeof(i);"},
		{"generic", "min(i, 2);"},
		{"wide", `graphemes("x");`},
	} {
		b.Run(test.name, func(b *testing.B) {
			prog, diagnostics := registry.Compiler().CompileMOO([]string{
				"for i in [1..256]", test.body, "endfor", "return 1;",
			})
			if len(diagnostics) != 0 {
				b.Fatal(diagnostics)
			}
			machine := NewVM(nil, session)
			b.ReportAllocs()
			for b.Loop() {
				machine.Ticks = 0
				if result := machine.Run(prog); result.Flow != types.FlowReturn || result.Val.Int() != 1 {
					b.Fatalf("dispatch failed: %+v", result)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*256), "ns/call")
		})
	}
}
