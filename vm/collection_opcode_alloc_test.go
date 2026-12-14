package vm

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func collectionOpcodeFrame(t testing.TB, count byte) (*VM, *StackFrame) {
	t.Helper()
	machine := NewVM(dbstore.NewStore(), newTestSession(BuildVMRegistry()))
	frame := machine.PrepareVerbFrame(&bytecode.Program{Code: []byte{count}}, 0, 0, 0, "test", 0, nil)
	if machine.CurrentFrame() != frame {
		t.Fatal("test frame is not active")
	}
	return machine, frame
}

func TestMakeCollectionOpcodeAllocations(t *testing.T) {
	for _, count := range []int{0, 1, 16, 17} {
		t.Run(fmt.Sprintf("map/%d", count), func(t *testing.T) {
			machine, frame := collectionOpcodeFrame(t, byte(count))
			var result types.Value
			allocations := testing.AllocsPerRun(50, func() {
				frame.IP = 0
				for i := range count {
					machine.Push(types.NewInt(int64(i)))
					machine.Push(types.NewInt(int64(i + 10)))
				}
				if err := machine.executeMakeMap(); err != nil {
					t.Fatal(err)
				}
				result = machine.Pop()
			})
			if result.Type() != types.TYPE_MAP || result.Len() != count || machine.SP != 0 {
				t.Fatalf("map result %v, stack depth %d, want %d entries and an empty stack", result, machine.SP, count)
			}
			for i := range count {
				if got, found := result.MapGet(types.NewInt(int64(i))); !found || got.Int() != int64(i+10) {
					t.Fatalf("map[%d] = %v, want %d", i, got, i+10)
				}
			}
			if count == 0 && allocations != 0 || count > 0 && count <= 16 && allocations != 1 {
				t.Fatalf("map with %d entries makes %.0f allocations", count, allocations)
			}
		})
	}
	t.Run("list/pair", func(t *testing.T) {
		machine, frame := collectionOpcodeFrame(t, 2)
		var result types.Value
		allocations := testing.AllocsPerRun(50, func() {
			frame.IP = 0
			machine.Push(types.NewInt(11))
			machine.Push(types.NewInt(23))
			if err := machine.executeMakeList(); err != nil {
				t.Fatal(err)
			}
			result = machine.Pop()
		})
		if result.String() != "{11, 23}" || machine.SP != 0 {
			t.Fatalf("list result %v, stack depth %d, want {11, 23} and an empty stack", result, machine.SP)
		}
		if allocations != 1 {
			t.Fatalf("list pair makes %.0f allocations, want 1", allocations)
		}
	})
}

func TestMakeCollectionOpcodeRespectsQuota(t *testing.T) {
	first, second := types.NewInt(11), types.NewInt(23)
	for _, tc := range []struct {
		name     string
		opcode   bytecode.OpCode
		operands []types.Value
		count    byte
		limit    int
	}{
		{"empty map", bytecode.OP_MAKE_MAP, nil, 0, types.ValueBytes(types.NewEmptyMap()) - 1},
		{"list pair", bytecode.OP_MAKE_LIST, []types.Value{first, second}, 2, types.ValueBytes(types.NewList2(first, second)) - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine, _ := collectionOpcodeFrame(t, tc.count)
			machine.Context = task.NewContext()
			machine.Context.PendingEffects = []task.PendingEffect{{
				Kind: task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{
					MaxMapValueBytes: tc.limit, MaxListValueBytes: tc.limit, MaxConcatCatchable: true,
				},
			}}
			for _, operand := range tc.operands {
				machine.Push(operand)
			}
			err := machine.Execute(tc.opcode)
			if moo, ok := err.(MooError); !ok || moo.Code != types.E_QUOTA || machine.SP != 0 {
				t.Fatalf("got error %v and stack depth %d, want E_QUOTA and no operands", err, machine.SP)
			}
		})
	}
}

func BenchmarkMakeCollectionOpcode(b *testing.B) {
	for _, count := range []int{0, 1, 16, 17} {
		b.Run(fmt.Sprintf("map/%d", count), func(b *testing.B) {
			machine, frame := collectionOpcodeFrame(b, byte(count))
			b.ReportAllocs()
			for b.Loop() {
				frame.IP = 0
				for i := range count {
					machine.Push(types.NewInt(int64(i)))
					machine.Push(types.NewInt(int64(i + 10)))
				}
				if err := machine.executeMakeMap(); err != nil {
					b.Fatal(err)
				}
				machine.Pop()
			}
		})
	}
	b.Run("list/pair", func(b *testing.B) {
		machine, frame := collectionOpcodeFrame(b, 2)
		b.ReportAllocs()
		for b.Loop() {
			frame.IP = 0
			machine.Push(types.NewInt(11))
			machine.Push(types.NewInt(23))
			if err := machine.executeMakeList(); err != nil {
				b.Fatal(err)
			}
			machine.Pop()
		}
	})
}
