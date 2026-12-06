package vm

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Each saved task is written without bytecode and rebuilt by compiling its
// source; it must then end exactly as the same program run uninterrupted.
func TestSuspendedTasksRebuiltFromSourceResumeUnchanged(t *testing.T) {
	sources := map[string]string{
		"verb frame":       "x = 2; suspend(0); #0.p = x * 3; return x + 1;",
		"eval frame":       "#0.p = eval(\"y = 4; suspend(0); return y * 2;\"); return #0.p;",
		"fork frame":       "fork (0) z = 5; suspend(0); #0.p = z; endfork return 1;",
		"nested fork":      "fork (0) a = 1; fork (0) suspend(0); #0.p = a + 10; endfork endfork fork (0) #2.p = 3; endfork return 2;",
		"try finally":      "try suspend(0); #0.p = 1; finally #2.p = 2; endtry return {#0.p, #2.p};",
		"pending finally":  "try return 5; finally suspend(0); #0.p = 6; endtry",
		"for list":         "r = {}; for x in ({1, \"two\", 3.0}) suspend(0); r = {@r, x}; endfor #0.p = r; return r;",
		"for range in try": "s = 0; try for i in [1..3] suspend(0); s = s + i; endfor except (E_DIV) s = -1; endtry #0.p = s; return s;",
	}
	for name, source := range sources {
		t.Run(name, func(t *testing.T) {
			// eval() needs a programmer; the harness's wizard mode runs as #0.
			difference, skip := checkpointResumeDifference(t, source, checkpointSuspendedVMInBarnForm, sourceFuzzTicks, name == "eval frame")
			if skip != "" || difference != "" {
				t.Fatalf("difference %q, skip %q; want neither", difference, skip)
			}
		})
	}
}

// reloadSuspended suspends source's first task, writes it to a checkpoint,
// and returns the snapshot as the reader produced it.
func reloadSuspended(t *testing.T, registry *builtins.Registry, source string) *task.VMSnapshot {
	t.Helper()
	program, diagnostics := registry.Compiler().CompileMOO(strings.Split(source, "\n"))
	if len(diagnostics) != 0 {
		t.Fatalf("does not compile: %v", diagnostics)
	}
	session := newTestSessionWithTaskManager(registry)
	t.Cleanup(func() { _ = session.Close() })
	store := newCheckpointResumeStore(t)
	machine := newSourceFuzzVM(store, session, 1, sourceFuzzTicks)
	machine.Context.Programmer, machine.Context.IsWizard, machine.Task.Programmer = 2, true, 2 // eval() needs a programmer
	if result := machine.Run(program); result.Flow != types.FlowSuspend {
		t.Fatalf("task did not suspend: %+v", result)
	}
	suspended := []task.Snapshot{{
		ID: 1, Owner: machine.Task.Owner, State: task.TaskSuspended,
		WakeValue: types.NewInt(0), TaskLocal: types.NewEmptyMap(),
		Programmer: machine.Context.Programmer, This: machine.Context.ThisObj,
		ReadingPlayer: types.ObjNothing, VM: machine.PersistenceVMSnapshot(),
	}}
	path := filepath.Join(t.TempDir(), "checkpoint.db")
	if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	return reloaded.SuspendedTasks[0].Snapshot.VM
}

func rebuildRegistry(t *testing.T) *builtins.Registry {
	t.Helper()
	registry, err := builtins.NewRegistryFromDescriptors(config.Core, Descriptors())
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func restoreReloaded(t *testing.T, registry *builtins.Registry, snapshot *task.VMSnapshot) (*VM, error) {
	t.Helper()
	session := newTestSessionWithTaskManager(registry)
	t.Cleanup(func() { _ = session.Close() })
	return RestoreVMSnapshot(snapshot, newCheckpointResumeStore(t), session, task.NewContext())
}

func TestCheckpointStoresNoBytecode(t *testing.T) {
	registry := rebuildRegistry(t)
	snapshot := reloadSuspended(t, registry, "x = 1; suspend(0); return x;")
	frame := snapshot.Frames[0]
	if frame.Rebuild == nil || frame.Rebuild.Legacy {
		t.Fatalf("reloaded frame rebuild = %+v, want a v2 rebuild", frame.Rebuild)
	}
	if len(frame.Program.Code) != 0 || len(frame.Program.Constants) != 0 || len(frame.Program.LineInfo) != 0 {
		t.Fatalf("reloaded frame carries bytecode: %d code, %d constants, %d lines", len(frame.Program.Code), len(frame.Program.Constants), len(frame.Program.LineInfo))
	}
	machine, err := restoreReloaded(t, registry, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	compiled, _ := registry.Compiler().CompileMOO([]string{"x = 1; suspend(0); return x;"})
	got := machine.CurrentFrame().Program
	if !slices.Equal(got.Code, compiled.Code) || got.Origin != (bytecode.Origin{}) || !reflect.DeepEqual(got.BuiltinSlots, compiled.BuiltinSlots) {
		t.Fatalf("restored program is not the compiler's: %d code bytes, origin %+v, slots %+v", len(got.Code), got.Origin, got.BuiltinSlots)
	}
}

func TestEvalFrameIsRebuiltFromItsOwnSource(t *testing.T) {
	registry := rebuildRegistry(t)
	snapshot := reloadSuspended(t, registry, "return eval(\"y = 4; suspend(0); return y * 2;\");")
	if len(snapshot.Frames) != 2 || !snapshot.Frames[1].IsEvalFrame || snapshot.Frames[1].Rebuild == nil {
		t.Fatalf("want a verb frame and a rebuilt eval frame, got %d frames", len(snapshot.Frames))
	}
	machine, err := restoreReloaded(t, registry, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if got := machine.Frames[1].Program.Source; len(got) != 1 || got[0] != "y = 4; suspend(0); return y * 2;" {
		t.Fatalf("eval frame source = %q", got)
	}
}

func TestRebuildRefusesFingerprintMismatch(t *testing.T) {
	registry := rebuildRegistry(t)
	snapshot := reloadSuspended(t, registry, "x = 1; suspend(0); return x;")
	snapshot.Frames[0].Rebuild.Fingerprint[0] ^= 1
	_, err := restoreReloaded(t, registry, snapshot)
	var mismatch *ProgramMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("restore error = %v, want ProgramMismatchError", err)
	}
}

func TestLegacyLoopCheckpointResumes(t *testing.T) {
	registry := rebuildRegistry(t)
	// Written by dbformat.WriteCheckpoint from a normally executed verb
	// while it was suspended inside a collection loop nested in a while.
	database, err := dbformat.LoadDatabaseReadOnly("testdata/legacy-loop-results-v2.db")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := database.SuspendedTasks[0].Snapshot.VM
	saved := snapshot.Frames[0]
	if saved.Rebuild == nil || saved.Rebuild.Legacy {
		t.Fatal("fixture did not carry a Barn v2 rebuild record")
	}
	machine, err := restoreReloaded(t, registry, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	frame := machine.CurrentFrame()
	if got := frame.Program.Fingerprint(); got != saved.Rebuild.Fingerprint {
		t.Fatalf("restored program fingerprint = %x, want %x", got, saved.Rebuild.Fingerprint)
	}

	// A v1 record stores the same compiled program and slot-placed locals.
	legacy := *snapshot
	legacy.Frames = slices.Clone(snapshot.Frames)
	legacy.Frames[0].Program = cloneProgram(frame.Program)
	legacy.Frames[0].Locals = slices.Clone(frame.Locals)
	legacy.Frames[0].Rebuild = &task.RebuildSnapshot{Legacy: true}
	legacyMachine, err := restoreReloaded(t, registry, &legacy)
	if err != nil {
		t.Fatalf("restore v1 frame: %v", err)
	}
	for _, resumed := range []*VM{machine, legacyMachine} {
		resumed.Task = task.NewState(1, resumed.Context.Player, resumed.TickLimit, 1)
		if result := resumed.Resume(); result.Flow != types.FlowSuspend {
			t.Fatalf("expected the second loop suspension, got %+v", result)
		}
		if result := resumed.Resume(); result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(6)) {
			t.Fatalf("resumed loop returned %+v, want 6", result)
		}
	}

	// A future checkpoint can map the running old bytecode back to Toast's
	// layout, which is then lowered in the new mode on restore.
	exportMachine, err := restoreReloaded(t, registry, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	exportMachine.Task = task.NewState(1, exportMachine.Context.Player, exportMachine.TickLimit, 1)
	if result := exportMachine.Resume(); result.Flow != types.FlowSuspend {
		t.Fatalf("expected the second loop suspension before export, got %+v", result)
	}
	exported, err := ExportNativeSnapshot(exportMachine.PersistenceVMSnapshot(), exportMachine.Task.GetCallStack(), registry.Compiler())
	if err != nil {
		t.Fatalf("export restored legacy loop to Toast form: %v", err)
	}
	roundTrip, err := restoreReloaded(t, registry, exported)
	if err != nil {
		t.Fatalf("restore native loop export: %v", err)
	}
	if result := roundTrip.Resume(); result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(6)) {
		t.Fatalf("resumed native loop returned %+v, want 6", result)
	}

	for _, isV1 := range []bool{false, true} {
		bad := *snapshot
		bad.Frames = slices.Clone(snapshot.Frames)
		if isV1 {
			bad.Frames[0] = legacy.Frames[0]
			bad.Frames[0].Program.Code = slices.Clone(legacy.Frames[0].Program.Code)
			bad.Frames[0].Program.Code[0] ^= 1
		} else {
			rebuild := *bad.Frames[0].Rebuild
			rebuild.Fingerprint[0] ^= 1
			bad.Frames[0].Rebuild = &rebuild
		}
		_, err := restoreReloaded(t, registry, &bad)
		var mismatch *ProgramMismatchError
		if !errors.As(err, &mismatch) {
			t.Fatalf("invalid checkpoint accepted or returned %v (v1=%t)", err, isV1)
		}
	}
}

func TestNewLoopCheckpointUsesFewerLocals(t *testing.T) {
	registry := rebuildRegistry(t)
	database, err := dbformat.LoadDatabaseReadOnly("testdata/legacy-loop-results-v2.db")
	if err != nil {
		t.Fatal(err)
	}
	source := database.SuspendedTasks[0].Snapshot.VM.Frames[0].Program.Source
	snapshot := reloadSuspended(t, registry, strings.Join(source, "\n"))
	machine, err := restoreReloaded(t, registry, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if frame := machine.CurrentFrame(); frame.Program.NumLocals != 6 || len(frame.Program.Code) != 79 {
		t.Fatalf("new layout = %d locals and %d code bytes, want 6 and 79", frame.Program.NumLocals, len(frame.Program.Code))
	}
}

func BenchmarkLoopResultTemporaries(b *testing.B) {
	source := "total = 0;\n" +
		strings.Repeat("while (0) endwhile\nfor value in ({1, 2}) total = total + value; endfor\n", 48) +
		"return total;"
	registry := BuildVMRegistry()
	lines := strings.Split(source, "\n")
	program, diagnostics := registry.Compiler().CompileMOO(lines)
	if len(diagnostics) != 0 {
		b.Fatalf("compile: %v", diagnostics)
	}
	legacy, err := registry.Compiler().RebuildLegacyLoopResults(lines, bytecode.Origin{})
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		program *bytecode.Program
	}{{"legacy", legacy}, {"current", program}} {
		b.Run(tc.name, func(b *testing.B) {
			session := newTestSession(registry)
			b.Cleanup(func() { _ = session.Close() })
			store := newBenchStore(b)
			b.ReportAllocs()
			for b.Loop() {
				machine := AcquireVM(store, session)
				machine.Context = task.NewContext()
				result := machine.Run(tc.program)
				ReleaseVM(machine)
				if result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(144)) {
					b.Fatalf("loop result = %+v, want 144", result)
				}
			}
			b.ReportMetric(float64(tc.program.NumLocals), "locals")
			b.ReportMetric(float64(len(tc.program.Code)), "code-B")
		})
	}
}

// legacyFrame turns a v2 reloaded frame into what the reader makes of the
// same frame written by marker v1: the stored program and slot-placed locals.
func legacyFrame(t *testing.T, registry *builtins.Registry, frame task.VMFrameSnapshot) task.VMFrameSnapshot {
	t.Helper()
	program, err := registry.Compiler().Rebuild(frame.Program.Source, frame.Program.Origin)
	if err != nil {
		t.Fatal(err)
	}
	locals := make([]types.Value, program.NumLocals)
	for i := range locals {
		locals[i] = types.Unbound
	}
	for i, name := range frame.Program.VarNames {
		for slot, declared := range program.VarNames {
			if declared == name {
				locals[slot] = frame.Locals[i]
			}
		}
	}
	for _, internal := range frame.Rebuild.Internal {
		locals[internal.Slot] = internal.Value
	}
	legacy := frame
	legacy.Program = cloneProgram(program)
	legacy.Program.Origin = bytecode.Origin{} // v1 never recorded it
	legacy.Locals = locals
	legacy.Rebuild = &task.RebuildSnapshot{Legacy: true}
	return legacy
}

func TestRebuildAcceptsLegacyFrameEqualToCompilerOutput(t *testing.T) {
	registry := rebuildRegistry(t)
	snapshot := reloadSuspended(t, registry, "for x in ({1, 2}) suspend(0); endfor return 1;")
	snapshot.Frames[0] = legacyFrame(t, registry, snapshot.Frames[0])
	if _, err := restoreReloaded(t, registry, snapshot); err != nil {
		t.Fatalf("legacy frame equal to compiler output refused: %v", err)
	}
	// A legacy fork frame: its stored code is a fork body of its source.
	root, _ := registry.Compiler().CompileMOO([]string{"fork (0) a = 1; fork (0) suspend(0); endfork endfork return 2;"})
	nested := root.ExtractFork(2)
	snapshot = &task.VMSnapshot{MaxStackDepth: 50, Frames: []task.VMFrameSnapshot{{
		Program: cloneProgram(nested),
		Locals:  make([]types.Value, nested.NumLocals),
		Rebuild: &task.RebuildSnapshot{Legacy: true},
	}}}
	snapshot.Frames[0].Program.Origin = bytecode.Origin{}
	for i := range snapshot.Frames[0].Locals {
		snapshot.Frames[0].Locals[i] = types.Unbound
	}
	machine, err := restoreReloaded(t, registry, snapshot)
	if err != nil {
		t.Fatalf("legacy fork frame refused: %v", err)
	}
	if got := machine.CurrentFrame().Program.Origin.Fork; got != 2 {
		t.Fatalf("legacy fork frame rebuilt as fork %d, want 2", got)
	}
}

func TestRebuildRefusesTamperedLegacyFrame(t *testing.T) {
	registry := rebuildRegistry(t)
	tamper := map[string]func(*task.VMFrameSnapshot){
		"code": func(frame *task.VMFrameSnapshot) {
			frame.Program.Code = append([]byte{immediateByte(1), byte(bytecode.OP_POP)}, frame.Program.Code...)
		},
		"constant": func(frame *task.VMFrameSnapshot) { frame.Program.Constants[0] = types.NewStr("other") },
	}
	for name, mutate := range tamper {
		snapshot := reloadSuspended(t, registry, "x = \"s\"; suspend(0); return x;")
		frame := legacyFrame(t, registry, snapshot.Frames[0])
		frame.Program.Code = append([]byte(nil), frame.Program.Code...)
		frame.Program.Constants = append([]types.Value(nil), frame.Program.Constants...)
		mutate(&frame)
		snapshot.Frames[0] = frame
		_, err := restoreReloaded(t, registry, snapshot)
		var mismatch *ProgramMismatchError
		if !errors.As(err, &mismatch) {
			t.Fatalf("%s: restore error = %v, want ProgramMismatchError", name, err)
		}
	}
}

// A task saved while Barn named each variable as lowering first declared it
// (before it took Toast's spelling) restores with those names and runs on.
func TestTaskSavedWithDeclaredSpellingsRestores(t *testing.T) {
	registry := rebuildRegistry(t)
	source := "r = 0; for X in ({1, 2}) suspend(0); r = r + x; endfor return r;"
	lines := strings.Split(source, "\n")
	var declared *bytecode.Program
	registry.Compiler().MatchDeclaredSpellings(lines, bytecode.Origin{}, func(candidate *bytecode.Program) bool {
		declared = candidate
		return true
	})
	current, diagnostics := registry.Compiler().CompileMOO(lines)
	if len(diagnostics) != 0 || declared == nil {
		t.Fatalf("compile: %v, declared program %v", diagnostics, declared)
	}
	if !slices.Contains(declared.VarNames, "X") || !slices.Contains(current.VarNames, "x") {
		t.Fatalf("declared names %v, current %v; want X then x", declared.VarNames, current.VarNames)
	}

	snapshot := reloadSuspended(t, registry, source)
	frame := &snapshot.Frames[0]
	rebuild := *frame.Rebuild
	rebuild.Fingerprint = declared.Fingerprint()
	frame.Rebuild = &rebuild
	frame.Program.VarNames = slices.Clone(frame.Program.VarNames)
	for index, name := range frame.Program.VarNames {
		if strings.EqualFold(name, "x") {
			frame.Program.VarNames[index] = "X"
		}
	}
	machine, err := restoreReloaded(t, registry, snapshot)
	if err != nil {
		t.Fatalf("restore task saved with declared spellings: %v", err)
	}
	if got := machine.CurrentFrame().Program.VarNames; !slices.Equal(got, declared.VarNames) {
		t.Fatalf("restored names %v, want %v", got, declared.VarNames)
	}
	machine.Task = task.NewState(1, machine.Context.Player, machine.TickLimit, 1)
	if result := machine.Resume(); result.Flow != types.FlowSuspend {
		t.Fatalf("expected the second suspension, got %+v", result)
	}
	if result := machine.Resume(); result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(3)) {
		t.Fatalf("resumed task returned %+v, want 3", result)
	}
}
