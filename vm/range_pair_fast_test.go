package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestRangePairFastPathPreservesQuotasAndCheckpointOperands(t *testing.T) {
	base := types.NewList([]types.Value{types.NewInt(1), types.NewInt(2), types.NewInt(3)})
	pair := types.NewList2(types.NewInt(7), types.NewInt(8))
	want := types.NewList([]types.Value{pair.Get(1), pair.Get(2), base.Get(3)})
	program := &bytecode.Program{
		NumLocals: 3,
		Constants: []types.Value{base, types.NewInt(1), types.NewInt(2), pair.Get(1), pair.Get(2)},
		Code: []byte{
			byte(bytecode.OP_PUSH), 0, byte(bytecode.OP_SET_LOCAL), 0,
			byte(bytecode.OP_PUSH), 1, byte(bytecode.OP_SET_LOCAL), 1,
			byte(bytecode.OP_PUSH), 2, byte(bytecode.OP_SET_LOCAL), 2,
			byte(bytecode.OP_PUSH), 3, byte(bytecode.OP_MAKE_LIST), 1,
			byte(bytecode.OP_PUSH), 4, byte(bytecode.OP_LIST_APPEND),
			byte(bytecode.OP_DUP), byte(bytecode.OP_GET_VAR), 1, byte(bytecode.OP_GET_VAR), 2,
			byte(bytecode.OP_TICKS), 1, byte(bytecode.OP_RANGE_SET), 0, byte(bytecode.OP_POP),
			byte(bytecode.OP_GET_VAR), 0, byte(bytecode.OP_RETURN),
		},
	}
	for _, tc := range []struct {
		name      string
		start     int64
		charged   int64
		listLimit int
	}{
		{"replacement quota", 0, 1, pair.ByteSize() - 1},
		{"result quota", 0, 2, want.ByteSize() - 1},
		{"result fits", 0, 2, want.ByteSize()},
		{"checkpoint at assignment", 1022, 2, want.ByteSize()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine := NewVM(dbstore.NewStore(), newTestSession(BuildVMRegistry()))
			machine.Context = task.NewContext()
			machine.Context.PendingEffects = []task.PendingEffect{{
				Kind: task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{
					MaxListValueBytes: tc.listLimit, MaxConcatCatchable: true,
				},
			}}
			machine.Ticks, machine.TickLimit = tc.start, 4096
			checkpoints := 0
			machine.Preempt = func(active *VM) {
				checkpoints++
				if !active.Peek(2).Equal(pair) || !active.CurrentFrame().Locals[0].Equal(base) {
					t.Fatal("range checkpoint must hold the replacement pair and original target")
				}
			}
			result := machine.Run(program)
			if tc.listLimit < want.ByteSize() {
				requireError(t, result, types.E_QUOTA)
			} else if result.Flow != types.FlowReturn || !result.Val.Equal(want) {
				t.Fatalf("range result = %+v, want %v", result, want)
			}
			if machine.Ticks != tc.start+tc.charged || (checkpoints == 1) != (tc.start != 0) {
				t.Fatalf("tick count = %d, checkpoints = %d", machine.Ticks, checkpoints)
			}
		})
	}
}

func TestRangePairFastPathPreservesUnboundBoundError(t *testing.T) {
	for _, source := range []string{
		`l = {1, 2, 3}; a = 7; two = 2; l[missing..two] = {a, a}; return l;`,
		`l = {1, 2, 3}; a = 7; one = 1; l[one..missing] = {a, a}; return l;`,
	} {
		requireError(t, runBytecodeProgram(t, source, nil, nil), types.E_VARNF)
	}
}

func TestRangePairNativeCheckpointRestart(t *testing.T) {
	for _, source := range []string{
		`l = {1, 2, 3}; a = 7; l[1..2] = {a, a}; suspend(0); return l;`,
		`l = {1, 2, 3}; a = 7; l[1..2] = {a, suspend(0)}; return l;`,
	} {
		difference, skip := checkpointResumeDifference(t, source, checkpointSuspendedVM, sourceFuzzTicks, false)
		if skip != "" || difference != "" {
			t.Errorf("%s: difference %q, skip %q; want neither", source, difference, skip)
		}
	}
}
