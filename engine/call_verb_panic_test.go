package engine

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestStandaloneHookPanicDiscardsSpeculativeForksAndEffects(t *testing.T) {
	for _, renew := range []bool{false, true} {
		name := "before publication"
		if renew {
			name = "after renewal"
		}
		t.Run(name, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			code := []string{
				"fork discarded (60) return 2; endfork",
				"stage_hook_effect(discarded);",
				"panic_in_hook();",
			}
			if renew {
				code = append([]string{
					"fork kept (60) return 1; endfork",
					"stage_hook_effect(kept);",
					"renew_hook_transaction();",
				}, code...)
			}
			store.AddVerb(0, dbstore.NewVerb([]string{"test_hook"}, 0,
				dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
				dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, code))

			var children, started []int64
			var execution *builtins.Execution
			stage := builtins.BuiltinFunc(func(ctx *builtins.Execution, args []types.Value) types.Result {
				execution = ctx
				id := args[0].Int()
				children = append(children, id)
				ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{
					Kind:  task.PendingEffectAsyncStart,
					Start: func() { started = append(started, id) },
				})
				return types.Ok(types.NewInt(0))
			})
			boundary := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
				return types.Ok(types.NewInt(0))
			})
			renewal := testBuiltinSlot("renew_hook_transaction", 0, 0, nil, &boundary)
			renewal.Effect, renewal.Boundary = builtins.Irreversible, builtins.HoldGate
			var panicked bool
			abort := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
				panicked = true
				panic("standalone hook regression")
			})
			rt := newTestRuntimeWithBuiltins(t, store, renewal,
				testBuiltinSlot("stage_hook_effect", 1, 1, []int64{int64(types.TYPE_INT)}, &stage),
				testBuiltinSlot("panic_in_hook", 0, 0, nil, &abort))
			defer rt.Stop()

			result := rt.CallVerb(0, "test_hook", nil, 0)
			if !panicked || result.Flow != types.FlowException || result.Error != types.E_NONE {
				t.Fatalf("hook panicked = %t, result = %+v, want recovered E_NONE", panicked, result)
			}
			wantChildren := 1
			if renew {
				wantChildren++
			}
			if len(children) != wantChildren {
				t.Fatalf("observed %d forks, want %d", len(children), wantChildren)
			}
			unpublished := children[len(children)-1]
			if rt.GetTask(unpublished) != nil {
				t.Errorf("unpublished child %d survived recovery", unpublished)
			}
			if _, ok := store.TaskRow(unpublished); ok {
				t.Errorf("unpublished child %d has a committed task row", unpublished)
			}
			if len(execution.Task.CreatedForks) != 0 || len(execution.PendingEffects) != 0 {
				t.Errorf("hook retained %d fork IDs and %d effects", len(execution.Task.CreatedForks), len(execution.PendingEffects))
			}
			committed := children[:len(children)-1]
			if !slices.Equal(started, committed) {
				t.Errorf("activated effects = %v, want %v", started, committed)
			}
			for _, child := range committed {
				if _, ok := store.TaskRow(child); !ok || rt.GetTask(child) == nil {
					t.Errorf("child %d published by renewal was lost", child)
				}
			}
		})
	}
}
