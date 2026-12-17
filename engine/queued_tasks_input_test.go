package engine

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
)

// Toast's bf_queued_tasks (tasks.cc) never lists another connection's command
// or eval before it runs: that work is pending input, not a task. Barn
// registers such a task as TaskQueued before its first slice, so the listing
// must decide from one read of its state, or a task that starts between two
// reads is listed with no activation and an empty variables map.
func TestQueuedTasksNeverListsUnstartedEvalTasks(t *testing.T) {
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetName("Root")
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard)
	if err := store.Add(root.Build()); err != nil {
		t.Fatal(err)
	}
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 4)

	var stop atomic.Bool
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 3000 {
				s.Eval(0, []string{"return 1;"})
			}
		}()
	}
	go func() { wg.Wait(); stop.Store(true) }()

	listed := 0
	for !stop.Load() {
		for _, st := range s.taskManager.GetQueuedTasks(nil) {
			listed++
			if listed == 1 {
				t.Errorf("queued_tasks listed eval task %d (state %s)", st.ID, st.GetState())
			}
		}
	}
	if listed > 0 {
		t.Errorf("queued_tasks listed %d eval task rows, want 0", listed)
	}
}
