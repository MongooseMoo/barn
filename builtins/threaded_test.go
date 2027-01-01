package builtins

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestThreadedCompletionLogsRejectionOnlyWhileSuspended(t *testing.T) {
	for _, tc := range []struct {
		name    string
		advance func(*task.State)
		warn    bool
	}{
		{"new suspension", func(tk *task.State) {
			tk.SetState(task.TaskRunning)
			tk.SuspendIndefinite()
		}, true},
		{"killed task", func(tk *task.State) { tk.SetState(task.TaskKilled) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, tk := threadedCtx()
			var output bytes.Buffer
			ctx.Log = slog.New(slog.NewJSONHandler(&output, nil))
			unblock := make(chan struct{})
			result := runInBackground(ctx, func() types.Result {
				<-unblock
				return types.Ok(types.NewInt(7))
			})
			if result.Flow != types.FlowSuspend {
				t.Fatalf("background call flow = %v, want suspend", result.Flow)
			}
			FlushPendingEffects(ctx)
			tc.advance(tk)
			wantState := tk.GetState()
			close(unblock)

			background := &ctx.Session.runtime.background
			deadline := time.Now().Add(time.Second)
			for len(background.activeBackgroundHandles()) != 0 {
				if time.Now().After(deadline) {
					t.Fatal("background operation did not finish")
				}
				time.Sleep(time.Millisecond)
			}
			if got := tk.GetState(); got != wantState {
				t.Fatalf("stale completion changed task state to %v, want %v", got, wantState)
			}
			got := output.String()
			if strings.Contains(got, "threaded completion rejected while task suspended") != tc.warn {
				t.Fatalf("warning presence = %v, log: %s", tc.warn, got)
			}
		})
	}
}

// threadedCtx is a wizard execution on a task's root VM with thread mode on.
func threadedCtx() (*Execution, *task.State) {
	ctx, taskValue := sqliteAsyncCtx()
	ctx.RuntimeOptions = config.Options{OutboundNetwork: true}
	ctx.BeforeIrreversibleEffect = func(string) bool {
		panic("a threaded call crossed the irreversible-effect boundary")
	}
	return ctx, taskValue
}

func TestBackgroundTestStartsOnlyAfterCommit(t *testing.T) {
	for _, commit := range []bool{false, true} {
		name := "discard"
		if commit {
			name = "commit"
		}
		t.Run(name, func(t *testing.T) {
			ctx, taskValue := threadedCtx()
			t.Cleanup(taskValue.Kill)
			result := admitTestBuiltin("background_test", ctx, []types.Value{types.NewStr("ready"), types.NewInt(1)})
			if got := ctx.Session.runtime.background.activeBackgroundHandles(); len(got) != 0 {
				t.Fatalf("background handles before commit = %v, want none", got)
			}
			if result.Flow != types.FlowSuspend || len(ctx.PendingEffects) != 1 ||
				ctx.PendingEffects[0].Kind != task.PendingEffectAsyncStart {
				t.Fatalf("background_test returned %+v and %d pending effects, want a deferred suspension", result, len(ctx.PendingEffects))
			}
			if !commit {
				DiscardPendingEffects(ctx)
				FlushPendingEffects(ctx)
				if got := ctx.Session.runtime.background.activeBackgroundHandles(); len(got) != 0 {
					t.Fatalf("discarded attempt started background handles %v", got)
				}
				return
			}
			FlushPendingEffects(ctx)
			deadline := time.Now().Add(3 * time.Second)
			for taskValue.GetState() == task.TaskSuspended && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if taskValue.GetState() != task.TaskQueued || taskValue.WakeValue.Str() != "ready" {
				t.Fatalf("committed background_test did not queue its return value")
			}
		})
	}
}

func TestBackgroundTestReleasesHandleOnCancellation(t *testing.T) {
	for _, cancellation := range []string{"kill", "shutdown"} {
		t.Run(cancellation, func(t *testing.T) {
			ctx, taskValue := threadedCtx()
			runContext, shutdown := context.WithCancel(context.Background())
			t.Cleanup(shutdown)
			t.Cleanup(taskValue.Kill)
			configureTestHost(ctx.Session, func(host *Host) { host.RuntimeContext = runContext })
			result := admitTestBuiltin("background_test", ctx, []types.Value{types.NewStr("ready"), types.NewInt(5)})
			if result.Flow != types.FlowSuspend {
				t.Fatalf("background_test returned %+v, want suspension", result)
			}
			FlushPendingEffects(ctx)
			if got := ctx.Session.runtime.background.activeBackgroundHandles(); len(got) != 1 {
				t.Fatalf("active background handles = %v, want one", got)
			}
			if cancellation == "kill" {
				taskValue.Kill()
			} else {
				shutdown()
			}
			deadline := time.Now().Add(time.Second)
			for len(ctx.Session.runtime.background.activeBackgroundHandles()) != 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if got := ctx.Session.runtime.background.activeBackgroundHandles(); len(got) != 0 {
				t.Fatalf("background handles after %s = %v, want none", cancellation, got)
			}
			if cancellation == "kill" {
				if got := taskValue.GetState(); got != task.TaskKilled {
					t.Fatalf("killed task state = %v, want killed", got)
				}
			} else if taskValue.GetState() != task.TaskQueued || taskValue.WakeValue.ErrCode() != types.E_INTRPT {
				t.Fatal("runtime shutdown did not queue E_INTRPT")
			}
		})
	}
}

// A threaded call suspends, starts its work only when the slice commits, and
// resumes the task with the work's value.
func TestThreadedSortSuspendsAndResumesWithValue(t *testing.T) {
	ctx, taskValue := threadedCtx()
	list := types.NewList([]types.Value{types.NewInt(3), types.NewInt(1), types.NewInt(2)})

	result := admitTestBuiltin("sort", ctx, []types.Value{list})
	if result.Flow != types.FlowSuspend {
		t.Fatalf("sort flow = %v, want suspend", result.Flow)
	}
	if len(ctx.PendingEffects) != 1 {
		t.Fatalf("pending effects = %d, want the deferred start", len(ctx.PendingEffects))
	}
	if got := taskValue.GetState(); got != task.TaskSuspended {
		t.Fatalf("task state = %v, want suspended", got)
	}
	FlushPendingEffects(ctx)
	waitForSQLiteResume(t, taskValue)
	if got := taskValue.WakeValue.String(); got != "{1, 2, 3}" {
		t.Fatalf("wake value = %s, want {1, 2, 3}", got)
	}
}

// A threaded sort's element error is the wake value, which the VM raises on
// resume; an inline sort returns the same error as its value.
func TestSortCallbackErrorByThreadMode(t *testing.T) {
	mixed := types.NewList([]types.Value{types.NewInt(1), types.NewStr("a")})

	ctx, taskValue := threadedCtx()
	if result := admitTestBuiltin("sort", ctx, []types.Value{mixed}); result.Flow != types.FlowSuspend {
		t.Fatalf("threaded sort flow = %v, want suspend", result.Flow)
	}
	FlushPendingEffects(ctx)
	waitForSQLiteResume(t, taskValue)
	if taskValue.WakeValue.Type() != types.TYPE_ERR || taskValue.WakeValue.ErrCode() != types.E_TYPE {
		t.Fatalf("threaded wake value = %v, want E_TYPE", taskValue.WakeValue)
	}

	inline, _ := threadedCtx()
	inline.ThreadMode = false
	result := admitTestBuiltin("sort", inline, []types.Value{mixed})
	if result.Flow != types.FlowNormal || result.Val.Type() != types.TYPE_ERR || result.Val.ErrCode() != types.E_TYPE {
		t.Fatalf("unthreaded sort = %+v, want the value E_TYPE", result)
	}
}

// A nested VM cannot suspend, so the work runs inline, and it gets what a
// resumed task would: the value, or its error raised.
func TestThreadedBuiltinsRunInlineWhereSuspendIsNotHonored(t *testing.T) {
	ctx, taskValue := threadedCtx()
	ctx.CanSuspend = false

	list := types.NewList([]types.Value{types.NewInt(3), types.NewInt(1), types.NewInt(3)})
	sorted := admitTestBuiltin("sort", ctx, []types.Value{list})
	if sorted.Flow != types.FlowNormal || sorted.Val.String() != "{1, 3, 3}" {
		t.Fatalf("nested sort = %+v, want {1, 3, 3}", sorted)
	}
	members := builtinAllMembers(ctx, []types.Value{types.NewInt(3), list})
	if members.Flow != types.FlowNormal || members.Val.String() != "{1, 3}" {
		t.Fatalf("nested all_members = %+v, want {1, 3}", members)
	}
	mixed := types.NewList([]types.Value{types.NewInt(1), types.NewStr("a")})
	if raised := admitTestBuiltin("sort", ctx, []types.Value{mixed}); raised.Flow != types.FlowException || raised.Error != types.E_TYPE {
		t.Fatalf("nested sort error = %+v, want E_TYPE raised", raised)
	}
	if got := taskValue.GetState(); got != task.TaskRunning {
		t.Fatalf("task state = %v, want still running", got)
	}
	if len(ctx.PendingEffects) != 0 {
		t.Fatalf("pending effects = %d, want none", len(ctx.PendingEffects))
	}
}

// A threaded curl() issues its request after the slice commits: it neither
// takes the exclusive commit gate nor marks the attempt irreversible.
func TestThreadedCurlDefersRequestWithoutCommitGate(t *testing.T) {
	ctx, taskValue := threadedCtx()

	result := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr("http://[")})
	if result.Flow != types.FlowSuspend {
		t.Fatalf("curl flow = %v, want suspend", result.Flow)
	}
	if ctx.IrreversibleSideEffect {
		t.Fatal("threaded curl marked the attempt irreversible")
	}
	if len(ctx.PendingEffects) != 1 {
		t.Fatalf("pending effects = %d, want the deferred request", len(ctx.PendingEffects))
	}
	FlushPendingEffects(ctx)
	waitForSQLiteResume(t, taskValue)
	requireCurlWorkerError(t, taskValue.WakeValue, types.E_INVARG, "")
}

// An inline curl() is an irreversible effect inside the slice.
func TestUnthreadedCurlCrossesIrreversibleBoundary(t *testing.T) {
	ctx, taskValue := threadedCtx()
	ctx.ThreadMode = false
	crossings := 0
	ctx.BeforeIrreversibleEffect = func(string) bool {
		crossings++
		return false
	}

	result := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr("http://[")})
	if !result.IsNormal() {
		t.Fatalf("curl = %+v, want a normal error-map result", result)
	}
	requireCurlWorkerError(t, result.Val, types.E_INVARG, "")
	if crossings != 1 || !ctx.IrreversibleSideEffect {
		t.Fatalf("crossings = %d irreversible = %v, want 1 and true", crossings, ctx.IrreversibleSideEffect)
	}
	if got := taskValue.GetState(); got != task.TaskRunning {
		t.Fatalf("task state = %v, want still running", got)
	}
}

// threads() lists a handle only while threaded work runs (Toast background.cc
// background_process_table): none for the running task itself, one while the
// work is in flight, and none again, with numbering restarted at 1, once the
// work has finished.
func TestThreadsListsBackgroundHandlesOnly(t *testing.T) {
	ctx, _ := threadedCtx()
	if got := builtinThreads(ctx, nil); got.Flow != types.FlowNormal || got.Val.String() != "{}" {
		t.Fatalf("threads() with no background work = %+v, want {}", got)
	}

	for round := 0; round < 2; round++ {
		ctx, taskValue := threadedCtx()
		unblock := make(chan struct{})
		result := runInBackground(ctx, func() types.Result {
			<-unblock
			return types.Ok(types.NewInt(7))
		})
		if result.Flow != types.FlowSuspend {
			t.Fatalf("round %d: flow = %v, want suspend", round, result.Flow)
		}
		FlushPendingEffects(ctx)
		other, _ := threadedCtx()
		if got := builtinThreads(other, nil).Val.String(); got != "{}" {
			t.Errorf("independent session reports threads = %s, want {}", got)
		}
		if got := builtinThreads(ctx, nil).Val.String(); got != "{1}" {
			t.Fatalf("round %d: threads() during background work = %s, want {1}", round, got)
		}
		close(unblock)
		waitForSQLiteResume(t, taskValue)
		deadline := time.Now().Add(time.Second)
		for len(ctx.Session.runtime.background.activeBackgroundHandles()) != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if got := builtinThreads(ctx, nil).Val.String(); got != "{}" {
			t.Fatalf("round %d: threads() after background work = %s, want {}", round, got)
		}
	}
}

// Toast raises E_QUOTA while max_background_threads calls are unfinished
// (background.cc can_create_thread): 20 by default, no limit when negative.
func TestMaxBackgroundThreads(t *testing.T) {
	for _, test := range []struct {
		option types.Value
		active int
		want   bool
	}{
		{types.None, 19, true},
		{types.None, 20, false},
		{types.NewStr("1"), 19, true},
		{types.NewInt(0), 0, false},
		{types.NewInt(-1), 30, true},
		{types.NewInt(1), 0, true},
		{types.NewInt(1), 1, false},
		{types.NewInt(1<<32 + 1), 1, false},
	} {
		ctx, tk := threadedCtx()
		t.Cleanup(tk.Kill)
		store := dbstore.NewStore()
		root := dbstore.NewObjectBuilder(0)
		root.SetProperty("server_options", dbstore.NewProperty(types.NewObj(1), 0, dbstore.PropRead, false, true))
		options := dbstore.NewObjectBuilder(1)
		if !test.option.IsNone() {
			options.SetProperty("max_background_threads", dbstore.NewProperty(test.option, 0, dbstore.PropRead, false, true))
		}
		for _, object := range []*dbstore.Object{root.Build(), options.Build()} {
			if err := store.Add(object); err != nil {
				t.Fatal(err)
			}
		}
		ctx.Store, ctx.StoreTxn = store, store.DirectTxn()
		background := &ctx.Session.runtime.background
		for range test.active {
			background.acquireBackgroundHandle()
		}
		if got := threadedCallAllowed(ctx); got != test.want {
			t.Errorf("option %v with %d calls active: allowed = %v, want %v", test.option, test.active, got, test.want)
		}
		ctx.ThreadMode = false
		if !threadedCallAllowed(ctx) {
			t.Errorf("option %v limits a call outside thread mode", test.option)
		}
	}
}

func TestBackgroundHandlesAreListedNewestFirst(t *testing.T) {
	ctx, tk := threadedCtx()
	t.Cleanup(tk.Kill)
	background := &ctx.Session.runtime.background
	for range 3 {
		background.acquireBackgroundHandle()
	}
	if got := background.activeBackgroundHandles(); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Errorf("handles = %v, want newest first", got)
	}
}

// background_test() takes its text and its seconds as options (background.cc
// background_test_callback).
func TestBackgroundTestDefaults(t *testing.T) {
	ctx, tk := threadedCtx()
	t.Cleanup(tk.Kill)
	ctx.ThreadMode = false
	for _, args := range [][]types.Value{nil, {types.NewStr("text")}} {
		want := "Hello, world."
		if len(args) > 0 {
			want = args[0].Str()
		}
		if result := admitTestBuiltin("background_test", ctx, args); !result.IsNormal() || result.Val.Str() != want {
			t.Errorf("background_test(%v) = %+v, want %q", args, result, want)
		}
	}
	ctx.ThreadMode = true
	if result := admitTestBuiltin("background_test", ctx, nil); result.Flow != types.FlowSuspend {
		t.Errorf("background_test() = %+v, want a five second wait", result)
	}
	if info := builtinFunctionInfo(ctx, []types.Value{types.NewStr("background_test")}); !info.IsNormal() || info.Val.String() != `{"background_test", 0, 2, {2, 0}}` {
		t.Errorf("function_info(\"background_test\") = %v", info.Val)
	}
}
