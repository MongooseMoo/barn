package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Hold the external call itself. An independent commit must finish while
// the VM is still in the call. Force a second collision after result delivery
// to check that only the suffix replays, including in an exception handler.
func TestSplitIO(t *testing.T) {
	for _, test := range []struct {
		name, body string
		raises     bool
	}{
		{"return", `v = file_close(1);`, false},
		{"catch", `try file_close(1); except e (E_INVARG) v=e[1]==E_INVARG ? 42 | -1; endtry`, true},
		{"dynamic", `v = call_function("file_close",1);`, false},
		{"wake", `suspend(0); v = file_close(1);`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			var events []string
			var deferEvent builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
				label := args[0].Str()
				ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{Kind: task.PendingEffectAsyncStart, Start: func() { events = append(events, label) }})
				return types.Ok(types.NewInt(0))
			}
			var effect builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
				events = append(events, "io")
				if v, ec := store.DirectTxn().PropertyValue(0, "write_value"); ec != types.E_NONE || v.Int() != 7 {
					t.Fatalf("prefix not published: %v, %v", v, ec)
				}
				done := make(chan types.ErrorCode, 1)
				go func() {
					tx := store.BeginSnapshot(0)
					defer tx.Release()
					if ec := tx.SetPropertyValue(0, "read_value", types.NewInt(80)); ec != types.E_NONE {
						done <- ec
						return
					}
					done <- tx.Commit()
				}()
				select {
				case ec := <-done:
					if ec != types.E_NONE {
						t.Fatal(ec)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("unrelated commit blocked by I/O")
				}
				if test.raises {
					return types.Err(types.E_INVARG)
				}
				return types.Ok(types.NewInt(42))
			}
			slot := testBuiltinSlot("file_close", 1, 1, []int64{0}, &effect)
			slot.Effect, slot.Boundary = builtins.Irreversible, builtins.SplitSlice
			bump, calls := bumpReadValueLiveOnce(t, store)
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 4, slot, bump, testBuiltinSlot("defer_event", 1, 1, []int64{2}, &deferEvent))
			rtask := NewTaskFull(96100, 0, compileTestProgram(t, rt.registry, `
#0.write_value = 7;
defer_event("prefix");
`+test.body+`
r=#0.read_value;
bump_read_value_live_once();
defer_event("suffix");
#0.write_value = r;
return {v,r};
`), 30000, 10)
			makeTestWizard(rtask.Context, store)
			runSQLiteTaskToCompletion(t, rt, rtask)
			if got := rtask.Result.Val.String(); rtask.Result.Flow != types.FlowReturn || got != "{42, 81}" || *calls != 2 || !slices.Equal(events, []string{"prefix", "io", "suffix"}) {
				t.Fatalf("result=%+v (%s), attempts=%d, events=%v", rtask.Result, got, *calls, events)
			}
		})
	}
}
