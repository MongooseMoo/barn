package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// chparents and recycle do not hold up other tasks: one commits while the slice
// that changed the objects is still running, and sees none of it. A crossing
// change that commits first makes the slice run again on what it left.
func TestAnotherTaskCommitsDuringTopologyChange(t *testing.T) {
	const reparent = `
try
  chparents(#1, {#2});
except e (E_RECMOVE)
  return {e[1]};
endtry
another_task_commits();
return {parents(#1), children(#2), #1.inherited, #1:probe()};
`
	// #2 is a player with a location, a content, a numbered child and an
	// anonymous one.
	const recycled = `
chparents(#2, {#1});
child = create(#2);
move(#2, #1);
move(child, #2);
set_player_flag(#2, 1);
held = players();
recycle(#2);
another_task_commits();
return {held, players(), valid(#2), parents(child) == {#1}, parents(#0.anon) == {#1}, child.location, length(children(#1)), #1.contents};
`
	reparentOther := func(tx *dbstore.StoreTxn) types.ErrorCode { return tx.ChangeParents(2, []types.ObjID{1}, nil) }
	createUnder := func(tx *dbstore.StoreTxn) types.ErrorCode {
		_, code := tx.CreateObject([]types.ObjID{2}, 0)
		return code
	}
	for _, test := range []struct {
		name, program, want string
		crossing            func(*dbstore.StoreTxn) types.ErrorCode
		retries             uint64
	}{
		{"chparents", reparent, `{{#2}, {#1}, 5, 5}`, nil, 0},
		{"chparents, crossing", reparent, `{E_RECMOVE}`, reparentOther, 1},
		{"recycle", recycled, `{{#2}, {}, 0, 1, 1, #-1, 1, {}}`, nil, 0},
		{"recycle, child created", recycled, `{{#2}, {}, 0, 1, 1, #-1, 2, {}}`, createUnder, 1},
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
			anon, code := store.DirectTxn().CreateObject([]types.ObjID{2}, 0, true)
			if code != types.E_NONE {
				t.Fatal(code)
			}
			if code := store.DirectTxn().DefineProperty(0, "anon", dbstore.NewProperty(types.NewAnon(anon), 0, dbstore.PropRead, false, true)); code != types.E_NONE {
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
					sawChange = len(parents) != 0 || !tx.Valid(2)
					if test.crossing != nil {
						if code := test.crossing(tx); code != types.E_NONE {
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
			changing := NewTaskFull(3140, 0, compileTestProgram(t, rt.registry, test.program), ticks, seconds)
			makeTestWizard(changing.Context, store)
			if err := rt.runTask(changing); err != nil {
				t.Fatal(err)
			}
			if changing.Result.Flow != types.FlowReturn || changing.Result.Val.String() != test.want {
				t.Fatalf("result = %+v, want %s", changing.Result, test.want)
			}
			if !committed || sawChange || store.CommitRetries() != test.retries {
				t.Fatalf("other task committed = %v, saw the change = %v, retries = %d, want true, false, %d",
					committed, sawChange, store.CommitRetries(), test.retries)
			}
			if store.CommitEscalations() != 0 {
				t.Fatalf("escalations = %d, want none", store.CommitEscalations())
			}
			assertCommitGateReleased(t, store)
		})
	}
}
