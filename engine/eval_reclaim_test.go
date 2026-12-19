package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
)

// Eval is the scheduler for a caller with no server loop (barn eval --file,
// bin/moo): it must reclaim the tasks it drove, as the server's cleanup tick
// does. Each finished task stays on the manager's settled list until a cleanup
// runs; without one, a session of 885,000 inputs kept every task and its VM
// alive and passed 30 GB.
func TestEvalReclaimsSettledTasks(t *testing.T) {
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetName("Root")
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard)
	if err := store.Add(root.Build()); err != nil {
		t.Fatal(err)
	}
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1)
	for range 100 {
		if out := s.Eval(0, []string{"return 1;"}); out.Result.Val.String() != "1" {
			t.Fatalf("Eval = %+v", out)
		}
	}
	s.taskManager.unfinishedMu.Lock()
	settled := len(s.taskManager.settled)
	s.taskManager.unfinishedMu.Unlock()
	if settled != 0 {
		t.Errorf("settled list holds %d finished tasks after 100 evals, want 0", settled)
	}
	if n := s.taskManager.Len(); n != 0 {
		t.Errorf("task catalog holds %d tasks after 100 evals, want 0", n)
	}
}
