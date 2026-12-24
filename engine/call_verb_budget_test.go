package engine

import (
	"runtime/debug"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestCallVerbReleasesCurrentSnapshot(t *testing.T) {
	// Finalizers must not conceal a snapshot retained after the hook returns.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	for _, entry := range []string{"argstr", "sweep hook"} {
		t.Run(entry, func(t *testing.T) {
			for _, test := range []struct {
				name      string
				code      string
				wantValue int64
				wantError types.ErrorCode
				renew     bool
			}{
				{name: "read", code: "observe_hook_snapshot(); return #0.v;"},
				{name: "write", code: "observe_hook_snapshot(); #0.v = 42; return #0.v;", wantValue: 42},
				{name: "error", code: "observe_hook_snapshot(); #0.v = 7; raise(E_INVARG);", wantValue: 7, wantError: types.E_INVARG},
				{name: "run_gc", code: "observe_hook_snapshot(); run_gc(); observe_hook_snapshot(); #0.v = 42; return #0.v;", wantValue: 42, renew: true},
			} {
				t.Run(test.name, func(t *testing.T) {
					store := newConflictTestStore(t)
					var observe builtins.BuiltinFunc
					rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("observe_hook_snapshot", 0, 0, nil, &observe))
					defer rt.Stop()
					var snapshots []*dbstore.StoreTxn
					observe = func(ctx *builtins.Execution, _ []types.Value) types.Result {
						snapshots = append(snapshots, ctx.StoreTxn)
						return types.Ok(types.NewInt(0))
					}
					admissionVerb(t, store, "snapshot_probe", test.code)
					var result types.Result
					if entry == "argstr" {
						result = rt.CallVerbWithArgstr(0, "snapshot_probe", nil, 0, "probe")
					} else {
						ctx := task.NewContext()
						ctx.Player = 0
						ctx.StoreTxn = store.DirectTxn()
						rt.lifecycle.SweepMu.Lock()
						defer rt.lifecycle.SweepMu.Unlock()
						rt.lifecycle.VMStartMu.Lock()
						defer rt.lifecycle.VMStartMu.Unlock()
						rt.acquireSweepContext(ctx)
						defer rt.releaseSweepContext(ctx)
						result = rt.session.CallVerb(0, "snapshot_probe", nil, rt.session.NewExecution(ctx, nil))
					}
					if test.wantError != types.E_NONE {
						if result.Flow != types.FlowException || result.Error != test.wantError {
							t.Fatalf("hook result = %+v, want exception %v", result, test.wantError)
						}
					} else if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_INT || result.Val.Int() != test.wantValue {
						t.Fatalf("hook result = %+v, want return %d", result, test.wantValue)
					}
					if got := readRootV(t, store); got != test.wantValue {
						t.Fatalf("published #0.v = %d, want %d", got, test.wantValue)
					}
					if len(snapshots) == 0 {
						t.Fatal("hook did not observe its snapshot")
					}
					if test.renew {
						if len(snapshots) != 2 {
							t.Fatalf("observed snapshots = %d, want 2", len(snapshots))
						}
						// run_gc renews an ordinary hook, but is a no-op inside
						// the sweep barrier whose lock is already held above.
						if renewed := snapshots[0] != snapshots[1]; renewed != (entry == "argstr") {
							t.Fatalf("snapshot renewed = %v for %s", renewed, entry)
						}
					}
					if got := store.ActiveReadTransactions(); got != 0 {
						t.Fatalf("active read transactions after hook = %d, want 0", got)
					}
				})
			}
		})
	}
}

func TestCallVerbForegroundBudget(t *testing.T) {
	for _, entry := range []string{"direct", "argstr", "owned_hook", "sweep_hook"} {
		t.Run(entry, func(t *testing.T) {
			store := newConflictTestStore(t)
			var observe builtins.BuiltinFunc
			rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("observe_hook_budget", 0, 0, nil, &observe))
			defer rt.Stop()
			ticks, seconds := foregroundTaskLimits(rt.store)
			var remaining []int64
			observe = func(ctx *builtins.Execution, _ []types.Value) types.Result {
				remaining = append(remaining, ctx.TicksRemaining)
				if got := ctx.Task.SecondsLeft(); got <= 0 || got > seconds {
					t.Errorf("seconds left = %v, want positive foreground budget <= %v", got, seconds)
				}
				if got := ctx.Task.TicksLeft(); got <= 0 || got > ticks {
					t.Errorf("task ticks left = %v, want positive foreground budget <= %v", got, ticks)
				}
				return types.Ok(types.NewInt(0))
			}
			admissionVerb(t, store, "budget_probe", "observe_hook_budget(); total = 0; for i in [1..2000] total = total + i; endfor observe_hook_budget(); return total;")
			var result types.Result
			switch entry {
			case "direct":
				result = rt.CallVerb(0, "budget_probe", nil, 0)
			case "argstr":
				result = rt.CallVerbWithArgstr(0, "budget_probe", nil, 0, "probe")
			case "sweep_hook":
				ctx := task.NewContext()
				ctx.Player = 0
				ctx.StoreTxn = store.DirectTxn()
				rt.acquireSweepContext(ctx)
				defer rt.releaseSweepContext(ctx)
				result = rt.session.CallVerb(0, "budget_probe", nil, rt.session.NewExecution(ctx, nil))
			case "owned_hook":
				owner := &Task{State: task.State{ID: 91001, Owner: 0}}
				if !rt.acquireTaskExecution(owner) {
					t.Fatal("could not acquire hook owner")
				}
				defer rt.releaseTaskExecution(owner.ID)
				ctx := task.NewContext()
				ctx.Player = 0
				ctx.StoreTxn = store.DirectTxn()
				rt.acquireExecutionContext(ctx, owner.ID)
				defer rt.releaseExecutionContext(ctx, owner.ID)
				result = rt.session.CallVerb(0, "budget_probe", nil, rt.session.NewExecution(ctx, &owner.State))
			}
			if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_INT || result.Val.Int() != 2001000 {
				t.Fatalf("finite hook result = %+v, want return 2001000", result)
			}
			if len(remaining) != 2 || remaining[0]-remaining[1] < 1024 || remaining[1] <= 0 {
				t.Fatalf("remaining ticks = %v, want >1024 ticks consumed below foreground limit", remaining)
			}
		})
	}
}

func TestCallVerbExhaustedCPUStillStopsExecution(t *testing.T) {
	store := newConflictTestStore(t)
	var expire builtins.BuiltinFunc
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("expire_hook_budget", 0, 0, nil, &expire))
	defer rt.Stop()
	expire = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		ctx.Task.ResetExecutionBudget(ctx.Task.TicksLimit, 0, time.Now())
		return types.Ok(types.NewInt(0))
	}
	admissionVerb(t, store, "expired_probe", "expire_hook_budget(); for i in [1..2000] endfor return 42;")
	var result types.Result
	records := captureRecords(t, func() { result = rt.CallVerb(0, "expired_probe", nil, 0) })
	if result.Flow != types.FlowException || result.Error != types.E_MAXREC || result.Val.Str() != "E_MAXREC: seconds limit exceeded" {
		t.Fatalf("expired hook result = %+v, want seconds limit exceeded", result)
	}
	for _, record := range records {
		if record["msg"] == "verb call exception" && record["verb"] == "expired_probe" {
			if record["error_msg"] != "Task ran out of seconds" || record["error_reason"] != "seconds_budget" {
				t.Fatalf("expired hook logged %v (%v), want Task ran out of seconds (seconds_budget)",
					record["error_msg"], record["error_reason"])
			}
			return
		}
	}
	t.Fatal("missing expired hook traceback")
}

func TestCallVerbInContextPreservesParentBudget(t *testing.T) {
	for _, expired := range []bool{false, true} {
		name := "live"
		if expired {
			name = "expired"
		}
		t.Run(name, func(t *testing.T) {
			store := newConflictTestStore(t)
			rt := newTestRuntimeWithBuiltins(t, store)
			defer rt.Stop()
			admissionVerb(t, store, "nested_probe", "total = 0; for i in [1..2000] total = total + i; endfor return total;")
			parent := &Task{State: task.State{Owner: 0}}
			anchor := time.Now()
			seconds := 2.0
			if expired {
				seconds = 0
			}
			parent.ResetExecutionBudget(40000, seconds, anchor)
			ctx := task.NewContext()
			ctx.Store = store
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer ctx.StoreTxn.Release()
			ctx.Player = 0
			ctx.ThisObj = 42
			ctx.ThisValue = types.NewAnon(42)
			ctx.Verb = "parent"
			ctx.Programmer = 43
			ctx.ThreadMode = false
			ctx.TicksRemaining = 40000
			parent.PushFrame(types.ActivationFrame{This: ctx.ThisObj, Verb: ctx.Verb, Programmer: ctx.Programmer})
			savedThisValue, callerWizard := ctx.ThisValue, ctx.IsWizard()
			result := rt.CallVerbInContext(0, "nested_probe", nil, rt.session.NewExecution(ctx, &parent.State))
			if expired {
				if result.Flow != types.FlowException || result.Error != types.E_MAXREC || result.Val.Str() != "E_MAXREC: seconds limit exceeded" {
					t.Fatalf("expired nested hook = %+v, want inherited seconds limit exceeded", result)
				}
			} else if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_INT || result.Val.Int() != 2001000 {
				t.Fatalf("live nested hook = %+v, want return 2001000", result)
			}
			if parent.StartTime != anchor || parent.SecondsLimit != seconds {
				t.Fatalf("parent budget changed: anchor %v seconds %v", parent.StartTime, parent.SecondsLimit)
			}
			if ctx.TicksRemaining >= 40000 || ctx.BuiltinTicksConsumed <= 0 {
				t.Fatalf("nested execution did not charge parent: remaining %d consumed %d", ctx.TicksRemaining, ctx.BuiltinTicksConsumed)
			}
			if ctx.ThisObj != 42 || ctx.ThisValue != savedThisValue || ctx.Verb != "parent" || ctx.Programmer != 43 || ctx.IsWizard() != callerWizard || ctx.ThreadMode {
				t.Errorf("parent context after hook: this #%d, value %v, verb %q, programmer #%d, wizard %v, thread mode %v",
					ctx.ThisObj, ctx.ThisValue, ctx.Verb, ctx.Programmer, ctx.IsWizard(), ctx.ThreadMode)
			}
			if stack := parent.GetCallStack(); len(stack) != 1 || stack[0].Verb != "parent" {
				t.Errorf("parent call stack after hook: %+v", stack)
			}
		})
	}
}

func TestCallVerbInContextSharesParentFrameLimit(t *testing.T) {
	store := newConflictTestStore(t)
	rt := newTestRuntimeWithBuiltins(t, store)
	t.Cleanup(rt.Stop)
	admissionVerb(t, store, "leaf", "return 7;")
	admissionVerb(t, store, "callback", "return this:leaf();")
	limit := rt.session.GetMaxStackDepth(store)
	for _, tc := range []struct {
		name      string
		remaining int
		verb      string
		wantError bool
	}{
		{name: "last frame", remaining: 1, verb: "leaf"},
		{name: "fits two frames", remaining: 2, verb: "callback"},
		{name: "cannot start callback", remaining: 0, verb: "leaf", wantError: true},
		{name: "cannot start callee", remaining: 1, verb: "callback", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := NewTask(1, 0, 1000, 5)
			parent.ResetExecutionBudget(1000, 5, time.Now())
			depth := limit - tc.remaining
			for range depth {
				parent.PushFrame(types.ActivationFrame{This: 0, Verb: "parent"})
			}
			ctx := task.NewContext()
			ctx.Store = store
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer ctx.StoreTxn.Release()
			ctx.Player, ctx.Programmer, ctx.ThisObj, ctx.Verb = 0, 0, 0, "parent"
			ctx.TicksRemaining = 1000
			result := rt.session.CallVerb(0, tc.verb, nil, rt.session.NewExecution(ctx, &parent.State))
			if tc.wantError {
				if result.Flow != types.FlowException || result.Error != types.E_MAXREC || result.Reason != types.ExceptionReasonFrameDepth {
					t.Fatalf("result = %+v, want frame-depth E_MAXREC", result)
				}
			} else if result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(7)) {
				t.Fatalf("result = %+v, want return 7", result)
			}
			if stack := parent.GetCallStack(); len(stack) != depth || ctx.Verb != "parent" {
				t.Fatalf("parent depth = %d and verb = %q, want %d and parent", len(stack), ctx.Verb, depth)
			}
		})
	}
}
