package server

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func newOfflineUsageServer(t *testing.T) (*engine.Runtime, *InputProcessor) {
	t.Helper()
	store := dbstore.NewStore()
	for id := range types.ObjID(5) {
		addTestObject(t, store, id, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	}
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	t.Cleanup(processor.Stop)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	configureTestBuiltinHost(rt.Session(), func(host *builtins.Host) {
		host.ConnManager = cm
		host.InputForcer = processor
	})
	processor.Start()
	return rt, processor
}

// A player who has only waiting background work has an idle queue (ToastStunt
// tasks.cc bf_queue_info, NO_USAGE).
func TestQueueUsageOfPlayerWithOnlyBackgroundWork(t *testing.T) {
	rt, _ := newOfflineUsageServer(t)
	if got := rt.EvalCommandOutput(3, `set_task_perms(#4); fork (600) endfork set_task_perms(#3); q = queue_info(#4); return {q["connected"], q["usage"], q["num_bg_tasks"]};`); got != "{1, {false, -1, 1}}" {
		t.Fatal(got)
	}
}

// Players without a connection share a lane, but each has a queue of its own:
// a task that touches one of them does not make the others active.
func TestQueueUsageWhileAnotherPlayersQueueIsTouched(t *testing.T) {
	_, processor := newOfflineUsageServer(t)
	processor.restoreOfflineQueues(map[types.ObjID]offlineState{4: {HoldInput: true}})
	processor.restoreLines(0, []waitingLine{{Player: 4, Line: "held"}}, nil)
	processor.FreezeInput(2, 0, &task.State{})
	for range 2 {
		info, ok := processor.OfflineInputInfo(4, 0)
		if !ok || info.Bytes != 4 || info.Usage != -1 {
			t.Errorf("queue of #4 is %+v, %v, want 4 bytes and usage -1", info, ok)
		}
		// Now a line of #2's waits there as well.
		processor.restoreLines(0, []waitingLine{{Player: 2, Line: "x"}}, nil)
	}
	if info, ok := processor.OfflineInputInfo(2, 0); !ok || info.Usage != 0 {
		t.Errorf("queue of #2 is %+v, %v, want usage 0", info, ok)
	}
}

// While one player's line runs, only that player's queue is active.
func TestQueueUsageWhileAnotherPlayersLineRuns(t *testing.T) {
	_, processor := newOfflineUsageServer(t)
	lane := &inputLane{ready: make(chan struct{}, 1)}
	processor.workersMu.Lock()
	processor.workers[0] = lane // No worker: the test takes the line itself.
	processor.workersMu.Unlock()
	processor.restoreOfflineQueues(map[types.ObjID]offlineState{4: {HoldInput: true}})
	processor.restoreLines(0, []waitingLine{{Player: 4, Line: "held"}, {Player: 2, Line: "x"}}, nil)
	if input, ok := processor.dequeueLane(0, lane, 0); !ok || input.Player != 2 {
		t.Fatalf("took %+v, %v", input, ok)
	}
	for player, want := range map[types.ObjID]int64{2: 0, 4: -1} {
		if _, usage := processor.QueueInputInfo(player, 0); usage != want {
			t.Errorf("usage of #%d is %d, want %d", player, usage, want)
		}
	}
	processor.addOfflineUsage(lane, 2, 3*time.Second)
	processor.restoreLines(0, []waitingLine{{Player: 4, Line: "#$#now"}}, nil)
	if _, usage := processor.QueueInputInfo(4, 0); usage != 0 {
		t.Errorf("usage of #4 is %d after #2's three seconds", usage)
	}
}
