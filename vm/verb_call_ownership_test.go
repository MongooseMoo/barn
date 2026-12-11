package vm

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestOwnCallArgsPreservesAllBorrowedValues(t *testing.T) {
	for _, slot := range []int{0, 1} {
		program := new(bytecode.Program)
		program.BuiltinSlots.Args = slot
		for _, count := range []int{0, 1, 2, 4} {
			borrowed := make([]types.Value, count, 4)
			for i := range borrowed {
				borrowed[i] = types.NewInt(int64(i + 1))
			}
			want := slices.Clone(borrowed)
			args, list := ownCallArgs(program, borrowed)
			clear(borrowed)
			if !slices.Equal(args, want) {
				t.Fatalf("args slot %d with %d values: got %v, want %v", slot, count, args, want)
			}
			if slot == 0 {
				if !list.IsNone() {
					t.Fatalf("unused args slot allocated %v", list)
				}
			} else if list.Type() != types.TYPE_LIST || !slices.Equal(list.Elements(), want) {
				t.Fatalf("args slot with %d values: got %v, want %v", count, list, want)
			}
		}
	}
}

func TestVerbCallOwnsOneFinalizableArgumentAcrossSuspend(t *testing.T) {
	for _, tc := range []struct {
		name, call, callee string
		want               int64
	}{
		{"direct with args", "return #1:forward(args[1]);", "suspend(0); return length(args);", 1},
		{"pass without args", "return #2:forward(args[1]);", "suspend(0); return 7;", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newBytecodeVerbStore()
			for _, id := range []types.ObjID{1, 2} {
				builder := dbstore.NewObjectBuilder(id)
				builder.SetParents([]types.ObjID{id - 1})
				if err := store.Add(builder.Build()); err != nil {
					t.Fatal(err)
				}
			}
			anon := types.NewAnon(4)
			if err := store.Add(testObject(anon.ID(), true)); err != nil {
				t.Fatal(err)
			}
			for id, source := range []string{tc.callee, "return pass(args[1]);"} {
				perms := dbstore.VerbExecute | dbstore.VerbDebug
				verb := dbstore.NewVerb([]string{"forward"}, 0, perms, dbstore.VerbArgs{}, []string{source})
				if _, code := store.AddVerb(types.ObjID(id+1), verb); code != types.E_NONE {
					t.Fatal(code)
				}
			}
			registry := BuildVMRegistry()
			program, diagnostics := registry.Compiler().CompileMOO([]string{tc.call})
			if len(diagnostics) != 0 {
				t.Fatal(diagnostics)
			}
			machine := NewVM(store, newTestSessionWithTaskManager(registry))
			machine.Context = task.NewContext()
			machine.Task = task.NewState(1, 0, machine.Context.TicksRemaining, 1)
			result := machine.RunWithVerbContext(program, 0, 0, 0, "driver", 0, []types.Value{anon})
			if result.Flow != types.FlowSuspend {
				t.Fatalf("callee did not suspend: %+v", result)
			}
			frame := machine.CurrentFrame()
			if frame.VerbLoc != 1 || len(frame.Args) != 1 || !frame.Args[0].Equal(anon) {
				t.Fatalf("callee definer=%d args=%v", frame.VerbLoc, frame.Args)
			}
			if !frame.tracksFinalizationLocals || frame.noNonLocalFinalizationRoots {
				t.Fatal("a frame retaining a finalizable argument has incorrect root metadata")
			}
			result = machine.Resume()
			if result.Flow != types.FlowReturn || result.Val.Int() != tc.want {
				t.Fatalf("resume = %+v, want %d", result, tc.want)
			}
			if !slices.ContainsFunc(machine.PendingFinalizations, anon.Equal) {
				t.Fatalf("unwinding did not queue %v: %v", anon, machine.PendingFinalizations)
			}
		})
	}
}
