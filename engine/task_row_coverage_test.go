package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

func TestCoverageOwnerSurvivesDiscardedKill(t *testing.T) {
	store := newBoundaryTestStore(t)
	var s *Runtime
	var writer *Task
	s = newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 2, runOtherOnce(t, &s, &writer))
	defer s.Stop()
	owner := suspendRowTarget(t, s, 6151, 5, `coverage_start(); suspend(); return coverage_stop();`)
	writer = newRowTask(t, s, 6153, 5, `#0.write_value = 1;`)
	killer := newRowTask(t, s, 6152, 5, `
if (#0.write_value != 1)
  kill_task(6151);
  run_other();
endif
return 0;
`)
	if err := s.runTask(killer); err != nil {
		t.Fatalf("killer: %v", err)
	}
	if got := store.CommitRetries(); got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
	if got := resumeVia(t, s, owner.ID, "0"); got != "0" {
		t.Fatalf("resume coverage owner = %s, want 0", got)
	}
	s.ProcessReadyTasks()
	if owner.Result.Flow != types.FlowReturn || owner.Result.Val.Type() != types.TYPE_MAP {
		t.Fatalf("coverage_stop after discarded kill = %s, want coverage map", resultString(owner))
	}
}

func TestCoverageAdoptionFollowsCommittedResume(t *testing.T) {
	store := newBoundaryTestStore(t)
	var s *Runtime
	var writer *Task
	s = newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 2, runOtherOnce(t, &s, &writer))
	defer s.Stop()
	target := suspendRowTarget(t, s, 6161, 5, `suspend(); return coverage_stop();`)
	writer = newRowTask(t, s, 6164, 5, `#0.write_value = 1;`)
	first := suspendRowTarget(t, s, 6162, 5, `
coverage_start();
suspend();
if (#0.write_value != 1)
  run_other();
  resume(6161);
endif
suspend();
`)
	if got := resumeVia(t, s, first.ID, "0"); got != "0" {
		t.Fatalf("resume first recording owner = %s, want 0", got)
	}
	s.ProcessReadyTasks()
	if got := store.CommitRetries(); got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
	if s.session.Coverage().Begin(target.ID) != nil {
		t.Fatal("discarded resume added target to its recording")
	}
	second := suspendRowTarget(t, s, 6163, 5, `
coverage_start();
resume(6161);
suspend();
`)
	if s.session.Coverage().Begin(target.ID) == nil {
		t.Fatal("committed resume did not adopt target")
	}
	third := registerRowTask(t, s, 6165, 5, "coverage_start(); return `resume(6161) ! ANY';")
	if err := s.runTask(third); err != nil {
		t.Fatalf("competing recording owner: %v", err)
	}
	if got := resultString(third); got != "E_INVARG" {
		t.Fatalf("resume from a different recording = %s, want E_INVARG", got)
	}
	s.ProcessReadyTasks()
	if target.Result.Flow != types.FlowReturn || target.Result.Val.Type() != types.TYPE_MAP {
		t.Fatalf("target coverage_stop = %s, want coverage map", resultString(target))
	}
	if s.session.Coverage().Begin(second.ID) != nil || s.session.Coverage().Begin(first.ID) == nil {
		t.Fatal("target did not stop precisely the second owner's recording")
	}
}
