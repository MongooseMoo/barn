package engine

import (
	"path/filepath"
	"testing"
	"time"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// A wizard verb that sets player before it forks hands that value to every
// verb the fork body calls: Toast's fork copies the activation and its
// environment (execute.cc do_forked_task), and call_verb passes the caller's
// player variable when the caller's programmer is a wizard (execute.cc
// call_verb2: ENV_COPY(SLOT_PLAYER)), while callers() keeps the activation's
// player. A restored fork body that never names player must keep the saved
// value too: #51246:set_wakeup forks $physics:wake after player = $nothing.

// restoredForkPlayerRuntime gives #0 a "seen" property and a #0:who verb,
// owned by wizard #3, that records the player it was called with.
func restoredForkPlayerRuntime(t *testing.T) (*Runtime, *dbstore.Store) {
	t.Helper()
	store := checkpointTaskOrderStore(t)
	rt := newTestRuntimeWithBuiltins(t, store)
	outcome := rt.Eval(3, []string{
		`add_property(#0, "seen", 0, {#3, "rw"});`,
		`add_verb(#0, {#3, "xd", "who"}, {"this", "none", "this"});`,
		`set_verb_code(#0, "who", {"#0.seen = player;"});`,
		`return 1;`,
	})
	if outcome.Panic != nil || outcome.Result.Flow != types.FlowReturn {
		rt.Stop()
		t.Fatalf("setup eval: %+v", outcome)
	}
	return rt, store
}

func readSeen(t *testing.T, store *dbstore.Store) types.Value {
	t.Helper()
	value, errCode := store.DirectTxn().PropertyValue(0, "seen")
	if errCode != types.E_NONE {
		t.Fatalf("read #0.seen: %s", errCode)
	}
	return value
}

func TestRestoredQueuedForkCallsWithSavedPlayer(t *testing.T) {
	runtime, store := restoredForkPlayerRuntime(t)
	defer runtime.Stop()
	saved := &dbformat.QueuedTask{ID: 9901, StartTime: time.Now().Unix(), This: 0, ThisValue: types.NewObj(0),
		Player: 2, Programmer: 3, VerbLoc: 0, Verb: "go", Code: []string{"#0:who();"},
		Variables: map[string]types.Value{"player": types.NewObj(types.ObjNothing)}}
	if err := runtime.loadQueuedTask(saved); err != nil {
		t.Fatal(err)
	}
	if err := runtime.runTask(runtime.taskManager.GetTask(saved.ID)); err != nil {
		t.Fatal(err)
	}
	if got := readSeen(t, store); !got.Equal(types.NewObj(types.ObjNothing)) {
		t.Fatalf("restored fork called #0:who with player %v, want the saved player #-1", got)
	}
}

func TestRestoredSuspendedForkCallsWithSavedPlayer(t *testing.T) {
	rt, store := restoredForkPlayerRuntime(t)
	defer rt.Stop()
	outcome := rt.Eval(3, []string{
		`player = #-1;`,
		`fork (0)`,
		`  suspend();`,
		`  #0:who();`,
		`endfork`,
		`return 1;`,
	})
	if outcome.Panic != nil || outcome.Result.Flow != types.FlowReturn {
		t.Fatalf("setup eval: %+v", outcome)
	}
	settle := func(rt *Runtime) task.Snapshot {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, suspended := rt.TaskSnapshots()
			if len(suspended) == 1 && suspended[0].State == task.TaskSuspended {
				return suspended[0]
			}
			if time.Now().After(deadline) {
				t.Fatalf("fork never suspended: %d suspended", len(suspended))
			}
			rt.ProcessReadyTasks()
		}
	}
	settle(rt)
	// Two checkpoints: the restored task is written again before it runs.
	current, currentStore := rt, store
	for pass := 1; pass <= 2; pass++ {
		queued, suspended := current.TaskSnapshots()
		path := filepath.Join(t.TempDir(), "fork-player.db")
		if err := dbformat.WriteCheckpoint(path, currentStore, queued, suspended, nil); err != nil {
			t.Fatalf("checkpoint %d: %v", pass, err)
		}
		database, err := dbformat.LoadDatabaseReadOnly(path + ".new")
		if err != nil {
			t.Fatal(err)
		}
		currentStore, err = database.NewStoreFromDatabase()
		if err != nil {
			t.Fatal(err)
		}
		current = newTestRuntimeWithBuiltins(t, currentStore)
		defer current.Stop()
		if err := current.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
			t.Fatal(err)
		}
	}
	restored := settle(current)
	if err := current.ResumeTask(restored.ID, types.NewInt(0)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for readSeen(t, currentStore).Equal(types.NewInt(0)) {
		if time.Now().After(deadline) {
			t.Fatal("restored fork never called #0:who")
		}
		current.ProcessReadyTasks()
	}
	if got := readSeen(t, currentStore); !got.Equal(types.NewObj(types.ObjNothing)) {
		t.Fatalf("restored fork called #0:who with player %v, want the saved player #-1", got)
	}
}
