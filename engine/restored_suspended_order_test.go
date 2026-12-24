package engine

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast keeps tasks that come due in the same second in the order its
// checkpoint listed them: read_task_queue enqueues them in file order and
// enqueue_waiting puts a task after every task with the same start time
// (tasks.cc). Restored suspended tasks keep that order in Barn's queue, so
// queued_tasks() and the next checkpoint list them as the file did.
func TestRestoredSuspendedTasksKeepFileOrderForEqualTimes(t *testing.T) {
	store := checkpointTaskOrderStore(t)
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	outcome := rt.Eval(3, []string{
		`add_property(#0, "dispatches", {}, {#3, "rw"});`,
		`for i in [1..4]`,
		`  fork (0)`,
		`    suspend();`,
		`    #0.dispatches = {@#0.dispatches, task_id()};`,
		`  endfork`,
		`endfor`,
		`return 1;`,
	})
	if outcome.Panic != nil || outcome.Result.Flow != types.FlowReturn {
		t.Fatalf("setup eval: %+v", outcome)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, suspended := rt.TaskSnapshots()
		settled := len(suspended) == 4
		for _, s := range suspended {
			settled = settled && s.State == task.TaskSuspended
		}
		if settled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tasks never settled: %d suspended", len(suspended))
		}
		rt.ProcessReadyTasks()
	}
	queued, suspended := rt.TaskSnapshots()
	path := filepath.Join(t.TempDir(), "order.db")
	if err := dbformat.WriteCheckpoint(path, store, queued, suspended, nil); err != nil {
		t.Fatalf("write checkpoint: %v", err)
	}
	database, err := dbformat.LoadDatabaseReadOnly(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	// Every task is suspended indefinitely, so all four start times are
	// equal. List them in the opposite of task-ID order, as a Toast queue can.
	slices.Reverse(database.SuspendedTasks)
	var want []int64
	for _, saved := range database.SuspendedTasks {
		want = append(want, saved.Snapshot.ID)
	}
	if slices.IsSorted(want) {
		t.Fatalf("file order %v is task-ID order; the test needs another", want)
	}
	reloadedStore, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	restored := newTestRuntimeWithBuiltins(t, reloadedStore)
	defer restored.Stop()
	if err := restored.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	_, written := restored.TaskSnapshots()
	var got []int64
	for _, s := range written {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("restored suspended task order = %v, want the file's order %v", got, want)
	}
	listed := restored.Eval(3, []string{`return queued_tasks();`})
	if listed.Result.Flow != types.FlowReturn {
		t.Fatalf("queued_tasks(): %+v", listed)
	}
	var shown []int64
	for i := 1; i <= listed.Result.Val.Len(); i++ {
		shown = append(shown, listed.Result.Val.Get(i).Get(1).Int())
	}
	if !slices.Equal(shown, want) {
		t.Fatalf("queued_tasks() order = %v, want the file's order %v", shown, want)
	}

	// Give the same continuations a finite deadline. Advance the scheduler
	// clock explicitly so dispatch is independent of wall-clock rounding.
	for _, tied := range []bool{true, false} {
		start := time.Now().Add(time.Hour).Truncate(time.Second)
		for i, saved := range database.SuspendedTasks {
			saved.Snapshot.StartTime = start
			if !tied {
				saved.Snapshot.StartTime = start.Add(time.Duration(i) * time.Second)
			}
		}
		fresh, err := database.NewStoreFromDatabase()
		if err != nil {
			t.Fatal(err)
		}
		rt := newTestRuntimeWithWorkersAndBuiltins(t, fresh, config.Options{}, 1)
		defer rt.Stop()
		if err := rt.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
			t.Fatal(err)
		}
		_, next := rt.TaskSnapshots()
		var resaved, selected []int64
		for _, s := range next {
			resaved = append(resaved, s.ID)
		}
		now := start.Add(time.Minute)
		batch := rt.scheduler.Ready(now, rt.taskManager.Awake(now))
		for _, ready := range batch {
			selected = append(selected, ready.ID)
		}
		if !slices.Equal(resaved, want) || !slices.Equal(selected, want) {
			t.Fatalf("tied=%t file=%v resaved=%v selected=%v", tied, want, resaved, selected)
		}
		if ran := rt.runReadyTasks(batch); ran != len(want) {
			t.Fatalf("tied=%t dispatched %d, want %d", tied, ran, len(want))
		}
		effects := rt.Eval(3, []string{`return #0.dispatches;`}).Result
		if effects.Flow != types.FlowReturn || effects.Val.Len() != len(want) {
			t.Fatalf("tied=%t effects=%v, want %v", tied, effects, want)
		}
		for i, id := range want {
			if got := effects.Val.Get(i + 1).Int(); got != id {
				t.Fatalf("tied=%t effect %d: got task %d, want %d", tied, i, got, id)
			}
		}
	}
}
