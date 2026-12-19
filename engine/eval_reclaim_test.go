package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
)

// An eval removes its own task when it finishes (StartEval's finish). The task
// must then leave the manager's settled set too: barn eval --file and bin/moo
// run no cleanup tick, and a session of 885,000 inputs that kept every task and
// its VM reachable through that set passed 30 GB.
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
		t.Errorf("settled set holds %d finished tasks after 100 evals, want 0", settled)
	}
	if n := s.taskManager.Len(); n != 0 {
		t.Errorf("task catalog holds %d tasks after 100 evals, want 0", n)
	}
}
