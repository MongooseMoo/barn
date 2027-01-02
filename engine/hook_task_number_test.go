package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// lagTestStore reports runs of 0.1 seconds or more to #0:handle_lagging_task.
func lagTestStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := newConflictTestStore(t)
	for name, value := range map[string]types.Value{"server_options": types.NewObj(0), "task_lag_threshold": types.NewFloat(0.1), "log": types.NewEmptyList()} {
		if ec := store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(value, 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	return store
}

func logOf(t *testing.T, store *dbstore.Store) string {
	t.Helper()
	value, ec := store.DirectTxn().PropertyValue(0, "log")
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	return value.String()
}

// The hooks run as the task whose run they report (execute.cc run_interpreter),
// and the scheduler still sees that run until its slice ends.
func TestErrorHookTakesOverTheFailedTask(t *testing.T) {
	store := lagTestStore(t)
	admissionVerb(t, store, "handle_uncaught_error", `#0.log = {@#0.log, {task_id(), task_local()}}; suspend();`)
	admissionVerb(t, store, "fail", `set_task_local("mine"); raise(E_PERM);`)
	rt := newRuntimeWithWorkerCount(store, config.DefaultOptions(), 2)
	defer rt.Stop()
	var id int64
	result, err := rt.RunServerVerbTaskWithArgstr(0, "fail", nil, 0, "", func(started int64) { id = started })
	if err != nil || result.Error != types.E_PERM {
		t.Fatalf("fail = %+v, %v", result, err)
	}
	if got, want := logOf(t, store), types.NewList([]types.Value{types.NewList([]types.Value{types.NewInt(id), types.NewStr("mine")})}).String(); got != want {
		t.Errorf("hook ran as %s, want %s", got, want)
	}
	if hook := rt.GetTask(id); hook == nil || hook.VerbName != uncaughtErrorHook {
		t.Errorf("task %d = %+v, want the suspended hook", id, hook)
	}
	if row, ok := store.TaskRow(id); !ok || row.Status != dbstore.TaskRowSuspended {
		t.Errorf("row of task %d = %+v, %v, want the suspended hook's", id, row, ok)
	}
	rt.mu.Lock()
	leases := len(rt.lifecycle.ExecutingTasks) + len(rt.leasedTasks)
	rt.mu.Unlock()
	if unfinished := rt.taskManager.Unfinished(); leases != 0 || len(unfinished) != 1 {
		t.Errorf("%d leases and %d unfinished tasks are left, want none and the hook", leases, len(unfinished))
	}
}

// A run is timed with the time it blocks in a builtin.
func TestLagCountsTimeBlockedInBuiltin(t *testing.T) {
	store := lagTestStore(t)
	var block builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
		time.Sleep(150 * time.Millisecond)
		return types.Ok(types.NewInt(0))
	}
	slot := testBuiltinSlot("file_close", 1, 1, []int64{0}, &block)
	slot.Effect, slot.Boundary = builtins.Irreversible, builtins.HoldGate
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 2, slot)
	defer rt.Stop()
	admissionVerb(t, store, "handle_lagging_task", `#0.log = {@#0.log, args[2] >= 0.1};`)
	admissionVerb(t, store, "block", `file_close(1); #0.v = 1;`)
	if result, err := rt.RunServerVerbTaskWithArgstr(0, "block", nil, 0, "", nil); err != nil || result.Flow == types.FlowException {
		t.Fatalf("block = %+v, %v", result, err)
	}
	if got := logOf(t, store); got != "{1}" {
		t.Errorf("lag reports = %s, want one with the blocked time", got)
	}
}

// Toast names the activation of an eval() "Input to EVAL", in a fork of it too.
func TestLagReportNamesEvalFork(t *testing.T) {
	store := lagTestStore(t)
	var block builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
		time.Sleep(150 * time.Millisecond)
		return types.Ok(types.NewInt(0))
	}
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 2, testBuiltinSlot("block", 0, 0, nil, &block))
	defer rt.Stop()
	admissionVerb(t, store, "handle_lagging_task", `#0.log = {@#0.log, args[1][2]};`)
	admissionVerb(t, store, "start", `eval("fork (0) block(); endfork");`)
	if result, err := rt.RunServerVerbTaskWithArgstr(0, "start", nil, 0, "", nil); err != nil || result.Flow == types.FlowException {
		t.Fatalf("start = %+v, %v", result, err)
	}
	rt.ProcessReadyBatch()
	if got := logOf(t, store); got != `{"Input to EVAL"}` {
		t.Errorf("lag reports name %s", got)
	}
}
