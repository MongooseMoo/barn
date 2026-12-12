package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestListPairFastPathPreservesTickAndQuota(t *testing.T) {
	program := &bytecode.Program{
		Constants: []types.Value{types.NewInt(1), types.NewStr("two")},
		Code: []byte{
			byte(bytecode.OP_PUSH), 0,
			byte(bytecode.OP_MAKE_LIST), 1,
			byte(bytecode.OP_PUSH), 1,
			byte(bytecode.OP_LIST_APPEND),
			byte(bytecode.OP_RETURN),
		},
	}
	want := types.NewList2(program.Constants[0], program.Constants[1])
	for _, tc := range []struct {
		name  string
		ticks int64
		limit int
	}{
		{"fits quota", 0, want.ByteSize()},
		{"exceeds quota", 0, want.ByteSize() - 1},
		{"checkpoint", 1023, want.ByteSize()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm := NewVM(dbstore.NewStore(), newTestSession(BuildVMRegistry()))
			vm.Context = task.NewContext()
			vm.Context.PendingEffects = []task.PendingEffect{{
				Kind: task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{
					MaxListValueBytes: tc.limit, MaxConcatCatchable: true,
				},
			}}
			vm.Ticks, vm.TickLimit = tc.ticks, 4096
			checkpoints := 0
			vm.Preempt = func(active *VM) {
				checkpoints++
				if got := active.Peek(0); got != program.Constants[0] {
					t.Fatalf("checkpoint operand = %v, want the first element", got)
				}
			}
			result := vm.Run(program)
			if tc.limit < want.ByteSize() {
				requireError(t, result, types.E_QUOTA)
			} else if result.Flow != types.FlowReturn || !result.Val.Equal(want) {
				t.Fatalf("pair result = %+v, want %v", result, want)
			}
			if vm.Ticks != tc.ticks+1 || (checkpoints == 1) != (tc.ticks == 1023) {
				t.Fatalf("tick count = %d, checkpoints = %d", vm.Ticks, checkpoints)
			}
		})
	}
}

func TestPassiveListLiteralPreservesQuotaAndTickCheckpoint(t *testing.T) {
	values := []types.Value{types.NewInt(1), types.NewStr("two"), types.NewFloat(3.5), types.NewInt(4), types.NewInt(5)}
	want := types.NewList(values)
	for _, tc := range []struct {
		name    string
		ticks   int64
		limit   int
		unbound bool
		err     types.ErrorCode
	}{
		{"exact quota", 0, want.ByteSize(), false, types.E_NONE},
		{"quota error", 0, want.ByteSize() - 1, false, types.E_QUOTA},
		{"earlier quota before unbound load", 0, types.NewList2(values[0], values[1]).ByteSize(), true, types.E_QUOTA},
		{"unbound load", 0, want.ByteSize(), true, types.E_VARNF},
		{"checkpoint", 1023, want.ByteSize(), false, types.E_NONE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prog := &bytecode.Program{
				NumLocals: 1,
				VarNames:  []string{"missing"},
				Constants: want.Elements(),
				Code:      []byte{byte(bytecode.OP_PUSH), 0, byte(bytecode.OP_MAKE_LIST), 1},
			}
			for i := 1; i < len(values); i++ {
				if tc.unbound && i == 4 {
					prog.Code = append(prog.Code, byte(bytecode.OP_GET_VAR), 0)
				} else {
					prog.Code = append(prog.Code, byte(bytecode.OP_PUSH), byte(i))
				}
				prog.Code = append(prog.Code, byte(bytecode.OP_LIST_APPEND))
			}
			prog.Code = append(prog.Code, byte(bytecode.OP_RETURN))
			machine := NewVM(dbstore.NewStore(), newTestSession(BuildVMRegistry()))
			machine.Context = task.NewContext()
			machine.Context.PendingEffects = []task.PendingEffect{{
				Kind:          task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{MaxListValueBytes: tc.limit, MaxConcatCatchable: true},
			}}
			machine.Ticks, machine.TickLimit = tc.ticks, 4096
			checkpoints := 0
			machine.Preempt = func(active *VM) {
				checkpoints++
				if active.Peek(0).Int() != 1 {
					t.Fatalf("checkpoint operand = %v, want first element", active.Peek(0))
				}
			}
			result := machine.Run(prog)
			if tc.err != types.E_NONE {
				requireError(t, result, tc.err)
			} else if result.Flow != types.FlowReturn || !result.Val.Equal(want) {
				t.Fatalf("literal result = %+v, want %v", result, want)
			}
			if machine.Ticks != tc.ticks+1 || (checkpoints == 1) != (tc.ticks == 1023) {
				t.Fatalf("tick count = %d, checkpoints = %d", machine.Ticks, checkpoints)
			}
		})
	}
}

func TestPassiveListLiteralWidths(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{`a = "a"; return {1, a, 3};`, `{1, "a", 3}`},
		{`a = {1}; return {a, 2, #3, E_TYPE};`, `{{1}, 2, #3, E_TYPE}`},
		{`a = 1; return {a, 2, "three", 4.5, 5000000000};`, `{1, 2, "three", 4.5, 5000000000}`},
		{`a = 1; return {a, a, a, a, a, a};`, `{1, 1, 1, 1, 1, 1}`},
		{`a = 1; return {a, a, a, a, a, a, a};`, `{1, 1, 1, 1, 1, 1, 1}`},
		{`a = 1; return {a, a, @{2, 3}, a};`, `{1, 1, 2, 3, 1}`},
	} {
		result := runBytecodeProgram(t, tc.source, nil, nil)
		if result.Flow != types.FlowReturn || result.Val.String() != tc.want {
			t.Errorf("%s: result = %+v, want %s", tc.source, result, tc.want)
		}
	}
}

func BenchmarkPassiveListLiteralWidths(b *testing.B) {
	runVMBench(b, []struct{ name, code string }{
		{"three", `for i in [1..100000]; l = {i, i, i}; endfor; return l[1];`},
		{"four", `for i in [1..100000]; l = {i, i, i, i}; endfor; return l[1];`},
		{"five", `for i in [1..100000]; l = {i, i, i, i, i}; endfor; return l[1];`},
		{"six", `for i in [1..100000]; l = {i, i, i, i, i, i}; endfor; return l[1];`},
	})
}

func TestPassiveListLiteralNativeCheckpointRestart(t *testing.T) {
	for _, source := range []string{
		`a = 7; saved = {a, a, a, a, a}; suspend(0); return saved;`,
		`a = 7; return {a, a, suspend(0), a, a};`,
	} {
		difference, skip := checkpointResumeDifference(t, source, checkpointSuspendedVM, sourceFuzzTicks, false)
		if skip != "" || difference != "" {
			t.Fatalf("%s: difference %q, skip %q; want neither", source, difference, skip)
		}
	}
}
