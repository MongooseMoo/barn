package engine

import (
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestCheckpointPendingStdin(t *testing.T) {
	for _, n := range []int{1, 3} {
		store := checkpointTaskOrderStore(t)
		rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 1)
		r, w := io.Pipe()
		t.Cleanup(func() { _ = w.Close(); _ = r.Close() })
		configureTestHost(rt.session, func(h *builtins.Host) { h.ProcessStdin = builtins.NewProcessStdin(r) })
		var ids []int64
		for range n {
			ids = append(ids, rt.CreateBackgroundTask(3, compileTestProgram(t, rt.registry,
				"try return read_stdin(); except e (ANY) return e[1]; endtry"), 0))
		}
		rt.ProcessReadyTasks()
		q, s := rt.TaskSnapshots()
		if len(s) != n || len(q) != 0 {
			t.Fatalf("before save: %d waiting, %d queued", len(s), len(q))
		}
		for _, id := range ids {
			if waiter := rt.GetTask(id); waiter.GetState() != task.TaskSuspended || !waiter.RetryStateSnapshot().WakeErrorAsValue {
				t.Fatalf("task %d did not block in read_stdin", id)
			}
		}
		path := filepath.Join(t.TempDir(), "stdin.db")
		if err := dbformat.WriteCheckpoint(path, store, q, s, nil); err != nil {
			t.Fatal(err)
		}
		db, err := dbformat.LoadDatabaseReadOnly(path + ".new")
		if err != nil {
			t.Fatal(err)
		}
		reloaded, err := db.NewStoreFromDatabase()
		if err != nil {
			t.Fatal(err)
		}
		next := newTestRuntimeWithWorkersAndBuiltins(t, reloaded, config.DefaultOptions(), 1)
		configureTestHost(next.session, func(h *builtins.Host) {
			h.ProcessStdin = builtins.NewProcessStdin(strings.NewReader("once\n"))
		})
		if err := next.LoadSuspendedTasks(db.SuspendedTasks); err != nil {
			t.Fatal(err)
		}
		var waiters []*Task
		for _, id := range ids {
			waiters = append(waiters, next.GetTask(id))
		}
		if ran := next.ProcessReadyTasks(); ran != n {
			t.Fatalf("woke %d of %d interrupted stdin tasks", ran, n)
		}
		for _, waiter := range waiters {
			if waiter.Result.Flow != types.FlowReturn || waiter.Result.Val != types.NewErr(types.E_INTRPT) {
				t.Fatalf("task %d after restart: %+v", waiter.ID, waiter.Result)
			}
		}
		for _, want := range []types.Value{types.NewStr("onceX"), types.NewErr(types.E_INVARG)} {
			id := next.CreateBackgroundTask(3, compileTestProgram(t, next.registry, "return read_stdin();"), 0)
			fresh := next.GetTask(id)
			for until := time.Now().Add(5 * time.Second); fresh.GetState() != task.TaskCompleted; {
				if time.Now().After(until) {
					t.Fatalf("fresh reader state %v", fresh.GetState())
				}
				next.ProcessReadyTasks()
			}
			if !fresh.Result.Val.Equal(want) {
				t.Fatalf("fresh read: got %v want %v", fresh.Result.Val, want)
			}
		}
	}
}
