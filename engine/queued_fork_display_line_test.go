package engine

import (
	"fmt"
	"path/filepath"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/types"
)

func TestQueuedRestoredForkListsLineOneAndRetainsItsSource(t *testing.T) {
	store := newBoundaryTestStore(t)
	rt := NewRuntime(store)
	t.Cleanup(rt.Stop)
	fork := rt.Eval(0, []string{
		`x = 2;`,
		`fork child (3600)`,
		`  y = x;`,
		`  return y + "a";`,
		`endfork`,
		`return child;`,
	}).Result
	if fork.Flow != types.FlowReturn || fork.Val.Type() != types.TYPE_INT {
		t.Fatalf("creating delayed fork returned %+v", fork)
	}
	id := fork.Val.Int()
	query := fmt.Sprintf(`for q in (queued_tasks(1)) if (q[1] == %d) return q[8]; endif endfor return 0;`, id)
	if got := rt.EvalCommandOutput(0, query); got != "{1, 3}" {
		t.Fatalf("live fork queue line = %s, want 3", got)
	}
	for restart := range 2 {
		queued, suspended := rt.TaskSnapshots()
		path := filepath.Join(t.TempDir(), "queued-fork.db")
		if err := dbformat.WriteCheckpoint(path, store, queued, suspended, nil); err != nil {
			t.Fatal(err)
		}
		database, err := dbformat.LoadDatabase(path + ".new")
		if err != nil {
			t.Fatal(err)
		}
		if len(database.QueuedTasks) != 1 || database.QueuedTasks[0].FirstLine != 3 {
			t.Fatalf("checkpoint %d fork = %+v, want saved line 3", restart+1, database.QueuedTasks)
		}
		store, err = database.NewStoreFromDatabase()
		if err != nil {
			t.Fatal(err)
		}
		rt = NewRuntime(store)
		t.Cleanup(rt.Stop)
		rt.LoadQueuedTasks(database.QueuedTasks)
		if rt.GetTask(id) == nil {
			t.Fatalf("fork missing after restart %d", restart+1)
		}
		if got := rt.EvalCommandOutput(0, query); got != "{1, 1}" {
			t.Errorf("restored fork queue line after restart %d = %s, want 1", restart+1, got)
		}
	}
	target := rt.GetTask(id)
	if err := rt.runTask(target); err != nil {
		t.Fatal(err)
	}
	stack := target.Result.CallStack
	if target.Result.Flow != types.FlowException || target.Result.Error != types.E_TYPE || len(stack) == 0 || stack[len(stack)-1].LineNumber != 4 {
		t.Fatalf("result after second restart = %+v, want E_TYPE on source line 4", target.Result)
	}
}
