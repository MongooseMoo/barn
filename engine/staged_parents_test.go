package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// chparent and chparents do not hold up other tasks: one commits while the
// slice that changed the parents is still running, and sees none of it. A
// crossing change that commits first makes the slice run again, where the cycle
// is refused.
func TestAnotherTaskCommitsDuringParentChange(t *testing.T) {
	for _, test := range []struct {
		name, want string
		crossing   bool
		retries    uint64
	}{
		{"unrelated", `{{#2}, {#1}, 5, 5}`, false, 0},
		{"crossing", `{E_RECMOVE}`, true, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			if err := store.Add(dbstore.NewObject(2, 0)); err != nil {
				t.Fatal(err)
			}
			if code := store.DirectTxn().DefineProperty(2, "inherited", dbstore.NewProperty(types.NewInt(5), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
				t.Fatal(code)
			}
			if _, code := store.AddVerb(2, dbstore.NewVerb([]string{"probe"}, 0, dbstore.VerbRead|dbstore.VerbExecute,
				dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"return this.inherited;"})); code != types.E_NONE {
				t.Fatal(code)
			}
			calls, committed, sawChange := 0, false, false
			other := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
				if calls++; calls > 1 {
					return types.Ok(types.NewInt(0))
				}
				done := make(chan types.ErrorCode, 1)
				go func() {
					tx := store.BeginSnapshot(0)
					defer tx.Release()
					parents, _ := tx.Parents(1)
					sawChange = len(parents) != 0
					if test.crossing {
						if code := tx.ChangeParents(2, []types.ObjID{1}, nil); code != types.E_NONE {
							done <- code
							return
						}
					}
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
			changing := NewTaskFull(3140, 0, compileTestProgram(t, rt.registry, `
try
  chparents(#1, {#2});
except e (E_RECMOVE)
  return {e[1]};
endtry
another_task_commits();
return {parents(#1), children(#2), #1.inherited, #1:probe()};
`), ticks, seconds)
			makeTestWizard(changing.Context, store)
			if err := rt.runTask(changing); err != nil {
				t.Fatal(err)
			}
			if changing.Result.Flow != types.FlowReturn || changing.Result.Val.String() != test.want {
				t.Fatalf("result = %+v, want %s", changing.Result, test.want)
			}
			if !committed || sawChange || calls != 1 || store.CommitRetries() != test.retries {
				t.Fatalf("other task committed = %v, saw the change = %v, calls = %d, retries = %d, want true, false, 1, %d",
					committed, sawChange, calls, store.CommitRetries(), test.retries)
			}
			if store.CommitEscalations() != 0 {
				t.Fatalf("escalations = %d, want none", store.CommitEscalations())
			}
			assertCommitGateReleased(t, store)
		})
	}
}
