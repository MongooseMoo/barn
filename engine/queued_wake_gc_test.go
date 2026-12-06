package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestQueuedResumePayloadSurvivesSweeps(t *testing.T) {
	for _, kind := range bothKinds {
		t.Run(kind, func(t *testing.T) {
			store := newConflictTestStore(t)
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 1)
			runSuspendOrderTask(t, rt, escapeFixtureSetup)
			check := "typeof(v) == WAIF && v.class == #0.c"
			if kind == "anon" {
				check = "typeof(v) == ANON && valid(v)"
			}
			receiver := suspendRowTarget(t, rt, 7301, 0,
				"v = suspend()[1]; return {"+check+", #0.c.hits};")
			src := fmt.Sprintf("c = #0.c; resume(%d, {%s}); return 1;", receiver.ID, escapeMakers[kind])
			if result := runSuspendOrderTask(t, rt, src).Result; !result.Val.Equal(types.NewInt(1)) {
				t.Fatalf("resumer result = %+v", result)
			}
			row, ok := store.TaskRow(receiver.ID)
			wake := receiver.RetryStateSnapshot().WakeValue
			if !ok || row.Status != dbstore.TaskRowQueued || !row.Value.Identical(wake) || wake.Type() != types.TYPE_LIST || wake.Len() != 1 {
				t.Fatalf("queued row = %+v, wake = %v", row, wake)
			}
			payload := wake.Get(1)
			if kind == "anon" {
				runSuspendOrderTask(t, rt, "run_gc(); return 1;")
				if !store.DirectTxn().Valid(payload.ID()) {
					t.Fatal("explicit sweep recycled the queued anonymous payload")
				}
			}

			// Submit the payload to the same deferred sweep used for values
			// handed off by a completed task. Hold the receiver queued until
			// the batch drains, rather than depending on scheduler timing.
			rt.lifecycle.SweepMu.Lock()
			rt.lifecycle.Mu.Lock()
			before := len(rt.lifecycle.PendingWaifs) + len(rt.lifecycle.PendingAnonGC)
			rt.lifecycle.Mu.Unlock()
			rt.AdoptPendingFinalizations([]types.Value{payload})
			rt.lifecycle.Mu.Lock()
			after := len(rt.lifecycle.PendingWaifs) + len(rt.lifecycle.PendingAnonGC)
			rt.lifecycle.Mu.Unlock()
			rt.lifecycle.SweepMu.Unlock()
			if after != before+1 {
				t.Fatalf("deferred batch size after adoption = %d, want %d", after, before+1)
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				rt.flushDeferredGC()
				rt.lifecycle.Mu.Lock()
				swept := !rt.lifecycle.GCRunning && !rt.deferredWorkPendingLocked()
				rt.lifecycle.Mu.Unlock()
				if swept {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("deferred sweep did not finish while receiver was queued")
				}
				time.Sleep(time.Millisecond)
			}
			if state := receiver.GetState(); state != task.TaskQueued {
				t.Fatalf("receiver state after sweep = %v, want queued", state)
			}
			if err := rt.runTask(receiver); err != nil {
				t.Fatal(err)
			}
			want := types.NewList2(types.NewInt(1), types.NewInt(0))
			if receiver.Result.Flow != types.FlowReturn || !receiver.Result.Val.Equal(want) {
				t.Fatalf("receiver result = %+v, want %v (valid payload, no premature recycle)", receiver.Result, want)
			}
		})
	}
}
