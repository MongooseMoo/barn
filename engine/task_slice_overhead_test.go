package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestUncaughtHookRunsWithoutParentSnapshot(t *testing.T) {
	store := newConflictTestStore(t)
	observe := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
		return types.Ok(types.NewInt(int64(store.ActiveReadTransactions())))
	})
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("slice_active_readers", 0, 0, nil, &observe))
	flags := dbstore.VerbRead | dbstore.VerbExecute | dbstore.VerbDebug
	args := dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}
	store.AddVerb(0, dbstore.NewVerb([]string{"fail_slice"}, 0, flags, args,
		[]string{"raise(E_INVARG);"}))
	store.AddVerb(0, dbstore.NewVerb([]string{"handle_uncaught_error"}, 0, flags, args,
		[]string{"this.v = slice_active_readers(); return 1;"}))

	result, err := rt.RunServerVerbTask(0, "fail_slice", nil, 0)
	if err != nil || result.Flow != types.FlowException || result.Error != types.E_INVARG {
		t.Fatalf("parent result = %+v, err = %v", result, err)
	}
	if got := readRootV(t, store); got != 1 {
		t.Fatalf("snapshots open during the error hook = %d, want 1 (the hook itself)", got)
	}
	if got := store.ActiveReadTransactions(); got != 0 {
		t.Fatalf("snapshots open after the error hook = %d, want 0", got)
	}
}

func BenchmarkTaskSliceOverhead(b *testing.B) {
	for _, tc := range []struct {
		name, source string
	}{
		{"complete", "return 7;"},
		{"suspend_resume", "suspend(0); return 7;"},
		{"suspend_loop_100", "for i in [1..100] suspend(0); endfor return 7;"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			rt := NewRuntime(dbstore.NewStore())
			b.Cleanup(rt.Stop)
			source := []string{tc.source}
			b.ReportAllocs()
			for b.Loop() {
				outcome := rt.Eval(types.ObjNothing, source)
				if outcome.Panic != nil || len(outcome.Diagnostics) != 0 || outcome.Result.Val != types.NewInt(7) {
					b.Fatalf("eval outcome = %+v", outcome)
				}
			}
		})
	}
}
