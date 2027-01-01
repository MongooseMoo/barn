package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// toastExportShape is a task Barn starts itself, paused in one of the frame
// shapes the real Mongoose checkpoint holds: a builtin or verb call inside
// while loops, try/except and try/finally bodies, catch expressions, and
// fork bodies; and inside list, map, range and string for loops.
type toastExportShape struct {
	name    string
	verbs   map[string]string
	program string
	want    string
}

var toastExportShapes = []toastExportShape{
	{
		name:    "main vector builtin",
		program: "#0.log = {@#0.log, 1};\nsuspend(100);\n#0.log = {@#0.log, 2};",
		want:    "{1, 2}",
	},
	{
		name: "operand held below a verb call, builtin in a while loop",
		verbs: map[string]string{
			"outer": "x = 100;\nr = x + this:inner();\n#0.log = {@#0.log, r};",
			"inner": "while (1)\nsuspend(100);\nreturn 73;\nendwhile",
		},
		program: "#0:outer();",
		want:    "{173}",
	},
	{
		name: "verb call inside try/except inside a try/finally body",
		verbs: map[string]string{
			"outer": "try\ntry\nr = this:inner();\n#0.log = {@#0.log, r};\nexcept (ANY)\n#0.log = {@#0.log, \"except\"};\nendtry\nfinally\n#0.log = {@#0.log, \"finally\"};\nendtry",
			"inner": "suspend(100);\nreturn \"inner\";",
		},
		program: "#0:outer();",
		want:    "{\"inner\", \"finally\"}",
	},
	{
		name:    "catch expression in a while condition inside a try/finally body",
		program: "n = 0;\ntry\nwhile ((n < 1) && (typeof(v = `suspend(100) ! ANY') == INT))\nn = n + 1;\nendwhile\nfinally\n#0.log = {@#0.log, n};\nendtry",
		want:    "{1}",
	},
	{
		name:    "builtin in a while loop in a fork body",
		program: "{interval} = {100};\nfork (0)\nwhile (#0.n < 1)\n#0.n = #0.n + 1;\nsuspend(interval);\nendwhile\n#0.log = {@#0.log, #0.n};\nendfork",
		want:    "{1}",
	},
	{
		name: "verb call that is a whole fork body",
		verbs: map[string]string{
			"inner": "suspend(100);\n#0.log = {@#0.log, \"served\"};",
		},
		program: "fork (0)\n#0:inner();\nendfork",
		want:    "{\"served\"}",
	},
	{
		name: "verb call inside a list loop",
		verbs: map[string]string{
			"pause": "if (#0.n == 0)\n#0.n = 1;\nsuspend(100);\nendif\nreturn 1;",
		},
		program: "for x in ({10, 20})\n#0.log = {@#0.log, x + #0:pause()};\nendfor",
		want:    "{11, 21}",
	},
	{
		name: "verb call inside a self-appending list",
		verbs: map[string]string{
			"pause": "suspend(100);\nreturn 1;",
		},
		program: "r = {5};\nr = {@r, #0:pause(), 7};\n#0.log = r;",
		want:    "{5, 1, 7}",
	},
	{
		name:    "builtin at the last element of a list loop",
		program: "for x in ({1, 2})\nif (x == 2)\nsuspend(100);\nendif\n#0.log = {@#0.log, x};\nendfor",
		want:    "{1, 2}",
	},
	{
		name:    "builtin inside a map loop binding keys",
		program: "for v, k in ([\"a\" -> 1, \"b\" -> 2, \"c\" -> 3])\nif (k == \"a\")\nsuspend(100);\nendif\n#0.log = {@#0.log, {k, v}};\nendfor",
		want:    "{{\"a\", 1}, {\"b\", 2}, {\"c\", 3}}",
	},
	{
		name:    "builtin at the last element of a map loop",
		program: "for v in ([\"a\" -> 1, \"b\" -> 2])\nif (v == 2)\nsuspend(100);\nendif\n#0.log = {@#0.log, v};\nendfor",
		want:    "{1, 2}",
	},
	{
		name:    "builtin inside a range loop",
		program: "for i in [1..3]\nif (i == 2)\nsuspend(100);\nendif\n#0.log = {@#0.log, i};\nendfor",
		want:    "{1, 2, 3}",
	},
	{
		name:    "builtin in a range loop's upper bound",
		program: "for n in [1..suspend(100)]\nendfor\n#0.log = {@#0.log, 1};",
		want:    "{1}",
	},
	{
		// The inner bound runs once per outer pass; only the first pass waits.
		name:    "builtin in a nested range loop's upper bound",
		program: "for n in [1..2]\nfor k in [3..suspend(100 * (2 - n))]\nendfor\n#0.log = {@#0.log, n};\nendfor",
		want:    "{1, 2}",
	},
	{
		name: "verb call in a range loop's upper bound below a computed lower bound",
		verbs: map[string]string{
			"limit": "if (#0.n == 0)\n#0.n = 1;\nsuspend(100);\nendif\nreturn args[1];",
		},
		program: "for a in [1..2]\nfor b in [10 * a..#0:limit(10 * a + 1)]\n#0.log = {@#0.log, {a, b}};\nendfor\nendfor",
		want:    "{{1, 10}, {1, 11}, {2, 20}, {2, 21}}",
	},
	{
		name:    "builtin inside a string loop",
		program: "for c in (\"ab\")\nif (c == \"a\")\nsuspend(100);\nendif\n#0.log = {@#0.log, c};\nendfor",
		want:    "{\"a\", \"b\"}",
	},
	{
		name: "verb call in a list loop inside a map loop in a fork body",
		verbs: map[string]string{
			"pause": "if (#0.n == 0)\n#0.n = 1;\nsuspend(100);\nendif\nreturn 0;",
		},
		program: "fork (0)\nfor v, k in ([\"p\" -> {1, 2}])\nfor x in (v)\n#0:pause();\n#0.log = {@#0.log, {k, x}};\nendfor\nendfor\nendfork",
		want:    "{{\"p\", 1}, {\"p\", 2}}",
	},
	{
		name:    "builtin in a finally body the try body fell into",
		program: "try\n#0.log = {@#0.log, 1};\nfinally\nsuspend(100);\n#0.log = {@#0.log, 2};\nendtry\n#0.log = {@#0.log, 3};",
		want:    "{1, 2, 3}",
	},
	{
		name: "verb call in a finally body a return entered",
		verbs: map[string]string{
			"outer": "try\nreturn 5;\nfinally\n#0.log = {@#0.log, this:inner()};\nendtry\nreturn 6;",
			"inner": "suspend(100);\nreturn \"inner\";",
		},
		program: "r = #0:outer();\n#0.log = {@#0.log, r};",
		want:    "{\"inner\", 5}",
	},
	{
		name:    "builtin in a finally body a handled error entered",
		program: "try\ntry\nraise(E_PERM, \"m\", 7);\nfinally\nsuspend(100);\n#0.log = {@#0.log, 1};\nendtry\n#0.log = {@#0.log, 2};\nexcept e (E_PERM)\n#0.log = {@#0.log, e[1..3]};\nendtry",
		want:    "{1, {E_PERM, \"m\", 7}}",
	},
	{
		name:    "builtin in a finally body a break entered",
		program: "for x in ({1, 2, 3})\ntry\nif (x == 2)\nbreak;\nendif\nfinally\nif (x == 2)\nsuspend(100);\nendif\nendtry\n#0.log = {@#0.log, x};\nendfor\n#0.log = {@#0.log, \"done\"};",
		want:    "{1, \"done\"}",
	},
	{
		name:    "builtin in a finally body a continue entered, inside a try/except",
		program: "try\nwhile (#0.n < 3)\n#0.n = #0.n + 1;\ntry\nif (#0.n == 2)\ncontinue;\nendif\nfinally\nif (#0.n == 2)\nsuspend(100);\nendif\nendtry\n#0.log = {@#0.log, #0.n};\nendwhile\nexcept (ANY)\n#0.log = {@#0.log, \"except\"};\nendtry",
		want:    "{1, 3}",
	},
	{
		name:    "fork body inside a collection loop",
		program: "for x in ({7})\nfork (0)\nsuspend(100);\n#0.log = {@#0.log, x};\nendfork\nendfor",
		want:    "{7}",
	},
}

func newToastExportStore(t *testing.T, verbs map[string]string) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	for name, value := range map[string]types.Value{"log": types.NewList(nil), "n": types.NewInt(0)} {
		if code := store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(value, 2, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
			t.Fatalf("define #0.%s: %s", name, code)
		}
	}
	for name, source := range verbs {
		store.AddVerb(0, dbstore.NewVerb([]string{name}, 2,
			dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
			dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
			strings.Split(source, "\n")))
	}
	return store
}

// pauseBarnTask runs program as a background task until some task it started
// is suspended, and returns the checkpoint's task snapshots.
func pauseBarnTask(t *testing.T, rt *Runtime, program string) []task.Snapshot {
	t.Helper()
	ticks, seconds := backgroundTaskLimits(rt.store)
	started := NewTaskFull(7100, 2, compileTestProgram(t, rt.registry, program), ticks, seconds)
	rt.populateContextDependencies(started.Context)
	started.IsForked = true
	started.ForkCreator = rt
	rt.QueueTask(started)
	for range 10 {
		rt.ProcessReadyTasks()
		if _, suspended := rt.TaskSnapshots(); len(suspended) != 0 {
			return suspended
		}
	}
	t.Fatal("program never paused")
	return nil
}

// A Barn-started task paused in each real frame shape is written in Toast's
// form: every frame carries Toast's pc and operand stack, the file reloads
// those frames unchanged, Barn's own import accepts them, and the task then
// finishes exactly as it would have without the checkpoint.
func TestBarnSuspendedTaskShapesCheckpointAsToastFrames(t *testing.T) {
	for _, shape := range toastExportShapes {
		t.Run(shape.name, func(t *testing.T) {
			store := newToastExportStore(t, shape.verbs)
			rt := newTestRuntimeWithBuiltins(t, store)
			suspended := pauseBarnTask(t, rt, shape.program)
			original := rt.GetTask(suspended[0].ID).PersistenceSnapshot()
			rt.Stop()
			if len(suspended) != 1 {
				t.Fatalf("suspended snapshots = %d, want 1", len(suspended))
			}
			exported := suspended[0].VM
			for index, frame := range exported.Frames {
				if frame.Native == nil {
					t.Fatalf("frame %d was not written in Toast's form", index)
				}
				if index > 0 && exported.NativeRootVector < -1 {
					t.Fatalf("invalid root vector %d", exported.NativeRootVector)
				}
			}
			path := filepath.Join(t.TempDir(), "barn.db")
			if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
				t.Fatal(err)
			}
			reloaded, err := dbformat.LoadDatabase(path + ".new")
			if err != nil {
				t.Fatal(err)
			}
			if len(reloaded.SuspendedTasks) != 1 {
				t.Fatalf("reloaded suspended tasks = %d, want 1", len(reloaded.SuspendedTasks))
			}
			saved := reloaded.SuspendedTasks[0].Snapshot
			if saved.VM.NativeRootVector != exported.NativeRootVector || saved.VM.NativeFunctionID != 0 {
				t.Fatalf("reloaded VM header vector/func = %d/%d, want %d/0", saved.VM.NativeRootVector, saved.VM.NativeFunctionID, exported.NativeRootVector)
			}
			for index, frame := range saved.VM.Frames {
				want := exported.Frames[index]
				if frame.Native == nil || frame.IP != want.IP || len(frame.Stack) != len(want.Stack) {
					t.Fatalf("reloaded frame %d: native=%v ip=%d stack=%d, want ip=%d stack=%d", index, frame.Native != nil, frame.IP, len(frame.Stack), want.IP, len(want.Stack))
				}
				// The file holds each operand's type code; the export marks
				// only Toast's control markers (7 catch, 8 finally).
				marker := func(kind int) bool { return kind == 7 || kind == 8 }
				for slot, value := range frame.Stack {
					if !value.Equal(want.Stack[slot]) || marker(frame.Native.OperandTypes[slot]) != marker(want.Native.OperandTypes[slot]) || (marker(frame.Native.OperandTypes[slot]) && frame.Native.OperandTypes[slot] != want.Native.OperandTypes[slot]) {
						t.Fatalf("reloaded frame %d slot %d = %s (type %d), want %s (type %d)", index, slot, value, frame.Native.OperandTypes[slot], want.Stack[slot], want.Native.OperandTypes[slot])
					}
				}
			}

			resumedStore, err := reloaded.NewStoreFromDatabase()
			if err != nil {
				t.Fatal(err)
			}
			resumed := newTestRuntimeWithBuiltins(t, resumedStore)
			defer resumed.Stop()
			reloaded.SuspendedTasks[0].Snapshot.StartTime = time.Now().Add(-time.Second)
			if err := resumed.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
				t.Fatal(err)
			}
			restored := resumed.GetTask(saved.ID)
			if restored == nil {
				t.Fatal("Toast-form task was not restored")
			}
			// The Toast-form frames, imported, export to the same Toast pc,
			// error pc, operands and root vector again.
			_, again := resumed.TaskSnapshots()
			if len(again) != 1 || again[0].VM.NativeRootVector != exported.NativeRootVector {
				t.Fatalf("re-export = %d tasks", len(again))
			}
			for index, frame := range again[0].VM.Frames {
				want := exported.Frames[index]
				if frame.IP != want.IP || frame.Native.ErrorPC != want.Native.ErrorPC || len(frame.Stack) != len(want.Stack) {
					t.Fatalf("re-exported frame %d pc/error pc/stack = %d/%d/%v, want %d/%d/%v", index, frame.IP, frame.Native.ErrorPC, frame.Stack, want.IP, want.Native.ErrorPC, want.Stack)
				}
				for slot := range frame.Stack {
					if !frame.Stack[slot].Equal(want.Stack[slot]) || frame.Native.OperandTypes[slot] != want.Native.OperandTypes[slot] {
						t.Fatalf("re-exported frame %d stack %v, want %v", index, frame.Stack, want.Stack)
					}
				}
			}
			// A main-vector frame converts back to the Barn frame it was: same
			// code, position, operands and named variables. A fork frame comes
			// back compiled as Toast's fork vector, so it is checked by resuming.
			for index, frame := range restored.PersistenceSnapshot().VM.Frames {
				before := original.VM.Frames[index]
				if before.Program.Origin.Fork != 0 {
					continue
				}
				if string(frame.Program.Code) != string(before.Program.Code) || frame.IP != before.IP {
					t.Fatalf("frame %d came back at ip %d of different code, want ip %d", index, frame.IP, before.IP)
				}
				if len(frame.Stack) != len(before.Stack) {
					t.Fatalf("frame %d stack = %v, want %v", index, frame.Stack, before.Stack)
				}
				for slot := range frame.Stack {
					if !frame.Stack[slot].Equal(before.Stack[slot]) {
						t.Fatalf("frame %d stack = %v, want %v", index, frame.Stack, before.Stack)
					}
				}
				for slot, name := range before.Program.VarNames {
					// A variable Toast holds unbound at the call (OP_PUSH_CLEAR)
					// is not in the exported frame and comes back unbound.
					if !slices.ContainsFunc(exported.Frames[index].Program.VarNames, func(kept string) bool { return strings.EqualFold(kept, name) }) {
						if !frame.Locals[slot].IsUnbound() {
							t.Fatalf("frame %d variable %s = %s, want unbound", index, name, frame.Locals[slot])
						}
						continue
					}
					if !frame.Locals[slot].Equal(before.Locals[slot]) {
						t.Fatalf("frame %d variable %s = %s, want %s", index, name, frame.Locals[slot], before.Locals[slot])
					}
				}
			}
			driveNativeImportedContinuation(t, resumed, restored)
			log, code := resumedStore.DirectTxn().PropertyValue(0, "log")
			if code != types.E_NONE || log.String() != shape.want {
				t.Fatalf("#0.log = %s (%s), want %s", log, code, shape.want)
			}
		})
	}
}

const (
	toastFormProgram = "#0.log = {@#0.log, \"toast\"};\nsuspend(100);\n#0.log = {@#0.log, \"toast resumed\"};"
	// Paused in the :initialize a create of an anonymous object calls
	// (barnFormVerbs). The tests save it as captured, before the export to
	// Toast's form: the form Barn keeps for a task Toast cannot hold.
	barnFormProgram = "#0.other = {@#0.other, \"body\"};\ncreate(#0, 1);\n#0.other = {@#0.other, \"resumed\"};"
)

// barnFormVerbs are the verbs barnFormProgram needs: the new child's
// inherited :initialize suspends.
var barnFormVerbs = map[string]string{"initialize": "suspend(100);"}

// inBarnForm replaces task id's snapshot with one in Barn's own frame form.
func inBarnForm(t *testing.T, rt *Runtime, snapshots []task.Snapshot, id int64) {
	t.Helper()
	for index := range snapshots {
		if snapshots[index].ID == id {
			snapshots[index] = rt.GetTask(id).PersistenceSnapshot()
			return
		}
	}
	t.Fatalf("task %d is not in the checkpoint", id)
}

// pauseMixedTasks starts two tasks, lets both suspend, and returns the
// checkpoint's snapshots, 7201 in Toast's form and 7202 in Barn's.
func pauseMixedTasks(t *testing.T, rt *Runtime) []task.Snapshot {
	t.Helper()
	ticks, seconds := backgroundTaskLimits(rt.store)
	for id, program := range map[int64]string{7201: toastFormProgram, 7202: barnFormProgram} {
		started := NewTaskFull(id, 2, compileTestProgram(t, rt.registry, program), ticks, seconds)
		rt.populateContextDependencies(started.Context)
		started.IsForked = true
		started.ForkCreator = rt
		rt.QueueTask(started)
	}
	for range 4 {
		rt.ProcessReadyTasks()
	}
	_, suspended := rt.TaskSnapshots()
	if len(suspended) != 2 {
		t.Fatalf("checkpoint holds %d tasks, want both", len(suspended))
	}
	inBarnForm(t, rt, suspended, 7202)
	for _, snapshot := range suspended {
		native := snapshot.VM.Frames[0].Native != nil
		if native != (snapshot.ID == 7201) {
			t.Fatalf("task %d written in Toast's form = %v", snapshot.ID, native)
		}
	}
	return suspended
}

// A live checkpoint never leaves a task out: one Toast cannot hold is kept
// whole in Barn's frame form beside the Toast-form ones, and Barn reloads and
// finishes all of them.
func TestCheckpointKeepsBarnFormTaskBesideToastFormTasks(t *testing.T) {
	store := newToastExportStore(t, barnFormVerbs)
	if code := store.DirectTxn().DefineProperty(0, "other", dbstore.NewProperty(types.NewList(nil), 2, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
		t.Fatalf("define #0.other: %s", code)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	suspended := pauseMixedTasks(t, rt)
	rt.Stop()
	path := filepath.Join(t.TempDir(), "barn.db")
	if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.SuspendedTasks) != 2 {
		t.Fatalf("reloaded %d tasks, want 2", len(reloaded.SuspendedTasks))
	}
	resumedStore, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	resumed := newTestRuntimeWithBuiltins(t, resumedStore)
	defer resumed.Stop()
	for _, saved := range reloaded.SuspendedTasks {
		native := saved.Snapshot.VM.Frames[0].Native != nil
		if native != (saved.Snapshot.ID == 7201) {
			t.Fatalf("reloaded task %d read as Toast's form = %v", saved.Snapshot.ID, native)
		}
		saved.Snapshot.StartTime = time.Now().Add(-time.Second)
	}
	if err := resumed.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{7201, 7202} {
		restored := resumed.GetTask(id)
		if restored == nil {
			t.Fatalf("task %d was not restored", id)
		}
		driveNativeImportedContinuation(t, resumed, restored)
	}
	for property, want := range map[string]string{"log": "{\"toast\", \"toast resumed\"}", "other": "{\"body\", \"resumed\"}"} {
		if got, code := resumedStore.DirectTxn().PropertyValue(0, property); code != types.E_NONE || got.String() != want {
			t.Fatalf("#0.%s = %s (%s), want %s", property, got, code, want)
		}
	}
}

func TestBarnFrameCheckpointPreservesDisabledVerbDebug(t *testing.T) {
	store := newToastExportStore(t, barnFormVerbs)
	_, code := store.AddVerb(0, dbstore.NewVerb([]string{"park"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{
			// The anonymous create's :initialize suspends.
			"m = 1;",
			"create(#0, 1);",
			"#0.log = {m, 1 / 0};",
		}))
	if code != types.E_NONE {
		t.Fatalf("add park verb: %s", code)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	suspended := pauseBarnTask(t, rt, "#0:park();")
	if len(suspended) != 1 {
		t.Fatalf("suspended tasks = %d, want 1", len(suspended))
	}
	inBarnForm(t, rt, suspended, suspended[0].ID)
	rt.Stop()
	frames := suspended[0].VM.Frames
	if frame := frames[len(frames)-2]; frame.Verb != "park" || frame.Native != nil || frame.VerbDebug {
		t.Fatalf("suspended frame verb=%q native=%v debug=%v, want Barn-form park without debug",
			frame.Verb, frame.Native != nil, frame.VerbDebug)
	}

	path := filepath.Join(t.TempDir(), "barn.db")
	if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.SuspendedTasks) != 1 {
		t.Fatalf("reloaded suspended tasks = %d, want 1", len(reloaded.SuspendedTasks))
	}
	saved := reloaded.SuspendedTasks[0].Snapshot
	frames = saved.VM.Frames
	if frame := frames[len(frames)-2]; frame.Verb != "park" || frame.Native != nil || frame.VerbDebug {
		t.Errorf("reloaded frame verb=%q native=%v debug=%v, want Barn-form park without debug",
			frame.Verb, frame.Native != nil, frame.VerbDebug)
	}
	resumedStore, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	resumed := newTestRuntimeWithBuiltins(t, resumedStore)
	defer resumed.Stop()
	reloaded.SuspendedTasks[0].Snapshot.StartTime = time.Now().Add(-time.Second)
	if err := resumed.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	restored := resumed.GetTask(saved.ID)
	if restored == nil {
		t.Fatal("Barn-form task was not restored")
	}
	driveNativeImportedContinuation(t, resumed, restored)
	want := types.NewList([]types.Value{types.NewInt(1), types.NewErr(types.E_DIV)})
	if got, code := resumedStore.DirectTxn().PropertyValue(0, "log"); code != types.E_NONE || !got.Equal(want) {
		t.Fatalf("#0.log = %s (%s), want %s", got, code, want)
	}
}

// Toast compiles the last push of a variable before a store of it, or before
// the end of the verb, in one basic block as OP_PUSH_CLEAR, which unbinds it
// (code_gen.cc BYTECODE_REDUCE_REF). At the suspend below Toast holds `a`
// unbound (its push into `b` is its last use) and `b` bound (pushed after the
// suspend), so the exported frame names b and not a.
func TestExportedFrameUnbindsVariablesToastPushCleared(t *testing.T) {
	store := newToastExportStore(t, nil)
	rt := newTestRuntimeWithBuiltins(t, store)
	suspended := pauseBarnTask(t, rt, "a = {1};\nb = {a};\nsuspend(100);\n#0.log = b;")
	rt.Stop()
	if len(suspended) != 1 || len(suspended[0].VM.Frames) != 1 || suspended[0].VM.Frames[0].Native == nil {
		t.Fatal("task was not exported in Toast's form")
	}
	frame := suspended[0].VM.Frames[0]
	named := map[string]bool{}
	for _, name := range frame.Program.VarNames {
		named[strings.ToLower(name)] = true
	}
	if named["a"] || !named["b"] {
		t.Fatalf("exported variables %v, want b without a", frame.Program.VarNames)
	}
}

// A jump into the call's basic block between a cleared push and the call
// makes the cleared set depend on the path. `n` is pushed (into m) and stored
// again in the while condition's block, whose loop top lies between: on the
// first pass the condition's call sees n cleared, on later passes bound. On
// both paths the next use of n is that store, so the frame is written in
// Toast's form with n bound, and the task finishes as it would have.
func TestExportWritesPathDependentPushClearBound(t *testing.T) {
	store := newToastExportStore(t, nil)
	rt := newTestRuntimeWithBuiltins(t, store)
	suspended := pauseBarnTask(t, rt, "n = 1;\nm = n;\nwhile ((n = suspend(100)) == 0)\nbreak;\nendwhile\n#0.log = {m, n};")
	rt.Stop()
	if len(suspended) != 1 || len(suspended[0].VM.Frames) != 1 {
		t.Fatalf("suspended = %d, want 1 task with 1 frame", len(suspended))
	}
	frame := suspended[0].VM.Frames[0]
	if frame.Native == nil {
		t.Fatal("path-dependent frame was kept in Barn's form")
	}
	if !slices.ContainsFunc(frame.Program.VarNames, func(name string) bool { return strings.EqualFold(name, "n") }) {
		t.Fatalf("exported variables %v, want n bound", frame.Program.VarNames)
	}

	path := filepath.Join(t.TempDir(), "barn.db")
	if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.SuspendedTasks) != 1 || reloaded.SuspendedTasks[0].Snapshot.VM.Frames[0].Native == nil {
		t.Fatalf("reloaded %d tasks, want the one in Toast's form", len(reloaded.SuspendedTasks))
	}
	resumedStore, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	resumed := newTestRuntimeWithBuiltins(t, resumedStore)
	defer resumed.Stop()
	reloaded.SuspendedTasks[0].Snapshot.StartTime = time.Now().Add(-time.Second)
	if err := resumed.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	restored := resumed.GetTask(reloaded.SuspendedTasks[0].Snapshot.ID)
	if restored == nil {
		t.Fatal("task was not restored")
	}
	driveNativeImportedContinuation(t, resumed, restored)
	want := types.NewList([]types.Value{types.NewInt(1), types.NewInt(0)})
	if got, code := resumedStore.DirectTxn().PropertyValue(0, "log"); code != types.E_NONE || !got.Equal(want) {
		t.Fatalf("#0.log = %s (%s), want %s", got, code, want)
	}
}

// An except handler that returns shares a Toast basic block with the code
// after its endtry: Toast splits blocks only at jump sources (code_gen.cc
// BYTECODE_REDUCE_REF), so the handler's push of `this` before its return is
// an OP_PUSH_CLEAR, and the endtry label lies between it and the call below.
// The return ends the activation, so no path carries that clear to the call:
// the frame paused in outer's verb call is written in Toast's form with
// `this` bound, and the task finishes as it would have.
func TestExportWritesCallAfterReturningHandlerInToastForm(t *testing.T) {
	store := newToastExportStore(t, map[string]string{
		"outer": "try\nx = 1;\nexcept (E_INVARG)\nreturn this;\nendtry\n" +
			"answer = this:park();\nif (answer)\n#0.log = {this, answer};\nendif",
		"park": "suspend(100);\nreturn 1;",
	})
	rt := newTestRuntimeWithBuiltins(t, store)
	suspended := pauseBarnTask(t, rt, "#0:outer();")
	rt.Stop()
	if len(suspended) != 1 {
		t.Fatalf("suspended = %d, want 1", len(suspended))
	}
	var outer *task.VMFrameSnapshot
	for index, frame := range suspended[0].VM.Frames {
		if frame.Native == nil {
			t.Fatalf("frame %d (%s) was kept in Barn's form", index, frame.Verb)
		}
		if frame.Verb == "outer" {
			outer = &suspended[0].VM.Frames[index]
		}
	}
	if outer == nil || !slices.ContainsFunc(outer.Program.VarNames, func(name string) bool { return strings.EqualFold(name, "this") }) {
		t.Fatalf("outer frame missing or holds `this` unbound: %+v", outer)
	}

	path := filepath.Join(t.TempDir(), "barn.db")
	if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.SuspendedTasks) != 1 {
		t.Fatalf("reloaded suspended tasks = %d, want 1", len(reloaded.SuspendedTasks))
	}
	resumedStore, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	resumed := newTestRuntimeWithBuiltins(t, resumedStore)
	defer resumed.Stop()
	reloaded.SuspendedTasks[0].Snapshot.StartTime = time.Now().Add(-time.Second)
	if err := resumed.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	restored := resumed.GetTask(reloaded.SuspendedTasks[0].Snapshot.ID)
	if restored == nil {
		t.Fatal("task was not restored")
	}
	driveNativeImportedContinuation(t, resumed, restored)
	want := types.NewList([]types.Value{types.NewObj(0), types.NewInt(1)})
	if got, code := resumedStore.DirectTxn().PropertyValue(0, "log"); code != types.E_NONE || !got.Equal(want) {
		t.Fatalf("#0.log = %s (%s), want %s", got, code, want)
	}
}

// The option for a file to hand back to Toast leaves Barn-form tasks out and
// names each one; without it (the live checkpoint) every task is kept.
func TestToastLoadableCheckpointOmitsBarnFormTasks(t *testing.T) {
	store := newToastExportStore(t, barnFormVerbs)
	if code := store.DirectTxn().DefineProperty(0, "other", dbstore.NewProperty(types.NewList(nil), 2, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
		t.Fatalf("define #0.other: %s", code)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	suspended := pauseMixedTasks(t, rt)
	path := filepath.Join(t.TempDir(), "toast.db")
	checkpoint, err := dbformat.BeginCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.OmitBarnFrameTasks()
	if err := checkpoint.Capture(store, nil, suspended, nil); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Serialize(); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Publish(); err != nil {
		t.Fatal(err)
	}
	omitted := checkpoint.Omitted()
	if err := checkpoint.Close(); err != nil {
		t.Fatal(err)
	}
	if len(omitted) != 1 || omitted[0] != 7202 {
		t.Fatalf("omitted = %v, want [7202]", omitted)
	}
	reloaded, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.SuspendedTasks) != 1 || reloaded.SuspendedTasks[0].Snapshot.ID != 7201 || reloaded.SuspendedTasks[0].Snapshot.VM.Frames[0].Native == nil {
		t.Fatalf("Toast-loadable checkpoint holds %d tasks, want only the Toast-form task 7201", len(reloaded.SuspendedTasks))
	}
}

// While the server runs, a fork runs with the debug flag its forking verb had
// at the fork statement (execute.cc OP_FORK passes RUN_ACTIV to
// enqueue_forked_task2). The checkpoint does not hold that flag: Toast's
// write_activ_as_pi passes the 16-byte Var a.vloc to one integer conversion,
// so the activation line ends in the definer's type code (1, TYPE_OBJ) and
// a.debug is never printed. read_activ_as_pi reads that number as the debug
// flag and do_forked_task runs the loaded fork with it, so a fork loaded from
// a checkpoint runs with debug on whatever its verb's flag was. A file with 0
// there (Barn wrote one before it wrote the type code) loads with debug off.
func TestQueuedForkCheckpointsDefinerTypeWhereToastReadsDebug(t *testing.T) {
	const line = "\n0 -7 -8 2 -9 2 0 -10 1\n"
	for _, tc := range []struct {
		name  string
		perms dbstore.VerbPerms
		debug bool
	}{
		{"d verb", dbstore.VerbRead | dbstore.VerbExecute | dbstore.VerbDebug, true},
		{"verb without d", dbstore.VerbRead | dbstore.VerbExecute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newToastExportStore(t, nil)
			store.AddVerb(0, dbstore.NewVerb([]string{"start"}, 2, tc.perms,
				dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
				[]string{"fork (1000)", "#0.log = {1 + \"a\"};", "endfork"}))
			rt := newTestRuntimeWithBuiltins(t, store)
			ticks, seconds := backgroundTaskLimits(rt.store)
			started := NewTaskFull(7100, 2, compileTestProgram(t, rt.registry, "#0:start();"), ticks, seconds)
			rt.populateContextDependencies(started.Context)
			started.IsForked = true
			started.ForkCreator = rt
			rt.QueueTask(started)
			var queued []task.Snapshot
			for range 10 {
				rt.ProcessReadyTasks()
				if queued, _ = rt.TaskSnapshots(); len(queued) == 1 && queued[0].Fork != nil {
					break
				}
			}
			var live *Task
			if len(queued) == 1 {
				live = rt.GetTask(queued[0].ID)
			}
			rt.Stop()
			if len(queued) != 1 || queued[0].Fork == nil {
				t.Fatalf("queued forks = %d, want 1", len(queued))
			}
			if live == nil || live.ForkInfo == nil || live.ForkInfo.Debug != tc.debug {
				t.Fatalf("live fork does not hold its verb's debug flag %v", tc.debug)
			}
			path := filepath.Join(t.TempDir(), "barn.db")
			if err := dbformat.WriteCheckpoint(path, store, queued, nil, nil); err != nil {
				t.Fatal(err)
			}
			written, err := os.ReadFile(path + ".new")
			if err != nil {
				t.Fatal(err)
			}
			tasks := string(written[bytes.LastIndex(written, []byte("1 queued tasks\n")):])
			tasks = tasks[:strings.Index(tasks, " suspended tasks\n")]
			if !strings.Contains(tasks, line) {
				t.Fatalf("queued fork activation does not hold %q:\n%s", line, tasks)
			}

			// Barn reads the field as the debug flag and runs the fork with it.
			for _, file := range []struct {
				field string
				debug bool
			}{{"1", true}, {"0", false}} {
				loadPath := filepath.Join(t.TempDir(), "load.db")
				content := bytes.Replace(written, []byte(line), []byte("\n0 -7 -8 2 -9 2 0 -10 "+file.field+"\n"), 1)
				if err := os.WriteFile(loadPath, content, 0o600); err != nil {
					t.Fatal(err)
				}
				reloaded, err := dbformat.LoadDatabase(loadPath)
				if err != nil {
					t.Fatal(err)
				}
				if len(reloaded.QueuedTasks) != 1 || reloaded.QueuedTasks[0].Debug != file.debug {
					t.Fatalf("field %s: reloaded queued forks = %d, want 1 with debug %v", file.field, len(reloaded.QueuedTasks), file.debug)
				}
				resumedStore, err := reloaded.NewStoreFromDatabase()
				if err != nil {
					t.Fatal(err)
				}
				resumed := newTestRuntimeWithBuiltins(t, resumedStore)
				resumed.LoadQueuedTasks(reloaded.QueuedTasks)
				restored := resumed.GetTask(queued[0].ID)
				ran := restored != nil && restored.VM() != nil && restored.VM().CurrentFrame().VerbDebug == file.debug
				resumed.Stop()
				if !ran {
					t.Fatalf("field %s: restored fork does not run with debug %v", file.field, file.debug)
				}
			}
		})
	}
}

// A frame paused in a fork body holds its whole verb's variables, as Toast's
// does: tid and x are not named in the body, and a task loaded from a
// checkpoint and written again must still carry them.
func TestReloadedForkBodyKeepsItsVerbsVariables(t *testing.T) {
	store := newToastExportStore(t, nil)
	rt := newTestRuntimeWithBuiltins(t, store)
	suspended := pauseBarnTask(t, rt, "x = {7};\nfork tid (0)\ny = 1;\nsuspend(100);\n#0.log = y;\nendfork\nreturn {tid, x};")
	rt.Stop()
	for range 2 {
		if len(suspended) != 1 || len(suspended[0].VM.Frames) != 1 || suspended[0].VM.Frames[0].Native == nil {
			t.Fatal("the fork was not written in Toast's form")
		}
		frame := suspended[0].VM.Frames[0]
		for name, want := range map[string]types.Value{
			"x": types.NewList([]types.Value{types.NewInt(7)}), "tid": types.NewInt(suspended[0].ID), "y": types.NewInt(1),
		} {
			index := slices.Index(frame.Program.VarNames, name)
			if index < 0 || !frame.Locals[index].Equal(want) {
				t.Fatalf("frame variables %v = %v, want %s = %s", frame.Program.VarNames, frame.Locals, name, want)
			}
		}
		path := filepath.Join(t.TempDir(), "barn.db")
		if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
			t.Fatal(err)
		}
		reloaded, err := dbformat.LoadDatabase(path + ".new")
		if err != nil {
			t.Fatal(err)
		}
		if store, err = reloaded.NewStoreFromDatabase(); err != nil {
			t.Fatal(err)
		}
		rt = newTestRuntimeWithBuiltins(t, store)
		if err := rt.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
			t.Fatal(err)
		}
		_, suspended = rt.TaskSnapshots()
		rt.Stop()
	}
}

// Toast leaves the ":" of a waif verb's name out of the verb variable and
// keeps it in the activation (execute.cc call_verb2).
func TestExportedWaifVerbVariableHasNoColon(t *testing.T) {
	store := newToastExportStore(t, nil)
	rt := newTestRuntimeWithBuiltins(t, store)
	outcome := rt.Eval(2, []string{
		`player.programmer = 1;`,
		`c = create(#-1);`,
		`add_verb(c, {player, "xd", "new"}, {"this", "none", "this"});`,
		`set_verb_code(c, "new", {"return new_waif();"});`,
		`add_verb(c, {player, "xd", ":nap"}, {"this", "none", "this"});`,
		`set_verb_code(c, ":nap", {"suspend(100);"});`,
		`#0.log = c:new();`,
	})
	if outcome.Panic != nil || outcome.Result.Flow != types.FlowReturn {
		t.Fatalf("setup eval: %+v", outcome)
	}
	suspended := pauseBarnTask(t, rt, "#0.log:nap();")
	rt.Stop()
	frames := suspended[0].VM.Frames
	frame := frames[len(frames)-1]
	if frame.Native == nil || frame.Verb != ":nap" {
		t.Fatalf("top frame is verb %q, native %v; want :nap in Toast's form", frame.Verb, frame.Native)
	}
	index := slices.Index(frame.Program.VarNames, "verb")
	if index < 0 || !frame.Locals[index].Equal(types.NewStr("nap")) {
		t.Fatalf("variables %v = %v, want verb = \"nap\"", frame.Program.VarNames, frame.Locals)
	}
}
