package vm

import (
	"reflect"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// recycleFrame zeroes the handlers still on a frame's ExceptStack when it is
// popped (an unwind can leave them there), so a pooled frame keeps no live
// handler. Entries popped earlier lie past len and hold only error-code
// slices; every push overwrites its entry whole, so they are never read.
func TestRecycleFrameClearsLiveHandlers(t *testing.T) {
	machine := NewVM(nil, nil)
	prog := &bytecode.Program{NumLocals: 1}
	frame := machine.frameFrom(StackFrame{Program: prog, Locals: machine.allocLocals(1), localsOnStack: true})
	machine.pushFrame(frame)
	for i := 0; i < 3; i++ {
		frame.ExceptStack = append(frame.ExceptStack, bytecode.Handler{HandlerIP: i + 1, Codes: []types.ErrorCode{types.E_DIV}, VarIndex: 1, StackDepth: 2})
	}
	frame.ExceptStack = frame.ExceptStack[:2]
	backing := frame.ExceptStack[:cap(frame.ExceptStack)]
	machine.popFrame()
	for i := 0; i < 2; i++ {
		if !reflect.ValueOf(backing[i]).IsZero() {
			t.Fatalf("live handler %d survived recycling: %+v", i, backing[i])
		}
	}
}

// A verb call fills its frame in place. Every StackFrame field must hold what
// the call sets or be zero, whether the struct is new or comes from the pool;
// a field added to StackFrame needs a stated value here.
func TestVerbCallFrameFieldsFromNewAndPooledFrames(t *testing.T) {
	for _, pooled := range []bool{false, true} {
		// Every value the call sets differs from its zero value, so a dropped
		// assignment shows: the receiver #1 inherits nothing, the definer is
		// #1, the verb is debug, and the caller runs in thread mode.
		store := newBytecodeVerbStore()
		builder := dbstore.NewObjectBuilder(1)
		builder.SetOwner(0)
		builder.SetParents([]types.ObjID{0})
		if err := store.Add(builder.Build()); err != nil {
			t.Fatalf("add #1: %v", err)
		}
		debug := dbstore.VerbRead | dbstore.VerbExecute | dbstore.VerbDebug
		if _, ec := store.AddVerb(1, dbstore.NewVerb([]string{"probe"}, 0, debug, dbstore.VerbArgs{}, []string{"return 1;"})); ec != types.E_NONE {
			t.Fatalf("add #1:probe: %v", ec)
		}
		registry := BuildVMRegistry()
		caller, diagnostics := registry.Compiler().CompileMOO([]string{"return 0;"})
		if len(diagnostics) != 0 {
			t.Fatalf("compile caller: %v", diagnostics)
		}
		machine := NewVM(store, newTestSession(registry))
		machine.Context = task.NewContext()
		machine.Context.ThisObj, machine.Context.Verb, machine.Context.Programmer = 7, "outer", 8
		machine.Context.IsWizard, machine.Context.ThreadMode = true, true
		machine.Context.ThisValue = types.NewInt(9)
		machine.Task = task.NewState(1, 0, 30_000, 1)
		machine.beginProgram(caller)
		outer := machine.CurrentFrame()
		outer.This, outer.Player = 4, 5
		if pooled {
			spare := machine.frameFrom(StackFrame{Program: caller, Locals: machine.allocLocals(caller.NumLocals), localsOnStack: true})
			machine.pushFrame(spare)
			spare.LoopStack = append(spare.LoopStack, bytecode.LoopState{})
			spare.ExceptStack = append(spare.ExceptStack, bytecode.Handler{})
			machine.popFrame()
		}
		machine.Push(types.NewInt(2)) // so the callee's BasePointer is not zero
		args := []types.Value{types.NewInt(3)}
		if err := machine.startVerbCall(types.NewObj(1), "probe", args); err != nil {
			t.Fatalf("pooled=%v: startVerbCall: %v", pooled, err)
		}
		frame := machine.CurrentFrame()
		if frame == outer {
			t.Fatalf("pooled=%v: no frame pushed", pooled)
		}
		if pooled && (cap(frame.LoopStack) == 0 || cap(frame.ExceptStack) == 0) {
			t.Fatalf("pooled=%v: the call did not reuse the pooled stacks", pooled)
		}
		if len(frame.LoopStack) != 0 || len(frame.ExceptStack) != 0 {
			t.Fatalf("pooled=%v: loop/handler stacks not empty: %d %d", pooled, len(frame.LoopStack), len(frame.ExceptStack))
		}
		if machine.SP == 0 {
			t.Fatal("caller stack is empty")
		}
		set := map[string]any{
			"BasePointer": machine.SP, "This": types.ObjID(1), "ThisValue": types.None,
			"Player": types.ObjID(5), "Verb": "probe", "StoredVerbNames": []string{"probe"},
			"Caller": types.ObjID(4), "VerbLoc": types.ObjID(1), "Args": args, "IsVerbCall": true,
			"VerbDebug": true, "SavedThisObj": types.ObjID(7), "SavedThisValue": types.NewInt(9),
			"SavedVerb": "outer", "SavedProgrammer": types.ObjID(8), "SavedIsWizard": true,
			"SavedThreadMode": true, "localsOnStack": true, "tracksFinalizationLocals": true,
			"noNonLocalFinalizationRoots": true,
		}
		checked := map[string]bool{"Program": true, "Locals": true, "LoopStack": true, "ExceptStack": true, "CommandEnvironment": true}
		checked["commandSource"], checked["activation"] = true, true
		if frame.commandSource != &outer.CommandEnvironment || reflect.ValueOf(frame.activation).IsZero() {
			t.Fatalf("pooled=%v: missing command source or task activation", pooled)
		}
		if frame.Program == nil || len(frame.Locals) != frame.Program.NumLocals {
			t.Fatalf("pooled=%v: program/locals not set: %v %d", pooled, frame.Program, len(frame.Locals))
		}
		// The callee references no command variable: all six come from the caller.
		if frame.commandEnvironment() != outer.commandEnvironment() {
			t.Fatalf("pooled=%v: CommandEnvironment = %v, want %v", pooled, frame.commandEnvironment(), outer.commandEnvironment())
		}
		value := reflect.ValueOf(frame).Elem()
		for _, field := range reflect.VisibleFields(value.Type()) {
			if checked[field.Name] {
				continue
			}
			got := value.FieldByIndex(field.Index)
			if want, ok := set[field.Name]; ok {
				if !reflect.DeepEqual(reflect.NewAt(got.Type(), got.Addr().UnsafePointer()).Elem().Interface(), want) {
					t.Errorf("pooled=%v: %s = %v, want %v", pooled, field.Name, got, want)
				}
				continue
			}
			if !got.IsZero() {
				t.Errorf("pooled=%v: %s = %v, want zero", pooled, field.Name, got)
			}
		}
	}
}

func TestInheritedFrameRootsSurviveScalarProofUpdates(t *testing.T) {
	root := types.NewWaif(1, 1)
	caller := &StackFrame{Program: &bytecode.Program{}, CommandEnvironment: [6]types.Value{root, types.NewInt(1)}}
	machine := NewVM(nil, nil)
	callee := machine.frameFrom(StackFrame{Program: &bytecode.Program{}, tracksFinalizationLocals: true, noNonLocalFinalizationRoots: true})
	copyCommandLocals(callee, caller)
	machine.pushFrame(callee)
	machine.popFrame()
	assertValuesEqual(t, "pending frame roots", machine.PendingFinalizations, []types.Value{root})
	assertValuesEqual(t, "pending WAIFs", machine.PendingWaifs, []types.Value{root})
}

func TestCommandInheritanceAfterExplicitLocal(t *testing.T) {
	registry := BuildVMRegistry()
	caller, diags := registry.Compiler().CompileMOO([]string{"return dobj;"})
	if len(diags) != 0 || caller.BuiltinSlots.Dobj == 0 {
		t.Fatalf("expected explicit dobj: %v", diags)
	}
	for _, value := range []types.Value{types.NewObj(42), types.NewWaif(1, 1)} {
		machine := NewVM(nil, nil)
		parent := machine.frameFrom(StackFrame{Program: caller, Locals: machine.allocLocals(caller.NumLocals), localsOnStack: true})
		SetLocalBySlot(parent, caller.BuiltinSlots.Dobj, value)
		machine.pushFrame(parent)
		push := func() *StackFrame {
			child := machine.takeFrame()
			child.Program = &bytecode.Program{}
			child.trackVerbFinalization()
			copyCommandLocals(child, machine.CurrentFrame())
			machine.pushFrame(child)
			return child
		}
		relay, nested := push(), push()
		if machine.CurrentFrame() != nested || nested.commandEnvironment()[4] != value {
			t.Fatal("dobj was lost through unreferencing frames")
		}
		if value.CouldHoldFinalizable() {
			if nested.commandSource != nil || nested.noNonLocalFinalizationRoots {
				t.Fatal("inherited finalizable value must remain a tracked root")
			}
		} else if nested.commandSource != &relay.CommandEnvironment {
			t.Fatal("nested call recopied scalar command values after an explicit dobj")
		}
		SetLocalByName(nested, nested.Program, "dobj", types.NewObj(9))
		if relay.commandEnvironment()[4] != value || parent.commandEnvironment()[4] != value {
			t.Fatal("child write changed inherited dobj")
		}
	}
}

func TestCommandInheritanceDetachesBeforeWriteAndRetry(t *testing.T) {
	machine := NewVM(nil, nil)
	program := &bytecode.Program{}
	root := machine.frameFrom(StackFrame{Program: program})
	SetLocalByName(root, program, "argstr", types.NewStr("parent"))
	machine.pushFrame(root)
	child := machine.takeFrame()
	child.Program = program
	copyCommandLocals(child, root)
	machine.pushFrame(child)
	if root.commandSource == nil || child.commandSource != root.commandSource {
		t.Fatal("unreferenced command variables should be borrowed")
	}
	retry := copyRetryVM(machine)
	SetLocalByName(child, program, "argstr", types.NewStr("child"))
	if root.commandEnvironment()[0].Str() != "parent" || child.commandEnvironment()[0].Str() != "child" {
		t.Fatal("command variable did not detach before assignment")
	}
	machine.popFrame()
	SetLocalByName(root, program, "argstr", types.NewStr("later"))
	if retry.CurrentFrame().commandEnvironment()[0].Str() != "parent" {
		t.Fatal("retry retained an alias into the original VM")
	}
}

func TestPropertyReadAcrossVerbFrames(t *testing.T) {
	store := propertyReadTestStore(t)
	verb := dbstore.NewVerb([]string{"increment"}, 0, dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{}, []string{"this.foo = this.foo + 1; return this.foo;"})
	if _, ec := store.AddVerb(0, verb); ec != types.E_NONE {
		t.Fatal(ec)
	}
	registry := BuildVMRegistry()
	program, diags := registry.Compiler().CompileMOO([]string{
		"sum = 0; for i in [1..4] sum = sum + #0.foo; #0:increment(); endfor return {sum, #0.foo};",
	})
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	machine := NewVM(store, newTestSession(registry))
	machine.Context = task.NewContext()
	machine.Context.StoreTxn = tx
	result := machine.RunWithVerbContext(program, 0, 0, 0, "driver", 0, nil)
	requireList(t, result, types.NewInt(42+43+44+45), types.NewInt(46))
}

func TestVerbFramesObserveShadowingAndPermissionChanges(t *testing.T) {
	store := newBytecodeVerbStore()
	if ec := store.DirectTxn().SetObjectFlag(0, dbstore.FlagWizard, true); ec != types.E_NONE {
		t.Fatal(ec)
	}
	builder := dbstore.NewObjectBuilder(1)
	builder.SetParents([]types.ObjID{0})
	if err := store.Add(builder.Build()); err != nil {
		t.Fatal(err)
	}
	for id, source := range []string{
		"return {argstr, caller_perms(), callers()[1][3], callers()[1][2]};",
		"argstr = \"inner\"; set_task_perms(#1); return pass();",
	} {
		verb := dbstore.NewVerb([]string{"inspect"}, 0, dbstore.VerbExecute|dbstore.VerbDebug, dbstore.VerbArgs{}, []string{source})
		if _, ec := store.AddVerb(types.ObjID(id), verb); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	registry := BuildVMRegistry()
	program, d := registry.Compiler().CompileMOO([]string{"argstr = \"outer\"; return {#1:inspect(123), argstr};"})
	if len(d) != 0 {
		t.Fatal(d)
	}
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	machine := NewVM(store, newTestSession(registry))
	machine.Context = task.NewContext()
	machine.Context.StoreTxn = tx
	machine.Task = task.NewState(1, 0, machine.Context.TicksRemaining, 1)
	machine.Task.PushFrame(types.ActivationFrame{Verb: "driver", Programmer: 0})
	result := machine.RunWithVerbContext(program, 0, 0, 0, "driver", 0, nil)
	requireList(t, result, types.NewList4(types.NewStr("inner"), types.NewObj(1), types.NewObj(1), types.NewStr("inspect")), types.NewStr("outer"))
}

func TestNestedVerbLocalInvalidatesFinalizationProof(t *testing.T) {
	store := newBytecodeVerbStore()
	root := types.NewWaif(1, 1)
	object := dbstore.NewObjectBuilder(1)
	object.SetOwner(0)
	object.SetParents([]types.ObjID{0})
	object.SetProperty("reference", dbstore.NewProperty(types.NewList([]types.Value{root}), 0, dbstore.PropRead, false, true))
	if err := store.Add(object.Build()); err != nil {
		t.Fatal(err)
	}
	permissions := dbstore.VerbRead | dbstore.VerbExecute | dbstore.VerbDebug
	code := []string{"held = this.reference; return length(held);"}
	if _, ec := store.AddVerb(1, dbstore.NewVerb([]string{"probe"}, 0, permissions, dbstore.VerbArgs{}, code)); ec != types.E_NONE {
		t.Fatalf("add #1:probe: %v", ec)
	}
	registry := BuildVMRegistry()
	program, diagnostics := registry.Compiler().CompileMOO([]string{"return 0;"})
	if len(diagnostics) != 0 {
		t.Fatalf("compile caller: %v", diagnostics)
	}
	machine := NewVM(store, newTestSession(registry))
	machine.Context = task.NewContext()
	machine.beginProgram(program)
	outer := machine.CurrentFrame()
	if err := machine.startVerbCall(types.NewObj(1), "probe", nil); err != nil {
		t.Fatal(err)
	}
	if callee := machine.CurrentFrame(); callee == outer || !callee.tracksFinalizationLocals || callee.localFinalizationCandidates != 0 || !callee.noNonLocalFinalizationRoots {
		t.Fatal("callee must start with a plain frame proof")
	}
	if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn {
		t.Fatalf("result = %+v, want return", result)
	}
	assertValuesEqual(t, "pending frame roots", machine.PendingFinalizations, []types.Value{root})
	assertValuesEqual(t, "pending WAIFs", machine.PendingWaifs, []types.Value{root})
}
