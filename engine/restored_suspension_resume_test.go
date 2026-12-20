package engine

import (
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestReadyNativeCheckpointPreservesTypedWakeValue(t *testing.T) {
	want := types.NewStr("saved resume value")
	_, reloaded := checkpointToastImport(t, func(rt *Runtime, id int64) []task.Snapshot {
		row, ok := rt.store.TaskRow(id)
		if !ok {
			t.Fatal("restored task has no row")
		}
		row.Status, row.Value, row.Version = dbstore.TaskRowQueued, want, row.Version+1
		rt.applyTaskRows([]dbstore.PublishedTaskRow{{ID: id, TaskRow: row}})
		_, suspended := rt.TaskSnapshots()
		if len(suspended) != 1 || suspended[0].State != task.TaskQueued || suspended[0].VM.Frames[0].Native == nil {
			t.Fatal("expected a queued continuation written in native form")
		}
		return suspended
	})
	saved := reloaded.SuspendedTasks[0].Snapshot
	if saved.State != task.TaskSuspended || !saved.WakeValue.Equal(want) {
		t.Fatalf("native checkpoint decoded state %v with wake value %v", saved.State, saved.WakeValue)
	}
	store, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	if err := rt.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	restored := rt.GetTask(saved.ID)
	ready := rt.scheduler.Ready(saved.StartTime.Add(time.Second), []*Task{restored})
	if len(ready) != 1 || ready[0] != restored {
		t.Fatalf("ready tasks = %v, want restored task %d", ready, saved.ID)
	}
	if got := restored.PersistenceSnapshot().WakeValue; !got.Equal(want) {
		t.Fatalf("wake value after timed admission = %v, want %v", got, want)
	}

	// A new ordinary timeout must not reuse a previous continuation's value.
	restored.Suspend(time.Second)
	if !restored.ResumeDue(time.Now().Add(2 * time.Second)) {
		t.Fatal("new timed suspension was not ready")
	}
	if got := restored.PersistenceSnapshot().WakeValue; !got.Equal(types.NewInt(0)) {
		t.Fatalf("new timed suspension returned %v, want 0", got)
	}
}

// A timed suspension restored from a checkpoint and resumed before its saved
// deadline is ready at once, as Toast's resume_task makes it (start_tv = 0).
// The checkpoint saves only the deadline; before the fix the loader also made
// it the task's StartTime, and readiness waits for the later of StartTime and
// WakeTime, so resume() held the task until the original deadline.
func TestRestoredTimedSuspensionResumedEarlyIsReadyNow(t *testing.T) {
	reloaded := barnCheckpointOfToastImport(t)
	store, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	saved := reloaded.SuspendedTasks[0]
	deadline := time.Now().Add(time.Hour)
	saved.Snapshot.StartTime = deadline
	if err := rt.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	restored := rt.GetTask(saved.Snapshot.ID)
	if restored == nil || restored.GetState() != task.TaskSuspended {
		t.Fatal("timed suspension was not restored suspended")
	}
	if entry, _ := restored.QueuedTaskSnapshot(nil, false, false); !entry.StartTime.Equal(deadline) {
		t.Fatalf("queued_tasks start = %v, want the saved deadline %v", entry.StartTime, deadline)
	}

	// resume() as a committed task row (builtins/tasks.go builtinResume).
	row, ok := store.TaskRow(saved.Snapshot.ID)
	if !ok {
		t.Fatal("restored task has no row")
	}
	row.Status, row.Value, row.Version = dbstore.TaskRowQueued, types.NewInt(42), row.Version+1
	rt.applyTaskRows([]dbstore.PublishedTaskRow{{ID: saved.Snapshot.ID, TaskRow: row}})

	now := time.Now()
	if restored.GetState() != task.TaskQueued {
		t.Fatalf("state after resume = %v, want queued", restored.GetState())
	}
	if ready := restored.ReadyDeadline(now); ready.IsZero() || ready.After(now) {
		t.Fatalf("resumed task ready at %v, want now (%v); saved deadline %v", ready, now, deadline)
	}
	if start, _, _ := restored.SchedulingSnapshot(); start.After(now) {
		t.Fatalf("resumed task's scheduling start %v is after now %v", start, now)
	}
}

func TestCheckpointDoesNotReindexInterruptedReader(t *testing.T) {
	const player types.ObjID = 7
	_, reloaded := checkpointToastImport(t, func(rt *Runtime, id int64) []task.Snapshot {
		reader := rt.GetTask(id)
		reader.SetReadingPlayer(player)
		if rt.taskManager.FindReadingTask(player) != reader {
			t.Fatal("suspended reader was missing before checkpoint")
		}
		_, suspended := rt.TaskSnapshots()
		return suspended
	})
	saved := reloaded.SuspendedTasks[0].Snapshot
	if saved.State != task.TaskSuspended || saved.StartTime.Unix() != 0 || !saved.WakeValue.Equal(types.NewErr(types.E_INTRPT)) {
		t.Fatalf("interrupted reader decoded as state %v with wake %v", saved.State, saved.WakeValue)
	}
	store, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	if err := rt.LoadSuspendedTasks(reloaded.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	if rt.GetTask(saved.ID) == nil || rt.taskManager.FindReadingTask(player) != nil {
		t.Fatal("restored continuation replaced an input waiter")
	}
}
