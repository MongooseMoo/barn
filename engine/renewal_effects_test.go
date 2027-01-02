package engine

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestIrreversibleBoundaryFlushesEarlierEffects(t *testing.T) {
	for _, tc := range []struct{ name, prefix string }{{"read only", "x = #0.read_value;"}, {"first write", "#0.write_value = 42;"}} {
		t.Run(tc.name, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			var events []string
			queue := builtins.BuiltinFunc(func(ctx *builtins.Execution, _ []types.Value) types.Result {
				ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{Kind: task.PendingEffectAsyncStart, Start: func() {
					events = append(events, "deferred")
				}})
				return types.Ok(types.NewInt(0))
			})
			observe := builtins.BuiltinFunc(func(_ *builtins.Execution, _ []types.Value) types.Result {
				events = append(events, "irreversible")
				return types.Ok(types.NewInt(0))
			})
			boundary := testBuiltinSlot("observe_effect_boundary", 0, 0, nil, &observe)
			boundary.Effect, boundary.Boundary = builtins.Irreversible, builtins.HoldGate
			rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("queue_test_effect", 0, 0, nil, &queue), boundary)
			defer rt.Stop()
			program := compileTestProgram(t, rt.registry, tc.prefix+" queue_test_effect(); observe_effect_boundary(); return 0;")
			running := rt.GetTask(rt.CreateBackgroundTask(0, program, 0))
			if err := rt.runTask(running); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(events, []string{"deferred", "irreversible"}) {
				t.Fatalf("effect order = %v, want [deferred irreversible]", events)
			}
		})
	}
}

func TestGCRenewalHandsOffOnlyPublishedWork(t *testing.T) {
	for _, mode := range []string{"read only", "writes", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			rt := NewRuntime(store)
			defer rt.Stop()
			ctx := task.NewContext()
			ctx.Store = store
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer func() { ctx.StoreTxn.Release() }()
			parent := task.NewState(1, 0, 1000, 5)
			const childID = 2
			if _, code := ctx.StoreTxn.PropertyValue(0, "read_value"); code != types.E_NONE {
				t.Fatal(code)
			}
			if mode != "read only" {
				parent.CreatedForks = []int64{childID}
				ctx.StoreTxn.StageTaskRow(childID, dbstore.TaskRow{Status: dbstore.TaskRowQueued})
				if code := ctx.StoreTxn.SetPropertyValue(0, "write_value", types.NewInt(42)); code != types.E_NONE {
					t.Fatal(code)
				}
			}
			if mode == "conflict" {
				if code := store.DirectTxn().SetPropertyValue(0, "read_value", types.NewInt(1)); code != types.E_NONE {
					t.Fatal(code)
				}
			}
			var publishedAtEffect bool
			calls := 0
			ctx.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectAsyncStart, Start: func() {
				calls++
				_, publishedAtEffect = store.TaskRow(childID)
				publishedAtEffect = publishedAtEffect && len(parent.CreatedForks) == 0
			}}}
			execution := rt.Session().NewExecution(ctx, parent)
			err := rt.Session().Host().RunGC(execution, func() bool { return true })
			switch mode {
			case "writes":
				if err != nil || calls != 1 || !publishedAtEffect || len(ctx.PendingEffects) != 0 || !ctx.LiveStoreMutated {
					t.Fatalf("write renewal: err=%v calls=%d handoff=%v effects=%d mutated=%v", err, calls, publishedAtEffect, len(ctx.PendingEffects), ctx.LiveStoreMutated)
				}
			case "read only", "conflict":
				_, published := store.TaskRow(childID)
				wantForks := 0
				if mode == "conflict" {
					wantForks = 1
				}
				if (err != nil) != (mode == "conflict") || calls != 0 || published || len(ctx.PendingEffects) != 1 || len(parent.CreatedForks) != wantForks {
					t.Fatalf("%s renewal: err=%v calls=%d published=%v effects=%d forks=%v", mode, err, calls, published, len(ctx.PendingEffects), parent.CreatedForks)
				}
			}
		})
	}
}
