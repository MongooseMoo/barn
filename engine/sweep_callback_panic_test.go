package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestDeferredSweepSettlesRecoveredRecycleCallback(t *testing.T) {
	store := newWaifRecycleStore(t, "sweep_callback_test();")
	var callback builtins.BuiltinFunc
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("sweep_callback_test", 0, 0, nil, &callback))

	var calls []*Task
	callback = func(exec *builtins.Execution, _ []types.Value) types.Result {
		entry := rt.taskManager.GetTask(exec.Task.ID)
		if entry == nil || entry.GetState() != task.TaskRunning || !entry.ReadinessSnapshot().ExecutionActive {
			t.Fatal("recycle callback did not have a registered running task")
		}
		if row, ok := store.DirectTxn().ReadTaskRow(entry.ID); !ok || row.Status != dbstore.TaskRowRunning {
			t.Fatalf("recycle callback task row = %+v, found %t, want running", row, ok)
		}
		select {
		case <-entry.Done:
			t.Fatal("recycle task completed during its callback")
		default:
		}
		calls = append(calls, entry)
		if len(calls) == 1 {
			panic("controlled recycle callback failure")
		}
		return types.Ok(types.NewInt(42))
	}
	assertSettled := func(entry *Task, want task.TaskState) {
		t.Helper()
		if got := entry.GetState(); got != want {
			t.Fatalf("recycle task state = %v, want %v", got, want)
		}
		if entry.ReadinessSnapshot().ExecutionActive {
			t.Fatal("recycle task retained its execution lease")
		}
		if unfinished := rt.taskManager.Unfinished(); len(unfinished) != 0 {
			t.Fatalf("unfinished tasks after recycle = %v", unfinished)
		}
		if row, found := store.DirectTxn().ReadTaskRow(entry.ID); found {
			t.Fatalf("recycle task row survived settlement: %+v", row)
		}
		select {
		case <-entry.Done:
		default:
			t.Fatal("recycle task Done was not closed after settlement")
		}
	}

	sweep := func() {
		rt.lifecycle.Mu.Lock()
		// Drive the sweep here, without racing the timer worker or depending
		// on the duration of the preceding sweep.
		rt.lifecycle.PendingSince = time.Now().Add(time.Hour)
		rt.lifecycle.LastGCSweep = time.Time{}
		rt.lifecycle.Mu.Unlock()
		rt.AdoptPendingFinalizations([]types.Value{types.NewWaif(9, 3)})
		rt.flushDeferredGC()
	}
	sweep()
	if len(calls) != 1 {
		t.Fatalf("first sweep invoked %d callbacks, want 1", len(calls))
	}
	assertSettled(calls[0], task.TaskKilled)

	sweep()
	if len(calls) != 2 {
		t.Fatalf("both sweeps invoked %d callbacks, want 2", len(calls))
	}
	assertSettled(calls[1], task.TaskCompleted)
}
