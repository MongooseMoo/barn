package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestThreadedContinuationRetriesOnlyUnpublishedSlice(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); fmt.Fprint(w, "once") }))
	defer server.Close()
	options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = "+server.Listener.Addr().String()), "continuation test")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, setup, operation, want string }{
		{"sort", "", `sort({3, 1, 2})`, "{1, 2, 3}"},
		{"all_members", "", `all_members(1, {1, 2, 1})`, "{1, 3}"},
		{"read", "", `read(#0)`, `"delivered"`}, // An explicit target: omitted read() needs the task to come from that connection's input.
		{"sqlite", `#0.h = sqlite_open(":memory:"); sqlite_query(#0.h, "CREATE TABLE t(x INTEGER)");`, `sqlite_query(#0.h, "INSERT INTO t VALUES (7)")`, "{}"},
		{"curl", "", fmt.Sprintf(`curl(%q)`, server.URL), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newConflictTestStore(t)
			if code := store.DirectTxn().DefineProperty(0, "h", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
				t.Fatal(code)
			}
			entries, attempts := 0, 0
			entry := builtins.BuiltinFunc(func(_ *builtins.Execution, _ []types.Value) types.Result {
				entries++
				return types.Ok(types.NewInt(0))
			})
			conflict := builtins.BuiltinFunc(func(_ *builtins.Execution, _ []types.Value) types.Result {
				attempts++
				if attempts == 1 {
					if code := store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(50)); code != types.E_NONE {
						return types.Err(code)
					}
				}
				return types.Ok(types.NewInt(0))
			})
			s := newTestRuntimeWithWorkersAndBuiltins(t, store, options, 1,
				testBuiltinSlot("entry", 0, 0, nil, &entry), testBuiltinSlot("conflict", 0, 0, nil, &conflict))
			defer s.Stop()
			if tc.name == "read" {
				configureTestHost(s.session, func(host *builtins.Host) { host.ConnManager = newBenchConnManager([]types.ObjID{0}) })
			}
			ticks, seconds := foregroundTaskLimits(s.store)
			if tc.setup != "" {
				setup := NewTaskFull(8100, 0, compileTestProgram(t, s.registry, tc.setup+" return 1;"), ticks, seconds)
				makeTestWizard(setup.Context, store)
				runSQLiteTaskToCompletion(t, s, setup)
				if setup.Result.Flow != types.FlowReturn {
					t.Fatalf("setup=%+v", setup.Result)
				}
				defer s.EvalCommandOutput(0, "return sqlite_close(#0.h);")
			}
			queued := NewTaskFull(8101, 0, compileTestProgram(t, s.registry, fmt.Sprintf(`
entry();
#0.v = 1;
sorted = %s;
before = #0.v;
conflict();
#0.v = before + 1;
return sorted;
`, tc.operation)), ticks, seconds)
			makeTestWizard(queued.Context, store)
			if tc.name == "read" {
				s.taskManager.RegisterTask(queued)
				if err := s.runTask(queued); err != nil {
					t.Fatal(err)
				}
				if s.taskManager.FindReadingTask(0) != queued {
					t.Fatal("read did not suspend")
				}
				if !s.ResumeReadingTask(0, "delivered") {
					t.Fatal("input was not delivered")
				}
			} else {
				runSQLiteTaskToCompletion(t, s, queued)
			}
			if entries != 1 || attempts != 2 || store.CommitRetries() != 1 || readRootV(t, store) != 51 || queued.Result.Flow != types.FlowReturn || (tc.want != "" && queued.Result.Val.String() != tc.want) {
				t.Fatalf("entries=%d attempts=%d retries=%d final=%d result=%+v", entries, attempts, store.CommitRetries(), readRootV(t, store), queued.Result)
			}
			if tc.name == "curl" && requests.Load() != 1 {
				t.Fatalf("HTTP requests=%d, want 1", requests.Load())
			}
			if tc.name == "sqlite" && s.EvalCommandOutput(0, "return sqlite_query(#0.h, \"SELECT COUNT(*) FROM t\");") != "{1, {{1}}}" {
				t.Fatal("SQL INSERT was replayed")
			}
		})
	}
}

func TestResuspendedTaskReleasesEarlierRetrySnapshots(t *testing.T) {
	store := newConflictTestStore(t)
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	ticks, seconds := foregroundTaskLimits(store)
	program := compileTestProgram(t, rt.registry, `for i in [1..4] tasks = queued_tasks(); suspend(0); endfor return i;`)
	queued := NewTaskFull(8111, 0, program, ticks, seconds)
	queued.VerbName = "resuspend"
	makeTestWizard(queued.Context, store)

	runSlice := func() {
		t.Helper()
		if err := rt.runTask(queued); err != nil {
			t.Fatal(err)
		}
		if queued.Result.Flow != types.FlowSuspend {
			t.Fatalf("slice result = %v, want suspension", queued.Result.Flow)
		}
	}
	runSlice()
	stack := queued.GetCallStack()
	if len(stack) == 0 || stack[0].RuntimeVariableSnapshot == nil {
		t.Fatal("first suspension did not capture its frame variables")
	}
	first := weak.Make(stack[0].RuntimeVariableSnapshot)
	runSlice()
	runSlice()
	runtime.GC()
	if first.Value() != nil {
		t.Fatal("live suspended task retained its first frame snapshot after two more slices")
	}
	runtime.KeepAlive(queued)
}

func TestContinuationRetriesDiscardEffectsAndTaskLocalChanges(t *testing.T) {
	store := newConflictTestStore(t)
	attempts, effects, completions := 0, 0, 0
	var remaining []int64
	conflict := builtins.BuiltinFunc(func(ctx *builtins.Execution, _ []types.Value) types.Result {
		attempts++
		remaining = append(remaining, ctx.TicksRemaining)
		if !ctx.StoreTxn.IsCommitGateExempt() {
			if code := store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(int64(attempts*10))); code != types.E_NONE {
				return types.Err(code)
			}
		}
		ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{Kind: task.PendingEffectAsyncStart, Start: func() { effects++ }})
		return types.Ok(types.NewInt(0))
	})
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("conflict", 0, 0, nil, &conflict))
	defer rt.Stop()
	ticks, seconds := foregroundTaskLimits(rt.store)
	queued := NewTaskFull(8110, 0, compileTestProgram(t, rt.registry, `set_task_local(7); suspend(0); old = task_local(); set_task_local(old + 1); before = #0.v; conflict(); #0.v = before + 1; return task_local();`), ticks, seconds)
	makeTestWizard(queued.Context, store)
	queued.SetOnComplete(func(types.Result) { completions++ })
	runSQLiteTaskToCompletion(t, rt, queued)
	if attempts != maxConflictRetryAttempts || effects != 1 || completions != 1 || queued.Result.Val.Int() != 8 || readRootV(t, store) != int64(escalateAfterAttempts*10+1) || store.CommitEscalations() != 1 || store.CommitRetries() != uint64(escalateAfterAttempts) {
		t.Fatalf("attempts=%d effects=%d completions=%d result=%+v v=%d", attempts, effects, completions, queued.Result, readRootV(t, store))
	}
	for i := 1; i < len(remaining); i++ {
		if remaining[i] != remaining[0] {
			t.Fatalf("failed attempts changed the replayed instruction budget: %v", remaining)
		}
	}
}

// Each attempt is well inside the seconds limit; together they are far past it.
// Toast runs such a task once, so it must not run out of seconds here.
func TestDiscardedAttemptsAreNotChargedSeconds(t *testing.T) {
	const limit, work = 0.5, 300 * time.Millisecond
	store := newConflictTestStore(t)
	attempts := 0
	conflict := builtins.BuiltinFunc(func(_ *builtins.Execution, _ []types.Value) types.Result {
		attempts++
		for start := time.Now(); time.Since(start) < work; {
		}
		if attempts <= 3 {
			store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(int64(attempts*10)))
		}
		return types.Ok(types.NewInt(0))
	})
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("conflict", 0, 0, nil, &conflict))
	defer rt.Stop()
	ticks, _ := foregroundTaskLimits(rt.store)
	queued := NewTaskFull(8112, 0, compileTestProgram(t, rt.registry, `before = #0.v; conflict(); #0.v = before + 1; for i in [1..5000] endfor return 1;`), ticks, limit)
	makeTestWizard(queued.Context, store)
	runSQLiteTaskToCompletion(t, rt, queued)
	if attempts != 4 || queued.Result.Flow != types.FlowReturn || readRootV(t, store) != 31 {
		t.Fatalf("attempts=%d v=%d result=%+v", attempts, readRootV(t, store), queued.Result)
	}
	if spent := queued.CPUSpent(); spent <= 0 || spent > time.Duration(limit*float64(time.Second)) {
		t.Fatalf("charged %v for one published attempt of about %v", spent, work)
	}
}

func TestContinuationRetryPreservesErrorWakeMode(t *testing.T) {
	for _, errorAsValue := range []bool{false, true} {
		t.Run(map[bool]string{false: "raised", true: "value"}[errorAsValue], func(t *testing.T) {
			store := newConflictTestStore(t)
			attempts := 0
			conflict := builtins.BuiltinFunc(func(_ *builtins.Execution, _ []types.Value) types.Result {
				attempts++
				if attempts == 1 {
					store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(50))
				}
				return types.Ok(types.NewInt(0))
			})
			s := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("conflict", 0, 0, nil, &conflict))
			defer s.Stop()
			code := `value = suspend(0); before = #0.v; conflict(); #0.v = before + 1; return value;`
			if !errorAsValue {
				code = `try suspend(0); except (E_TYPE) before = #0.v; conflict(); #0.v = before + 1; return E_TYPE; endtry`
			}
			ticks, seconds := foregroundTaskLimits(s.store)
			queued := NewTaskFull(8102, 0, compileTestProgram(t, s.registry, code), ticks, seconds)
			makeTestWizard(queued.Context, store)
			if err := s.runTask(queued); err != nil {
				t.Fatal(err)
			}
			queued.WakeValue = types.NewErr(types.E_TYPE)
			queued.WakeErrorAsValue = errorAsValue
			if err := s.runTask(queued); err != nil {
				t.Fatal(err)
			}
			if attempts != 2 || store.CommitRetries() != 1 || queued.Result.Flow != types.FlowReturn || queued.Result.Val.ErrCode() != types.E_TYPE {
				t.Fatalf("attempts=%d retries=%d result=%+v", attempts, store.CommitRetries(), queued.Result)
			}
		})
	}
}

func TestResumedContinuationsJoinConcurrentBatch(t *testing.T) {
	store := newConflictTestStore(t)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	barrier := builtins.BuiltinFunc(func(_ *builtins.Execution, _ []types.Value) types.Result {
		entered <- struct{}{}
		<-release
		return types.Ok(types.NewInt(0))
	})
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 2, testBuiltinSlot("barrier", 0, 0, nil, &barrier))
	defer s.Stop()
	defer releaseOnce()
	ticks, seconds := foregroundTaskLimits(s.store)
	for _, owner := range []types.ObjID{11, 12} {
		queued := NewTaskFull(int64(owner), owner, compileTestProgram(t, s.registry, `suspend(0); barrier(); return 1;`), ticks, seconds)
		makeTestWizard(queued.Context, store)
		s.taskManager.RegisterTask(queued)
		if err := s.runTask(queued); err != nil {
			t.Fatal(err)
		}
	}
	finished := make(chan struct{})
	go func() { s.ProcessReadyTasks(); close(finished) }()
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("continuations were serialized instead of sharing a batch")
		}
	}
	releaseOnce()
	<-finished
	if store.CommitEscalations() != 0 {
		t.Fatal("ordinary resumed slices took the exclusive commit gate")
	}
}
