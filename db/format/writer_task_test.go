package format

import (
	"bufio"
	"bytes"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestSuspendedCheckpointWritesToastIndefiniteTimestamp(t *testing.T) {
	for _, seconds := range []int64{-1, task.IndefiniteSuspendStartTime.Unix(), math.MaxInt64} {
		var output bytes.Buffer
		writer := NewWriter(&output, store.NewStore().Snapshot())
		writer.SetTaskSnapshots(nil, []task.Snapshot{{
			ID: 72, State: task.TaskSuspended, StartTime: time.Unix(seconds, 0),
			ReadingPlayer: types.ObjNothing,
			VM: &task.VMSnapshot{Frames: []task.VMFrameSnapshot{{
				Program: bytecode.Program{Source: []string{"suspend();"}},
			}}},
		}})
		if err := writer.writeSuspendedTasks(); err != nil {
			t.Fatal(err)
		}
		if err := writer.Flush(); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(output.String(), "1 suspended tasks\n9223372036854775807 72 ") {
			t.Fatalf("saved %d as %q", seconds, output.String())
		}
		database := &Database{Version: 17}
		if err := database.readSuspendedTasks(bufio.NewReader(&output)); err != nil {
			t.Fatal(err)
		}
		if got := database.SuspendedTasks[0].Snapshot.StartTime.Unix(); got != math.MaxInt64 {
			t.Fatalf("reload of %d returned %d", seconds, got)
		}
	}
}

func TestWriteVMFrameDefinesCompositeOwnedWaifBeforeDirectAlias(t *testing.T) {
	waif := types.NewWaif(9, 3)
	frame := task.VMFrameSnapshot{
		Program: bytecode.Program{
			Source:    []string{"state = {WAIF};", "suspend(60);"},
			VarNames:  []string{"WAIF", "state"},
			NumLocals: 2,
		},
		Locals: []types.Value{waif, types.NewList([]types.Value{waif})},
	}
	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	if err := writer.writeVMFrame(frame, types.ActivationFrame{}); err != nil {
		t.Fatalf("writeVMFrame: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	output := buf.String()
	header := strings.Index(output, "2 variables\n")
	if header < 0 {
		t.Fatalf("runtime environment header missing:\n%s", output)
	}
	environment := output[header:]
	if !strings.HasPrefix(environment, "2 variables\nstate\n4\n1\n13\nc 0\n") {
		t.Fatalf("composite owner was not the WAIF definition site:\n%s", environment)
	}
	if stateIndex, directIndex := strings.Index(environment, "\nstate\n"), strings.Index(environment, "\nWAIF\n"); stateIndex < 0 || directIndex < 0 || stateIndex >= directIndex {
		t.Fatalf("runtime variable order does not place state before direct WAIF alias:\n%s", environment)
	}
}

func TestWriteQueuedTasksUsesTaskSnapshots(t *testing.T) {
	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	writer.SetTaskSnapshots([]task.Snapshot{{
		ID:         5,
		Owner:      2,
		StartTime:  time.Unix(123, 600_000_000),
		Programmer: 3,
		VerbLoc:    6,
		VerbName:   "tick",
		This:       4,
		CallStack: []types.ActivationFrame{{
			This:       4,
			ThisValue:  types.None,
			Player:     2,
			Programmer: 3,
			VerbLoc:    6,
			Verb:       "tick",
			StoredVerb: "t*ick",
			LineNumber: 9,
		}},
		Fork: &task.ForkSnapshot{
			VariableNames: []string{"x"},
			FirstLine:     9,
			Variables: map[string]types.Value{
				"x": types.NewInt(1),
			},
			SourceLines: []string{"x = 1;"},
		},
	}}, nil)

	if err := writer.writeQueuedTasks(); err != nil {
		t.Fatalf("writeQueuedTasks failed: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	got := buf.String()
	for _, want := range []string{
		"1 queued tasks\n",
		// Toast tasks.cc::write_forked_task writes the rounded start time
		// before the task id: "0 <line> <start> <id>".
		"0 9 124 5\n",
		// Toast execute.cc::write_activ_as_pi starts with typed INT -111.
		"0 9 124 5\n0\n-111\n",
		// Toast preserves the historical activation-header sentinels and
		// ends the line with the definer's type code (1, an object).
		"4 -7 -8 2 -9 3 6 -10 1\n",
		// Toast persists the invoked verb and stored verb name separately.
		"No\nMore\nParse\nInfos\ntick\nt*ick\n",
		"1 variables\nx\n0\n1\n",
		"x = 1;\n.\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("queued task output missing %q in:\n%s", want, got)
		}
	}
}

// Toast's write_activ_as_pi passes the 16-byte Var a.vloc to one integer
// conversion, so a suspended activation's line also ends in the definer's
// type code and never in the activation's debug flag.
func TestWriteSuspendedActivationLineEndsInDefinerTypeCode(t *testing.T) {
	for _, debug := range []bool{true, false} {
		var buf bytes.Buffer
		writer := NewWriter(&buf, store.NewStore().Snapshot())
		frame := task.VMFrameSnapshot{This: 7, ThisValue: types.NewObj(7), Player: 2, Verb: "inner", VerbLoc: 6, VerbDebug: debug}
		if err := writer.writeVMActivationAsPI(frame, types.ActivationFrame{Programmer: 3}); err != nil {
			t.Fatalf("writeVMActivationAsPI: %v", err)
		}
		if err := writer.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}
		if want := "\n7 -7 -8 2 -9 3 6 -10 1\n"; !strings.Contains(buf.String(), want) {
			t.Fatalf("VerbDebug %v: suspended activation missing %q in:\n%s", debug, want, buf.String())
		}
	}
}

func TestWriteQueuedTasksRejectsUnserializableSnapshot(t *testing.T) {
	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	writer.SetTaskSnapshots([]task.Snapshot{{
		ID: 17,
	}}, nil)

	if err := writer.writeQueuedTasks(); err == nil {
		t.Fatal("writeQueuedTasks succeeded after silently dropping task 17")
	}
}

func TestWriteSuspendedTasksRejectsLossyCheckpoint(t *testing.T) {
	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	writer.SetTaskSnapshots(nil, []task.Snapshot{{
		ID:            23,
		ReadingPlayer: types.ObjNothing,
	}})

	if err := writer.writeSuspendedTasks(); err == nil {
		t.Fatal("writeSuspendedTasks succeeded after silently dropping task 23")
	}
}

func TestSuspendedVMWriterReaderPreservesReadyContinuation(t *testing.T) {
	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	writer.SetTaskSnapshots(nil, []task.Snapshot{{
		ID:            23,
		Owner:         2,
		State:         task.TaskQueued,
		ReadingPlayer: types.ObjNothing,
		StartTime:     time.Unix(456, 600*time.Millisecond.Nanoseconds()),
		WakeValue: types.NewMap([][2]types.Value{{
			types.NewStr("resume-kind"),
			types.NewList([]types.Value{types.NewStr("typed"), types.NewErr(types.E_RANGE)}),
		}}),
		TaskLocal: types.NewStr("task-local"),
		CallStack: []types.ActivationFrame{{
			This:       7,
			ThisValue:  types.NewObj(7),
			Player:     2,
			Programmer: 3,
			Caller:     8,
			Verb:       "inner",
			StoredVerb: "inner",
			VerbLoc:    7,
		}},
		VM: &task.VMSnapshot{
			MaxStackDepth: 77,
			Frames: []task.VMFrameSnapshot{{
				Program: bytecode.Program{
					Code:      []byte{byte(bytecode.OP_RETURN_NONE), byte(bytecode.OP_END_FINALLY_WIDE), 0, 0, 0, 1},
					Constants: []types.Value{types.NewInt(91)},
					VarNames:  []string{"zeta", "alpha"},
					LineInfo:  []bytecode.LineEntry{{StartIP: 0, Line: 4}},
					NumLocals: 2,
					Source:    []string{"return;"},
				},
				IP:         1,
				Locals:     []types.Value{types.NewInt(1), types.Unbound},
				Stack:      []types.Value{types.NewStr("operand")},
				This:       7,
				ThisValue:  types.NewObj(7),
				Player:     2,
				Verb:       "inner",
				StoredVerb: "inner",
				Caller:     8,
				VerbLoc:    7,
				Args:       []types.Value{types.NewInt(5)},
				ExceptStack: []bytecode.Handler{{
					Type:       bytecode.HandlerExcept,
					HandlerIP:  0,
					Codes:      []types.ErrorCode{types.E_DIV},
					VarIndex:   1,
					StackDepth: 1,
				}},
				PendingReasons:  []task.PendingReasonSnapshot{{Kind: task.PendingReturn, FinallyIP: 1, Value: types.NewInt(73)}},
				VerbDebug:       true,
				IsVerbCall:      true,
				SavedThisObj:    9,
				SavedThisValue:  types.NewObj(9),
				SavedVerb:       "outer",
				SavedProgrammer: 4,
				SavedIsWizard:   true,
				MoveContinuation: &task.MoveContinuationSnapshot{
					Stage:         2,
					What:          types.NewObj(12),
					Where:         types.NewObj(11),
					OldLocation:   types.NewObj(10),
					Position:      3,
					Decentralized: true,
				},
				RecycleContinuation: &task.RecycleContinuationSnapshot{
					Object:      types.NewObj(20),
					OldParents:  []types.ObjID{1, 2},
					OldChildren: []types.ObjID{3},
					OldContents: []types.ObjID{4, 5},
					OldLocation: 6,
				},
			}},
		},
	}})

	if err := writer.writeSuspendedTasks(); err != nil {
		t.Fatalf("writeSuspendedTasks: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	database := &Database{Version: 17}
	if err := database.readSuspendedTasks(bufio.NewReader(bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("readSuspendedTasks: %v", err)
	}
	if len(database.SuspendedTasks) != 1 {
		t.Fatalf("suspended task count = %d, want 1", len(database.SuspendedTasks))
	}
	got := database.SuspendedTasks[0].Snapshot
	if got.ID != 23 || got.State != task.TaskQueued || got.VM.MaxStackDepth != 77 {
		t.Fatalf("restored task header = id %d state %v max %d", got.ID, got.State, got.VM.MaxStackDepth)
	}
	if got.StartTime.Unix() != 457 {
		t.Fatalf("restored suspended start time = %d, want rounded 457", got.StartTime.Unix())
	}
	if !got.WakeValue.Equal(types.NewMap([][2]types.Value{{
		types.NewStr("resume-kind"),
		types.NewList([]types.Value{types.NewStr("typed"), types.NewErr(types.E_RANGE)}),
	}})) {
		t.Fatalf("wake value = %v", got.WakeValue)
	}
	frame := got.VM.Frames[0]
	// Only bound named locals travel; restore places them in the rebuilt
	// program's slots.
	if !slices.Equal(frame.Program.VarNames, []string{"zeta"}) || len(frame.Locals) != 1 || !frame.Locals[0].Equal(types.NewInt(1)) {
		t.Fatalf("locals = %#v, names = %#v", frame.Locals, frame.Program.VarNames)
	}
	if frame.Stack[0].Str() != "operand" || len(frame.ExceptStack) != 1 {
		t.Fatalf("stack/handlers = %#v / %#v", frame.Stack, frame.ExceptStack)
	}
	if frame.SavedVerb != "outer" || frame.SavedProgrammer != 4 || !frame.SavedIsWizard {
		t.Fatalf("saved context = %#v", frame)
	}
	if frame.MoveContinuation == nil || frame.MoveContinuation.Stage != 2 ||
		frame.MoveContinuation.What.ID() != 12 || frame.MoveContinuation.Where.ID() != 11 ||
		frame.MoveContinuation.OldLocation.ID() != 10 || frame.MoveContinuation.Position != 3 ||
		!frame.MoveContinuation.Decentralized {
		t.Fatalf("move continuation = %#v", frame.MoveContinuation)
	}
	if len(frame.PendingReasons) != 1 || !frame.PendingReasons[0].Value.Equal(types.NewInt(73)) {
		t.Fatalf("pending return = %#v", frame.PendingReasons)
	}
	if frame.RecycleContinuation == nil || !frame.RecycleContinuation.Object.Equal(types.NewObj(20)) ||
		!slices.Equal(frame.RecycleContinuation.OldParents, []types.ObjID{1, 2}) ||
		!slices.Equal(frame.RecycleContinuation.OldChildren, []types.ObjID{3}) ||
		!slices.Equal(frame.RecycleContinuation.OldContents, []types.ObjID{4, 5}) ||
		frame.RecycleContinuation.OldLocation != 6 {
		t.Fatalf("recycle continuation = %#v", frame.RecycleContinuation)
	}
}

func TestInterruptedReadingTaskWriterReaderSuspendsEIntrptContinuation(t *testing.T) {
	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	writer.SetTaskSnapshots(nil, []task.Snapshot{{
		ID:            29,
		Owner:         2,
		State:         task.TaskSuspended,
		ReadingPlayer: -7,
		TaskLocal:     types.NewStr("read-local"),
		CallStack: []types.ActivationFrame{{
			This:       7,
			ThisValue:  types.NewObj(7),
			Player:     2,
			Programmer: 3,
			VerbLoc:    7,
			Verb:       "blocked_read",
			StoredVerb: "blocked_read",
		}},
		VM: &task.VMSnapshot{
			MaxStackDepth: 41,
			Frames: []task.VMFrameSnapshot{{
				Program: bytecode.Program{
					Code:     []byte{byte(bytecode.OP_RETURN_NONE)},
					Source:   []string{"return;"},
					LineInfo: []bytecode.LineEntry{{StartIP: 0, Line: 1}},
				},
				This:       7,
				ThisValue:  types.NewObj(7),
				Player:     2,
				Verb:       "blocked_read",
				StoredVerb: "blocked_read",
				VerbLoc:    7,
			}},
		},
	}})

	if err := writer.writeSuspendedTasks(); err != nil {
		t.Fatalf("writeSuspendedTasks: %v", err)
	}
	if err := writer.writeInterruptedTasks(); err != nil {
		t.Fatalf("writeInterruptedTasks: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	output := buf.String()
	if !strings.HasPrefix(output, "0 suspended tasks\n1 interrupted tasks\n29 interrupted reading task\n") {
		t.Fatalf("task section headers = %q", output)
	}

	database := &Database{Version: 17}
	reader := bufio.NewReader(bytes.NewReader(buf.Bytes()))
	if err := database.readSuspendedTasks(reader); err != nil {
		t.Fatalf("readSuspendedTasks: %v", err)
	}
	if err := database.readInterruptedTasks(reader); err != nil {
		t.Fatalf("readInterruptedTasks: %v", err)
	}
	if len(database.SuspendedTasks) != 1 {
		t.Fatalf("restored interrupted task count = %d, want 1", len(database.SuspendedTasks))
	}
	got := database.SuspendedTasks[0].Snapshot
	if got.ID != 29 || got.State != task.TaskSuspended {
		t.Fatalf("restored task header = id %d state %v", got.ID, got.State)
	}
	if !got.WakeValue.Equal(types.NewErr(types.E_INTRPT)) {
		t.Fatalf("wake value = %v, want E_INTRPT", got.WakeValue)
	}
	if !got.TaskLocal.Equal(types.NewStr("read-local")) {
		t.Fatalf("task local = %v", got.TaskLocal)
	}
	if got.VM == nil || got.VM.MaxStackDepth != 41 || len(got.VM.Frames) != 1 {
		t.Fatalf("restored VM = %#v", got.VM)
	}
}

func TestInterruptedExecTaskWriterReaderSuspendsEIntrptContinuation(t *testing.T) {
	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	writer.SetTaskSnapshots(nil, []task.Snapshot{{
		ID:              31,
		Owner:           2,
		State:           task.TaskSuspended,
		ReadingPlayer:   types.ObjNothing,
		IsExecSuspended: true,
		ExecCommandName: "executables/sleep",
		TaskLocal:       types.NewStr("exec-local"),
		CallStack: []types.ActivationFrame{{
			This:       7,
			ThisValue:  types.NewObj(7),
			Player:     2,
			Programmer: 3,
			VerbLoc:    7,
			Verb:       "wait_exec",
			StoredVerb: "wait_exec",
		}},
		VM: &task.VMSnapshot{
			MaxStackDepth: 43,
			Frames: []task.VMFrameSnapshot{{
				Program: bytecode.Program{
					Code:     []byte{byte(bytecode.OP_RETURN_NONE)},
					Source:   []string{"return;"},
					LineInfo: []bytecode.LineEntry{{StartIP: 0, Line: 1}},
				},
				This:       7,
				ThisValue:  types.NewObj(7),
				Player:     2,
				Verb:       "wait_exec",
				StoredVerb: "wait_exec",
				VerbLoc:    7,
			}},
		},
	}})

	if err := writer.writeSuspendedTasks(); err != nil {
		t.Fatalf("writeSuspendedTasks: %v", err)
	}
	if err := writer.writeInterruptedTasks(); err != nil {
		t.Fatalf("writeInterruptedTasks: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	output := buf.String()
	if !strings.HasPrefix(output, "0 suspended tasks\n1 interrupted tasks\n31 executables/sleep\n") {
		t.Fatalf("task section headers = %q", output)
	}

	database := &Database{Version: 17}
	reader := bufio.NewReader(bytes.NewReader(buf.Bytes()))
	if err := database.readSuspendedTasks(reader); err != nil {
		t.Fatalf("readSuspendedTasks: %v", err)
	}
	if err := database.readInterruptedTasks(reader); err != nil {
		t.Fatalf("readInterruptedTasks: %v", err)
	}
	if len(database.SuspendedTasks) != 1 {
		t.Fatalf("restored interrupted task count = %d, want 1", len(database.SuspendedTasks))
	}
	got := database.SuspendedTasks[0].Snapshot
	if got.ID != 31 || got.State != task.TaskSuspended {
		t.Fatalf("restored task header = id %d state %v", got.ID, got.State)
	}
	if !got.WakeValue.Equal(types.NewErr(types.E_INTRPT)) {
		t.Fatalf("wake value = %v, want E_INTRPT", got.WakeValue)
	}
	if !got.TaskLocal.Equal(types.NewStr("exec-local")) {
		t.Fatalf("task local = %v", got.TaskLocal)
	}
	if got.VM == nil || got.VM.MaxStackDepth != 43 || len(got.VM.Frames) != 1 {
		t.Fatalf("restored VM = %#v", got.VM)
	}
}

func TestHTTPReadingTaskUsesInterruptedSection(t *testing.T) {
	writer := NewWriter(&bytes.Buffer{}, store.NewStore().Snapshot())
	writer.SetTaskSnapshots(nil, []task.Snapshot{{
		ID:                  37,
		ReadingPlayer:       types.ObjNothing,
		IsHTTPReadSuspended: true,
	}})

	if len(writer.suspendedTasks) != 0 || len(writer.interruptedTasks) != 1 {
		t.Fatalf(
			"task sections = %d suspended, %d interrupted; want 0, 1",
			len(writer.suspendedTasks),
			len(writer.interruptedTasks),
		)
	}
}

func TestWriteQueuedTaskPreservesProgramVariableOrder(t *testing.T) {
	queued := task.NewState(31, 2, 100, 1)
	queued.StartTime = time.Unix(123, 0)
	queued.Programmer = 3
	queued.This = 4
	queued.VerbLoc = 6
	queued.VerbName = "tick"
	queued.PushFrame(types.ActivationFrame{
		This:       4,
		ThisValue:  types.None,
		Player:     2,
		Programmer: 3,
		VerbLoc:    6,
		Verb:       "tick",
	})
	queued.ForkInfo = &types.ForkInfo{
		Body: &bytecode.ForkBody{Parent: &bytecode.Program{
			VarNames: []string{"z", "a"},
			LineInfo: []bytecode.LineEntry{{StartIP: 0, Line: 1}},
		}, Offset: 0, Length: 0},
		Variables: map[string]types.Value{
			"z": types.NewInt(1),
			"a": types.NewInt(2),
		},
		SourceLines: []string{"return z;"},
	}

	const orderedEnvironment = "2 variables\nz\n0\n1\na\n0\n2\n"
	for i := 0; i < 64; i++ {
		var buf bytes.Buffer
		writer := NewWriter(&buf, store.NewStore().Snapshot())
		writer.SetTaskSnapshots([]task.Snapshot{queued.PersistenceSnapshotLocked()}, nil)
		if err := writer.writeQueuedTasks(); err != nil {
			t.Fatalf("writeQueuedTasks iteration %d: %v", i, err)
		}
		if err := writer.Flush(); err != nil {
			t.Fatalf("Flush iteration %d: %v", i, err)
		}
		if !strings.Contains(buf.String(), orderedEnvironment) {
			t.Fatalf("iteration %d runtime environment is not in program order:\n%s", i, buf.String())
		}
	}
}

func TestWriteQueuedTaskPreservesAnonymousThisValue(t *testing.T) {
	queued := task.NewState(37, 2, 100, 1)
	queued.StartTime = time.Unix(123, 0)
	queued.Programmer = 3
	queued.This = 4
	queued.VerbLoc = 6
	queued.VerbName = "tick"
	queued.PushFrame(types.ActivationFrame{
		This:       4,
		ThisValue:  types.NewAnon(44),
		Player:     2,
		Programmer: 3,
		VerbLoc:    6,
		Verb:       "tick",
	})
	queued.ForkInfo = &types.ForkInfo{
		Body: &bytecode.ForkBody{Parent: &bytecode.Program{
			LineInfo: []bytecode.LineEntry{{StartIP: 0, Line: 1}},
		}, Offset: 0, Length: 0},
		SourceLines: []string{"return this;"},
		ThisObj:     4,
		ThisValue:   types.NewAnon(44),
	}

	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	writer.SetTaskSnapshots([]task.Snapshot{queued.PersistenceSnapshotLocked()}, nil)
	if err := writer.writeQueuedTasks(); err != nil {
		t.Fatalf("writeQueuedTasks: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	if got := buf.String(); !strings.Contains(got, "0\n-111\n12\n44\n") {
		t.Fatalf("queued task lost anonymous this value:\n%s", got)
	}
}

func TestWriteQueuedTaskUsesForkProgramFirstLine(t *testing.T) {
	queued := task.NewState(43, 2, 100, 1)
	queued.StartTime = time.Unix(123, 0)
	queued.Programmer = 3
	queued.This = 4
	queued.VerbLoc = 6
	queued.VerbName = "tick"
	queued.PushFrame(types.ActivationFrame{
		This:       4,
		ThisValue:  types.None,
		Player:     2,
		Programmer: 3,
		VerbLoc:    6,
		Verb:       "tick",
		LineNumber: 99,
	})
	queued.ForkInfo = &types.ForkInfo{
		Body: &bytecode.ForkBody{Parent: &bytecode.Program{
			Code:     []byte{byte(bytecode.OP_RETURN_NONE)},
			LineInfo: []bytecode.LineEntry{{StartIP: 0, Line: 17}},
		}, Offset: 0, Length: 1},
		SourceLines: []string{"return 1;"},
	}

	var buf bytes.Buffer
	writer := NewWriter(&buf, store.NewStore().Snapshot())
	writer.SetTaskSnapshots([]task.Snapshot{queued.PersistenceSnapshotLocked()}, nil)
	if err := writer.writeQueuedTasks(); err != nil {
		t.Fatalf("writeQueuedTasks: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	if got := buf.String(); !strings.Contains(got, "0 17 123 43\n") {
		t.Fatalf("queued task header does not use fork program first line:\n%s", got)
	}
}
