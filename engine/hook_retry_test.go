package engine

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// A hook the server starts re-runs when another task's commit makes its own
// lose, before or at an irreversible effect, and its lost attempt leaves
// nothing behind.
func TestServerHookRetriesLostCommit(t *testing.T) {
	for _, body := range []struct{ name, code, want string }{
		{"commit", "rival();\n#0.l = {@#0.l, this.p};\nnotify(#0, \"cleaned\");", "{7}"},
		{"irreversible effect", "o = create(#1);\nrival();\n#0.l = {@#0.l, this.p};\nrecycle(o);\nnotify(#0, \"cleaned\");", "{7, 0}"},
	} {
		for _, ownership := range []vmOwnership{vmOwnershipNone, vmOwnershipSweep} {
			name := map[vmOwnership]string{vmOwnershipNone: "standalone ", vmOwnershipSweep: "sweep "}[ownership] + body.name
			t.Run(name, func(t *testing.T) {
				store := newRetryStore(t)
				attempts := 0
				var rival builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
					if _, code := ctx.StoreTxn.PropertyValue(0, "rival"); code != types.E_NONE {
						return types.Err(code)
					}
					attempts++
					if attempts == 1 {
						if code := ctx.Store.DirectTxn().SetPropertyValue(0, "rival", types.NewInt(1)); code != types.E_NONE {
							return types.Err(code)
						}
					}
					return types.Ok(types.NewInt(0))
				}
				rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 1, testBuiltinSlot("rival", 0, 0, []int64{}, &rival))
				var run retryRun
				configureTestHost(rt.Session(), func(host *builtins.Host) {
					host.ConnManager = &retryConnManager{newBenchConnManager(nil), &retryConnection{run: &run}}
				})
				direct := store.DirectTxn()
				if code := direct.SetPropertyValue(2, ":p", types.NewInt(7)); code != types.E_NONE {
					t.Fatal(code)
				}
				if code := direct.DefineProperty(2, "p", dbstore.NewProperty(types.NewInt(7), 0, dbstore.PropRead, false, true)); code != types.E_NONE {
					t.Fatal(code)
				}
				hook := dbstore.NewVerb([]string{"hook"}, 0, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
					dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, strings.Split(body.code, "\n"))
				if _, code := store.AddVerb(2, hook); code != types.E_NONE {
					t.Fatal(code)
				}

				var result types.Result
				if ownership == vmOwnershipNone {
					result = rt.CallVerbWithArgstr(2, "hook", nil, 0, "")
				} else {
					result = rt.callVerbWithArgstr(types.NewObj(2), "hook", nil, types.ObjNothing, "", ownership, 0, nil)
				}
				if result.Flow != types.FlowReturn {
					t.Fatalf("hook = %+v, want a return", result)
				}
				if got := strings.Count(strings.Join(run.output, "\n"), "cleaned"); got != 1 {
					t.Errorf("output %q, want one cleaned", run.output)
				}
				if list, _ := direct.PropertyValue(0, "l"); list.String() != body.want {
					t.Errorf("#0.l = %s, want %s", list, body.want)
				}
				if store.CommitRetries() != 1 {
					t.Errorf("retries = %d, want 1", store.CommitRetries())
				}
				assertCommitGateReleased(t, store)
			})
		}
	}
}
