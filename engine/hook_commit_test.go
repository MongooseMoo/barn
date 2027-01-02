package engine

import (
	"context"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// A hook's commit must not wait for another task's retry reservation: its
// caller can hold that reservation, and a sweep's hook holds the barrier the
// reservation's owner parks at.
func TestHookCommitPassesRetryReservation(t *testing.T) {
	store := newBoundaryTestStore(t)
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	admissionVerb(t, store, "writing_hook", "#0.read_value = 5;\nreturn 1;")

	loser := store.BeginSnapshot(0)
	defer loser.Release()
	loser.BindCommitControl(&dbstore.CommitControl{})
	if _, code := loser.PropertyValue(0, "read_value"); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := loser.SetPropertyValue(0, "write_value", types.NewInt(1)); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := store.DirectTxn().SetPropertyValue(0, "read_value", types.NewInt(3)); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := loser.Commit(); code == types.E_NONE || !loser.ValidationFailed() {
		t.Fatalf("stale commit = %v, want a validation loss", code)
	}
	guard, err := loser.ReserveConflicts(context.Background(), 1, 1)
	if err != nil || guard == nil {
		t.Fatalf("reservation = %v, %v", guard, err)
	}
	defer guard.Release()

	for _, ownership := range []vmOwnership{vmOwnershipNone, vmOwnershipSweep} {
		done := make(chan types.Result, 1)
		go func() {
			if ownership == vmOwnershipNone {
				done <- rt.CallVerb(0, "writing_hook", nil, 0)
			} else {
				done <- rt.callVerbWithArgstr(types.NewObj(0), "writing_hook", nil, types.ObjNothing, "", ownership, 0, nil)
			}
		}()
		select {
		case result := <-done:
			if result.Flow != types.FlowReturn {
				t.Fatalf("ownership %d: hook = %+v", ownership, result)
			}
		case <-time.After(3 * time.Second):
			guard.Release()
			<-done
			t.Fatalf("ownership %d: hook waited for another task's reservation", ownership)
		}
	}
}

// kill_task() of a sweep's hook that commits while the hook runs ends it, as it
// ends any task: it publishes nothing and does not run again.
func TestKilledSweepHookDoesNotRunAgain(t *testing.T) {
	store := newBoundaryTestStore(t)
	attempts := 0
	var killSelf builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		attempts++
		if attempts > 1 {
			return types.Ok(types.NewInt(0))
		}
		row, ok := store.TaskRow(ctx.TaskID)
		if !ok {
			t.Errorf("sweep hook %d has no row", ctx.TaskID)
			return types.Ok(types.NewInt(0))
		}
		row.Status = dbstore.TaskRowKilled
		killer := store.BeginSnapshot(0)
		defer killer.Release()
		if _, ok := killer.ReadOwnTaskRow(ctx.TaskID); !ok {
			t.Error("killer cannot read the row")
		}
		killer.StageTaskRow(ctx.TaskID, row)
		if code := killer.Commit(); code != types.E_NONE {
			t.Errorf("kill = %v", code)
		}
		return types.Ok(types.NewInt(0))
	}
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 1, testBuiltinSlot("kill_self", 0, 0, []int64{}, &killSelf))
	defer rt.Stop()
	admissionVerb(t, store, "killed_hook", "#0.write_value = 42;\nkill_self();\nreturn 1;")
	rt.callVerbWithArgstr(types.NewObj(0), "killed_hook", nil, types.ObjNothing, "", vmOwnershipSweep, 0, nil)
	if attempts != 1 {
		t.Errorf("hook ran %d times, want 1", attempts)
	}
	if value, code := store.DirectTxn().PropertyValue(0, "write_value"); code != types.E_NONE || value.Int() != 0 {
		t.Errorf("killed hook published write_value = %v (%v)", value, code)
	}
	assertCommitGateReleased(t, store)
}
