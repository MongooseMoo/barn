package task

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

func TestTransformPersistenceValuesMatchesQueuedAndSuspendedWriterSurfaces(t *testing.T) {
	anon := func(id types.ObjID) types.Value { return types.NewAnon(id) }
	queued := Snapshot{
		Fork: &ForkSnapshot{Variables: map[string]types.Value{
			"first":  anon(101),
			"second": anon(102),
		}},
		CallStack: []types.ActivationFrame{{ThisValue: anon(103)}},
	}
	suspended := Snapshot{
		// A yielded fork retains Fork metadata in memory, but the suspended-task
		// writer serializes its VM instead. This decoy must not become a root.
		Fork:          &ForkSnapshot{Variables: map[string]types.Value{"decoy": anon(999)}},
		ReadingPlayer: types.ObjNothing,
		WakeValue:     anon(201),
		TaskLocal:     anon(202),
		CallStack:     []types.ActivationFrame{{ThisValue: anon(998)}},
		VM: &VMSnapshot{Frames: []VMFrameSnapshot{{
			Program:        bytecode.Program{Constants: []types.Value{anon(203), anon(204)}},
			Locals:         []types.Value{anon(205)},
			Stack:          []types.Value{anon(206)},
			ThisValue:      anon(207),
			Args:           []types.Value{anon(208)},
			PendingReasons: []PendingReasonSnapshot{{Kind: PendingError, Error: VMErrorSnapshot{Present: true, Value: anon(209)}}, {Kind: PendingReturn, Value: anon(210)}, {Kind: PendingJump, Stack: []types.Value{anon(216)}}},
			SavedThisValue: anon(211),
			MoveContinuation: &MoveContinuationSnapshot{
				What: anon(212), Where: anon(213), OldLocation: anon(214),
			},
			RecycleContinuation: &RecycleContinuationSnapshot{Object: anon(215)},
		}}},
	}
	interrupted := Snapshot{
		IsHTTPReadSuspended: true,
		WakeValue:           anon(399),
		TaskLocal:           anon(301),
		VM: &VMSnapshot{Frames: []VMFrameSnapshot{{
			Locals: []types.Value{anon(302)},
		}}},
	}

	visited := make(map[types.ObjID]int)
	transform := func(value types.Value) types.Value {
		if value.Type() != types.TYPE_ANON {
			return value
		}
		visited[value.ID()]++
		return types.NewAnon(value.ID() + 1000)
	}
	queued.TransformPersistenceValues(transform)
	suspended.TransformPersistenceValues(transform)
	interrupted.TransformPersistenceValues(transform)

	for _, id := range []types.ObjID{101, 102, 103, 201, 202, 203, 204, 205, 206, 207, 208, 209, 210, 211, 212, 213, 214, 215, 216, 301, 302} {
		if got := visited[id]; got != 1 {
			t.Errorf("serialized value #%d visited %d times, want once", id, got)
		}
	}
	for _, id := range []types.ObjID{399, 998, 999} {
		if got := visited[id]; got != 0 {
			t.Errorf("non-serialized value #%d visited %d times, want zero", id, got)
		}
	}
	if got, want := queued.Fork.Variables["first"].ID(), types.ObjID(1101); got != want {
		t.Errorf("rewritten queued variable id = %d, want %d", got, want)
	}
	if got, want := suspended.VM.Frames[0].SavedThisValue.ID(), types.ObjID(1211); got != want {
		t.Errorf("rewritten saved-this id = %d, want %d", got, want)
	}
	if got, want := suspended.VM.Frames[0].PendingReasons[1].Value.ID(), types.ObjID(1210); got != want {
		t.Errorf("rewritten pending-return id = %d, want %d", got, want)
	}
	if got, want := suspended.VM.Frames[0].RecycleContinuation.Object.ID(), types.ObjID(1215); got != want {
		t.Errorf("rewritten recycle object id = %d, want %d", got, want)
	}
}

func TestPersistenceSnapshotCopiesMutableFields(t *testing.T) {
	task := NewStateFull(42, 7, nil, 100, 1)
	task.StartTime = time.Unix(123, 0)
	task.SetState(TaskQueued)
	task.IsExecSuspended = true
	task.ExecCommandName = "executables/sleep"
	task.IsHTTPReadSuspended = true
	task.ForkInfo = &types.ForkInfo{
		Variables: map[string]types.Value{
			"x": types.NewInt(1),
		},
		SourceLines: []string{"x = 1;"},
	}
	task.CallStack = []types.ActivationFrame{{
		This:   10,
		Verb:   "run",
		Args:   []types.Value{types.NewInt(2)},
		Player: 7,
	}}

	snapshot := task.PersistenceSnapshotLocked()

	task.ForkInfo.Variables["x"] = types.NewInt(99)
	task.ForkInfo.SourceLines[0] = "x = 99;"
	task.CallStack[0].Verb = "changed"
	task.CallStack[0].Args[0] = types.NewInt(100)

	if got, want := snapshot.Fork.Variables["x"].String(), types.NewInt(1).String(); got != want {
		t.Errorf("snapshot fork variable = %s, want %s", got, want)
	}
	if got, want := snapshot.Fork.SourceLines[0], "x = 1;"; got != want {
		t.Errorf("snapshot source line = %q, want %q", got, want)
	}
	if got, want := snapshot.CallStack[0].Verb, "run"; got != want {
		t.Errorf("snapshot call stack verb = %q, want %q", got, want)
	}
	if got, want := snapshot.CallStack[0].Args[0].String(), types.NewInt(2).String(); got != want {
		t.Errorf("snapshot call stack arg = %s, want %s", got, want)
	}
	if !snapshot.IsExecSuspended || snapshot.ExecCommandName != "executables/sleep" {
		t.Errorf("snapshot exec state = %t %q", snapshot.IsExecSuspended, snapshot.ExecCommandName)
	}
	if !snapshot.IsHTTPReadSuspended {
		t.Error("snapshot lost HTTP read suspension state")
	}

	snapshot.Fork.Variables["x"] = types.NewInt(3)
	snapshot.Fork.SourceLines[0] = "x = 3;"
	snapshot.CallStack[0].Verb = "snapshot-mutated"
	nextSnapshot := task.PersistenceSnapshotLocked()
	if got, want := nextSnapshot.Fork.Variables["x"].String(), types.NewInt(99).String(); got != want {
		t.Errorf("mutating snapshot changed task variable: got %s, want %s", got, want)
	}
	if got, want := nextSnapshot.Fork.SourceLines[0], "x = 99;"; got != want {
		t.Errorf("mutating snapshot changed task source line: got %q, want %q", got, want)
	}
	if got, want := nextSnapshot.CallStack[0].Verb, "changed"; got != want {
		t.Errorf("mutating snapshot changed task call stack: got %q, want %q", got, want)
	}
}

func TestQueuedTaskInfoRoundsStartTimeLikeCheckpoint(t *testing.T) {
	taskValue := NewState(72, 2, 1000, 1)
	taskValue.StartTime = time.Unix(100, 600*time.Millisecond.Nanoseconds())
	taskValue.PushFrame(types.ActivationFrame{
		This:       4,
		Player:     2,
		Programmer: 2,
		Verb:       "delayed",
		VerbLoc:    4,
	})

	info := taskValue.ToQueuedTaskInfo(false)
	if got, want := info.Get(2).Int(), int64(101); got != want {
		t.Fatalf("queued start time = %d, want rounded %d", got, want)
	}

	taskValue.Status = TaskSuspended
	taskValue.WakeTime = time.Unix(200, 600*time.Millisecond.Nanoseconds())
	info = taskValue.ToQueuedTaskInfo(false)
	if got, want := info.Get(2).Int(), int64(201); got != want {
		t.Fatalf("suspended wake time = %d, want rounded %d", got, want)
	}
}

func TestQueuedReadTaskUsesConnectionPlayerUntilWoken(t *testing.T) {
	const player, programmer types.ObjID = 2, 3
	for _, http := range []bool{false, true} {
		tk := NewState(72, programmer, 1000, 1)
		tk.Status = TaskSuspended
		tk.StartTime = IndefiniteSuspendStartTime
		reader, author := types.ObjID(player), types.ObjID(programmer)
		if http {
			tk.IsHTTPReadSuspended, tk.HTTPReadConnection = true, player
		} else {
			tk.ReadingPlayer = player
		}
		if _, visible := tk.QueuedTaskSnapshot(&author, false, true); visible {
			t.Fatalf("http=%t: reader counted for the verb programmer", http)
		}
		row, visible := tk.QueuedTaskSnapshot(&reader, false, false)
		if !visible || !row.Reading || row.Info.Get(2).Int() != -1 || row.Info.Get(5).Obj() != player {
			t.Fatalf("http=%t: player got row %+v, visible=%v", http, row, visible)
		}
		tk.Status, tk.wokenUnrun = TaskQueued, true
		tk.WakeTime = time.Unix(200, 0)
		row, visible = tk.QueuedTaskSnapshot(&author, false, false)
		if !visible || row.Reading || row.Info.Get(2).Int() != 200 || row.Info.Get(5).Obj() != programmer {
			t.Fatalf("http=%t: programmer got woken row %+v, visible=%v", http, row, visible)
		}
	}
}

func TestQueuedTaskBytesIncludeRetainedValues(t *testing.T) {
	tk := NewState(72, 2, 1000, 1)
	tk.Status = TaskQueued
	tk.ForkInfo = &types.ForkInfo{Variables: map[string]types.Value{"testing": types.NewStr("short")}}
	small := tk.ToQueuedTaskInfo(false).Get(10).Int()
	tk.ForkInfo.Variables["testing"] = types.NewStr("longer retained value")
	if large := tk.ToQueuedTaskInfo(false).Get(10).Int(); small <= 0 || large <= small {
		t.Fatalf("fork byte estimates small=%d large=%d", small, large)
	}

	tk.Status = TaskSuspended
	frame := types.ActivationFrame{RuntimeVariableSnapshot: &types.RuntimeVariableSnapshot{
		Names: []string{"testing"}, Values: []types.Value{types.NewStr("short")},
	}}
	tk.CallStack = []types.ActivationFrame{frame}
	small = tk.ToQueuedTaskInfo(false).Get(10).Int()
	tk.CallStack[0].RuntimeVariableSnapshot = &types.RuntimeVariableSnapshot{
		Names: []string{"testing"}, Values: []types.Value{types.NewStr("longer retained value")},
	}
	if large := tk.ToQueuedTaskInfo(false).Get(10).Int(); small <= 0 || large <= small {
		t.Fatalf("suspension byte estimates small=%d large=%d", small, large)
	}
}
