package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestStandaloneCallVerbOwnsIndependentExecutionLease(t *testing.T) {
	store := newBoundaryTestStore(t)
	if _, errCode := store.AddVerb(0, dbstore.NewVerb([]string{"paired"}, 0, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "none"}, []string{"hold_paired_call(args[1]);", "return task_id();"})); errCode != types.E_NONE {
		t.Fatalf("add paired verb: %v", errCode)
	}

	type observation struct {
		state   *task.State
		context *task.Context
	}
	type call struct {
		entered chan observation
		release chan struct{}
		result  chan types.Result
	}
	calls := [2]call{}
	for i := range calls {
		calls[i] = call{make(chan observation, 1), make(chan struct{}, 1), make(chan types.Result, 1)}
	}
	var hold builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
		slot := args[0].Int()
		calls[slot].entered <- observation{ctx.Task, ctx.Context}
		select {
		case <-calls[slot].release:
			return types.Ok(types.NewInt(0))
		case <-time.After(5 * time.Second):
			return types.Err(types.E_INTRPT)
		}
	}
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("hold_paired_call", 1, 1, []int64{int64(types.TYPE_INT)}, &hold))
	defer rt.Stop()

	var observed [2]observation
	for i, c := range calls {
		go func() {
			args := []types.Value{types.NewInt(int64(i))}
			if i == 0 {
				c.result <- rt.CallVerb(0, "paired", args, 0)
			} else {
				c.result <- rt.CallVerbWithArgstr(0, "paired", args, 0, "paired arguments")
			}
		}()
		select {
		case observed[i] = <-c.entered:
		case result := <-c.result:
			t.Fatalf("call %d returned before entering the builtin: %+v", i, result)
		case <-time.After(5 * time.Second):
			t.Fatalf("call %d did not enter the builtin", i)
		}
	}
	firstOwner, firstClaimed := rt.executionContextOwner(observed[0].context)
	secondOwner, secondClaimed := rt.executionContextOwner(observed[1].context)
	if !firstClaimed || !secondClaimed || firstOwner == secondOwner {
		t.Errorf("independent context ownership: first %d (%v), second %d (%v)", firstOwner, firstClaimed, secondOwner, secondClaimed)
	}

	for i, c := range calls {
		c.release <- struct{}{}
		select {
		case result := <-c.result:
			if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_INT || result.Val.Int() != 1 {
				t.Errorf("call %d returned %+v, want task_id() = 1", i, result)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("call %d did not settle", i)
		}
		if state := observed[i].state; state.ID != 0 || state.ReadinessSnapshot().ExecutionActive {
			t.Errorf("settled call %d has state ID %d and execution active = %v", i, state.ID, state.ReadinessSnapshot().ExecutionActive)
		}
		if i == 0 && !observed[1].state.ReadinessSnapshot().ExecutionActive {
			t.Error("first release dropped the second call's lease")
		}
	}
}

func TestRunTaskTransfersExecutionProvenanceAcrossConflictRetry(t *testing.T) {
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetLocation(types.ObjNothing)
	root.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser)
	root.SetProperty("retry_value", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("add root: %v", err)
	}

	var forceRetryConflictBuiltin, observeRetryProvenanceBuiltin builtins.BuiltinFunc
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("force_retry_conflict", 0, 0, []int64{}, &forceRetryConflictBuiltin), testBuiltinSlot("observe_retry_provenance", 0, 0, []int64{}, &observeRetryProvenanceBuiltin))
	defer rt.Stop()
	forceCalls := 0
	forceRetryConflictBuiltin = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		forceCalls++
		if forceCalls == 1 {
			// Simulate a concurrent commit after this attempt read retry_value. Do
			// not mark LiveStoreMutated: this is deliberately a retryable conflict.
			if errCode := ctx.Store.DirectTxn().SetPropertyValue(0, "retry_value", types.NewInt(10)); errCode != types.E_NONE {
				return types.Err(errCode)
			}
		}
		return types.Ok(types.NewInt(0))
	}

	var firstCtx, replacementCtx *task.Context
	firstAttributed := false
	replacementAttributed := false
	firstRemovedDuringRetry := false
	observeCalls := 0
	observeRetryProvenanceBuiltin = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		observeCalls++
		ownerID, ok := rt.executionContextOwner(ctx.Context)
		holder := ctx.Task
		attributed := ok && holder != nil && ownerID == holder.ID
		switch observeCalls {
		case 1:
			firstCtx = ctx.Context
			firstAttributed = attributed
		case 2:
			replacementCtx = ctx.Context
			replacementAttributed = attributed
			_, claimed, _ := rt.executionContextClaim(firstCtx)
			firstRemovedDuringRetry = !claimed
		}
		return types.Ok(types.NewInt(0))
	}

	ticks, seconds := foregroundTaskLimits(nil)
	running := NewTaskFull(94001, 0, compileTestProgram(t, rt.registry, `
before = #0.retry_value;
force_retry_conflict();
#0.retry_value = before + 1;
observe_retry_provenance();
return #0.retry_value;
`), ticks, seconds)
	makeTestWizard(running.Context, store)
	if err := rt.runTask(running); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}

	if forceCalls != 2 || observeCalls != 2 {
		t.Fatalf("attempt calls = force %d, observe %d; want two conflict attempts", forceCalls, observeCalls)
	}
	if firstCtx == nil || replacementCtx == nil || firstCtx == replacementCtx {
		t.Fatalf("retry contexts = first %p replacement %p, want distinct pointers", firstCtx, replacementCtx)
	}
	if !firstAttributed || !replacementAttributed || !firstRemovedDuringRetry {
		t.Fatalf("provenance transfer = first %v replacement %v old-removed %v, want all true", firstAttributed, replacementAttributed, firstRemovedDuringRetry)
	}
	if _, claimed, _ := rt.executionContextClaim(firstCtx); claimed {
		t.Fatal("initial Context retained an execution claim after runTask returned")
	}
	if _, claimed, _ := rt.executionContextClaim(replacementCtx); claimed {
		t.Fatal("replacement Context retained an execution claim after runTask returned")
	}
	if running.Result.Flow != types.FlowReturn || running.Result.Val.Type() != types.TYPE_INT || running.Result.Val.Int() != 11 {
		t.Fatalf("retry result = %+v, want committed return 11", running.Result)
	}
	if retries := store.CommitRetries(); retries == 0 {
		t.Fatal("forced conflict did not record a commit retry")
	}
}
