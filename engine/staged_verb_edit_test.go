package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// add_verb, set_verb_info and set_verb_args do not hold up other tasks: one
// commits while the slice that made the edits is still running, and sees none
// of them until that slice commits.
func TestAnotherTaskCommitsDuringVerbEdits(t *testing.T) {
	store := newBoundaryTestStore(t)
	if code := store.DirectTxn().SetObjectFlag(0, dbstore.FlagProgrammer, true); code != types.E_NONE {
		t.Fatal(code)
	}
	committed, sawEdits := false, false
	other := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
		done := make(chan types.ErrorCode, 1)
		go func() {
			tx := store.BeginSnapshot(0)
			defer tx.Release()
			names, _ := tx.VerbNames(0)
			sawEdits = len(names) != 0
			if code := tx.SetPropertyValue(0, "read_value", types.NewInt(7)); code != types.E_NONE {
				done <- code
				return
			}
			done <- tx.Commit()
		}()
		select {
		case code := <-done:
			committed = code == types.E_NONE
		case <-time.After(3 * time.Second):
		}
		return types.Ok(types.NewInt(0))
	})
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, testBuiltinSlot("another_task_commits", 0, 0, nil, &other))
	defer rt.Stop()
	ticks, seconds := foregroundTaskLimits(nil)
	editing := NewTaskFull(3120, 0, compileTestProgram(t, rt.registry, `
n = add_verb(#0, {#0, "rxd", "first"}, {"this", "none", "this"});
set_verb_info(#0, n, {#0, "rx", "second  third"});
set_verb_args(#0, n, {"any", "none", "none"});
set_verb_code(#0, n, {"return 9;"});
another_task_commits();
return {n, verb_info(#0, 1), verb_args(#0, 1), #0:third()};
`), ticks, seconds)
	makeTestWizard(editing.Context, store)
	if err := rt.runTask(editing); err != nil {
		t.Fatal(err)
	}
	if want := `{1, {#0, "rx", "second  third"}, {"any", "none", "none"}, 9}`; editing.Result.Flow != types.FlowReturn || editing.Result.Val.String() != want {
		t.Fatalf("result = %+v, want %s", editing.Result, want)
	}
	if !committed || sawEdits {
		t.Fatalf("other task committed = %v, saw the edits = %v, want true, false", committed, sawEdits)
	}
	if store.CommitEscalations() != 0 || store.CommitRetries() != 0 {
		t.Fatalf("escalations = %d, retries = %d, want none", store.CommitEscalations(), store.CommitRetries())
	}
	verb, err := store.DirectTxn().FindVerbOnObject(0, "third")
	if err != nil || verb.NamesString != "second  third" || verb.ArgSpec.This != "any" || len(verb.Code) != 1 {
		t.Fatalf("published verb = %+v, %v", verb, err)
	}
	assertCommitGateReleased(t, store)
}
