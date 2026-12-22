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
		for _, count := range []int{0, 1, 2, 3, 4, 5} {
			borrowed := make([]types.Value, count)
			for i := range borrowed {
				borrowed[i] = types.NewInt(int64(i + 1))
			}
			want := slices.Clone(borrowed)
			args, list := new(VM).ownCallArgs(&StackFrame{Program: program}, borrowed)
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

func TestVerbArgumentsDeferredUntilObserved(t *testing.T) {
	store := newBytecodeVerbStore()
	verb := dbstore.NewVerb([]string{"ignore"}, 0, dbstore.VerbExecute|dbstore.VerbDebug, dbstore.VerbArgs{}, []string{"return 17;"})
	if _, ec := store.AddVerb(0, verb); ec != types.E_NONE {
		t.Fatal(ec)
	}
	registry := BuildVMRegistry()
	caller, diagnostics := registry.Compiler().CompileMOO([]string{"return 0;"})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	machine := NewVM(store, newTestSession(registry))
	machine.Context = task.NewContext()
	machine.Task = task.NewState(1, 0, 30000, 1)
	machine.Task.PushFrame(types.ActivationFrame{Verb: "root", Programmer: 9})
	machine.beginProgram(caller)
	push := func(n int64) {
		t.Helper()
		machine.Push(types.NewObj(0))
		machine.Push(types.NewInt(n))
		if err := machine.executeCallVerbNamed(types.NewStr("ignore"), 1, nil, steppedCall); err != nil {
			t.Fatal(err)
		}
	}
	push(11)
	push(12)
	if got := len(machine.Task.CallStack); got != 1 {
		t.Fatalf("eager task stack has %d frames, want only the root", got)
	}
	saved := machine.Task.GetCallStack()
	if len(saved) != 3 || saved[1].Args[0].Int() != 11 || saved[2].Args[0].Int() != 12 {
		t.Fatalf("wrong deferred call chain: %+v", saved)
	}
	if err := machine.Return(types.NewInt(17)); err != nil {
		t.Fatal(err)
	}
	push(13)
	if saved[2].Args[0].Int() != 12 {
		t.Fatal("reused argument slots changed an exported activation")
	}
	if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn {
		t.Fatalf("return: %+v", result)
	}
	if got := machine.Task.GetCallStack(); len(got) != 1 || got[0].Verb != "root" {
		t.Fatalf("wrong task stack after return: %+v", got)
	}
}

func TestOwnCallArgsFusesShortLists(t *testing.T) {
	program := new(bytecode.Program)
	program.BuiltinSlots.Args = 1
	machine := new(VM)
	frame := &StackFrame{Program: program}
	stack := []types.Value{types.NewInt(1), types.NewInt(2), types.NewInt(3), types.NewInt(4)}
	for count := range len(stack) + 1 {
		var args []types.Value
		var list types.Value
		allocations := testing.AllocsPerRun(100, func() {
			args, list = machine.ownCallArgs(frame, stack[:count])
		})
		if !slices.Equal(args, stack[:count]) || !slices.Equal(list.Elements(), args) {
			t.Fatalf("%d values: args=%v list=%v", count, args, list)
		}
		if want := min(count, 1); allocations != float64(want) {
			t.Errorf("%d values: %.0f allocations, want %d", count, allocations, want)
		}
	}
}

func TestVerbCallOwnsOneFinalizableArgumentAcrossSuspend(t *testing.T) {
	for _, tc := range []struct {
		name, call, callee, pass string
		count                    int
		want                     int64
	}{
		{"direct with one", "return #1:forward(args[1]);", "suspend(0); return length(args);", "return pass(args[1]);", 1, 1},
		{"direct with three", "return #1:forward(args[1], 2, 3);", "suspend(0); return length(args);", "return pass(args[1]);", 3, 3},
		{"pass with one", "return #2:forward(args[1]);", "suspend(0); return 7;", "return pass(args[1]);", 1, 7},
		{"pass with four", "return #2:forward(args[1]);", "suspend(0); return length(args);", "return pass(args[1], 2, 3, 4);", 4, 4},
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
			for id, source := range []string{tc.callee, tc.pass} {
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
			if frame.VerbLoc != 1 || len(frame.Args) != tc.count || !frame.Args[0].Equal(anon) {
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
