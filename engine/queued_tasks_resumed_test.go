package engine

import (
	"fmt"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// ToastStunt's resume() makes the task ready and moves it to the ready queue
// before it returns (tasks.cc do_resume), so queued_tasks() later in the same
// task lists it as ready now: in the order of the resumes, ahead of a fork the
// resuming task made and of the tasks still waiting. Barn stages the resume in
// the caller's transaction, so queued_tasks() must honour that staged row.
func TestQueuedTasksListsTaskResumedByCallerAsReady(t *testing.T) {
	store := dbstore.NewStore()
	wizard := dbstore.NewObjectBuilder(3)
	wizard.SetOwner(3)
	wizard.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser)
	if err := store.Add(wizard.Build()); err != nil {
		t.Fatalf("Add wizard failed: %v", err)
	}
	s := NewRuntime(store)
	defer s.Stop()

	waiting := suspendRowTarget(t, s, 1_000_001, 3, "suspend();")
	first := suspendRowTarget(t, s, 1_000_002, 3, "suspend();")
	timed := suspendRowTarget(t, s, 1_000_003, 3, "suspend(5000);")
	last := suspendRowTarget(t, s, 1_000_004, 3, "suspend();")

	lister := newRowTask(t, s, 1_000_005, 3, fmt.Sprintf(`fork child (0)
  return;
endfork
resume(%d);
resume(%d);
resume(%d);
resume(%d);
shown = {};
for row in (queued_tasks())
  shown = {@shown, {row[1] == child ? 0 | row[1], row[2] > time() + 100}};
endfor
return shown;`, last.ID, timed.ID, first.ID, last.ID))
	if err := s.runTask(lister); err != nil {
		t.Fatalf("lister runTask failed: %v", err)
	}
	row := func(id, later int64) types.Value {
		return types.NewList([]types.Value{types.NewInt(id), types.NewInt(later)})
	}
	want := types.NewList([]types.Value{row(last.ID, 0), row(timed.ID, 0), row(first.ID, 0), row(0, 0), row(waiting.ID, 1)}).String()
	if got := resultString(lister); got != want {
		t.Errorf("queued_tasks() after the resumes = %s, want %s", got, want)
	}
}
