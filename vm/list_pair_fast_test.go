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
