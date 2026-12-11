package engine

import (
	"testing"
	"testing/synctest"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestRuntimeAnonymousCollectionOwnsRecycleAuthority(t *testing.T) {
	for _, mode := range []string{"deferred", "checkpoint", "confined"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := newConflictTestStore(t)
				programmer := dbstore.NewObjectBuilder(1)
				programmer.SetOwner(1)
				programmer.SetFlags(dbstore.FlagProgrammer)
				if err := store.Add(programmer.Build()); err != nil {
					t.Fatal(err)
				}
				hook := dbstore.NewVerb([]string{"recycle"}, 0, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
					dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"#0.v = #0.v + 1;"})
				if _, ec := store.AddVerb(0, hook); ec != types.E_NONE {
					t.Fatalf("add recycle hook: %v", ec)
				}
				tx := store.DirectTxn()
				id, ec := tx.CreateObject([]types.ObjID{0}, 0, true)
				if ec != types.E_NONE {
					t.Fatalf("create anonymous object: %v", ec)
				}
				value := types.NewAnon(id)
				rt := NewRuntime(store)
				t.Cleanup(rt.Stop)
				ctx := task.NewContext()
				ctx.Player, ctx.Programmer, ctx.Store = 1, 1, store
				recycle, ok := rt.session.Registry().Get("recycle")
				if !ok {
					t.Fatal("missing recycle builtin")
				}
				result := recycle(rt.session.NewExecution(ctx, nil), []types.Value{value})
				if result.Error != types.E_PERM || !tx.Valid(id) || readRootV(t, store) != 0 {
					t.Fatalf("ordinary non-owner recycle returned %v, want E_PERM and no cleanup", result.Error)
				}

				if mode == "confined" {
					rt.recycleConfinedDead(ctx, []types.Value{value})
				} else {
					rt.HoldFinalizationUntilStarted()
					if mode == "checkpoint" {
						rt.AdoptPendingFinalizations([]types.Value{value})
					} else {
						rt.deferAnonGC(ctx, id, nil)
					}
					// The maintenance timer cannot become due during the synchronous
					// startup sweep on this goroutine in the fake clock.
					rt.ReleaseStartupFinalization()
				}
				if valid, callbacks := tx.Valid(id), readRootV(t, store); valid || callbacks != 1 {
					t.Fatalf("collected object still valid=%t, callbacks=%d, want false and 1", valid, callbacks)
				}
			})
		})
	}
}
