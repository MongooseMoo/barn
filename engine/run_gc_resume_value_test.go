package engine

import (
	"strconv"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// resume() stages the value in the caller's transaction; run_gc() later in
// the same task must count it as the resumed task's root even though the
// target has not run yet and the caller dropped its own reference.
func TestExplicitRunGCKeepsStagedResumeValueLive(t *testing.T) {
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetLocation(types.ObjNothing)
	root.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser)
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("add root: %v", err)
	}
	for _, name := range []string{"got"} {
		if errCode := store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("define #0.%s: %v", name, errCode)
		}
	}

	rt := NewRuntime(store)
	defer rt.Stop()
	defer removeTasksForOwner(rt, 0)
	program := compileTestProgram(t, rt.registry, "v = suspend(); #0.got = valid(v[1]); return 0;")
	receiver := rt.CreateBackgroundTask(0, program, 0)
	if got := rt.ProcessReadyTasks(); got != 1 {
		t.Fatalf("processed tasks = %d, want the receiver", got)
	}
	if state := rt.GetTask(receiver).GetState(); state != task.TaskSuspended {
		t.Fatalf("receiver state = %v, want suspended", state)
	}

	code := "payload = {create(#0, 1)}; " +
		"resume(" + strconv.FormatInt(receiver, 10) + ", payload); payload = 0; run_gc(); return 1;"
	if line := rt.EvalCommandOutput(0, code); line != "{1, 1}" {
		t.Fatalf("resume/run_gc eval output = %q, want successful return", line)
	}
	// The eval created exactly one anonymous object: the resume value.
	if !store.HasAnonymousAtOrAbove(0) {
		t.Fatal("anonymous resume value was recycled by run_gc before the resumed task ran")
	}

	rt.ProcessReadyTasks()
	if got, _ := store.DirectTxn().PropertyValue(0, "got"); got.Int() != 1 {
		t.Fatalf("resumed task saw valid(anon) = %v, want 1", got)
	}
}

// A deferred sweep beside a parked task: a resume() the task has staged but
// not committed holds its value only in the staged task row.
func TestParkedRootsIncludeStagedResumeValue(t *testing.T) {
	store := dbstore.NewStore()
	anon, errCode := store.DirectTxn().CreateObject(nil, 0, true)
	if errCode != types.E_NONE {
		t.Fatal(errCode)
	}
	waif := types.NewWaif(0, 0)
	ctx := task.NewContext()
	ctx.Store = store
	ctx.StoreTxn = store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()
	ctx.StoreTxn.StageTaskRow(42, dbstore.TaskRow{Status: dbstore.TaskRowQueued,
		Value: types.NewList([]types.Value{types.NewAnon(anon), waif})})

	refs := make(map[types.ObjID]struct{})
	waifs := types.NewWaifSet(nil)
	collectParkedRoots(&vm.VM{Context: ctx}, refs, waifs)
	if _, ok := refs[anon]; !ok {
		t.Errorf("parked roots %v omit the anonymous resume value #%d", refs, anon)
	}
	if !waifs.Has(waif) {
		t.Errorf("parked roots %v omit the WAIF resume value", waifs.Values)
	}
}
