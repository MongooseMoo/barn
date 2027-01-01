package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// A task saved by a server with a builtin this one lacks loads, and the call
// raises when it is reached, as in Toast (db_io.cc dbio_read_program). The task
// used to be dropped when queued and to keep the server from starting when
// suspended.
func TestSavedTasksCallingUnknownBuiltinsLoadAndRun(t *testing.T) {
	store := checkpointTaskOrderStore(t)
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	// length() stands for the missing builtin: its name is changed in the file.
	outcome := rt.Eval(3, []string{
		`for name in ({"queued", "suspended", "inside"})`,
		`  add_property(#0, name, 0, {#3, "rw"});`,
		`endfor`,
		`fork (3600)`,
		"  #0.queued = `length({1}) ! ANY => verb[1..0]';",
		`endfork`,
		`fork (0)`,
		`  before = length({1, 2});`,
		`  suspend();`,
		`  try`,
		`    length({1}, @{2});`,
		`  except e (ANY)`,
		`    #0.suspended = {before, e[1..3]};`,
		`  endtry`,
		`endfork`,
		`fork (0)`,
		"  #0.inside = {`length({7, suspend()}) ! ANY => 0'};",
		`endfork`,
		`return 1;`,
	})
	if outcome.Panic != nil || outcome.Result.Flow != types.FlowReturn {
		t.Fatalf("setup eval: %+v", outcome)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		_, suspended := rt.TaskSnapshots()
		if len(suspended) == 2 && suspended[0].State == task.TaskSuspended && suspended[1].State == task.TaskSuspended {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tasks never settled: %d suspended", len(suspended))
		}
		rt.ProcessReadyTasks()
	}

	path := filepath.Join(t.TempDir(), "unknown.db")
	// The second load is of what Barn saves for the tasks it loaded.
	for range 2 {
		queued, suspended := rt.TaskSnapshots()
		if len(queued) != 1 || len(suspended) != 2 {
			t.Fatalf("saving %d queued and %d suspended tasks, want 1 and 2", len(queued), len(suspended))
		}
		if err := dbformat.WriteCheckpoint(path, rt.store, queued, suspended, nil); err != nil {
			t.Fatal(err)
		}
		text, err := os.ReadFile(path + ".new")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(text), "__barn_vm_frame") {
			t.Fatal("a task was saved in Barn's own form")
		}
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(text), "length(", "lengthx(")), 0o600); err != nil {
			t.Fatal(err)
		}
		rt = loadWithTasks(t, path)
	}

	want := `{"", {2, {E_INVARG, "Unknown built-in function", "lengthx"}}, {0}}`
	for deadline := time.Now().Add(5 * time.Second); ; rt.ProcessReadyTasks() {
		got := rt.Eval(3, []string{`return {#0.queued, #0.suspended, #0.inside};`}).Result.Val.String()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the tasks left %s, want %s", got, want)
		}
	}
}

func loadWithTasks(t *testing.T, path string) *Runtime {
	t.Helper()
	database, err := dbformat.LoadDatabaseReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	for _, saved := range database.QueuedTasks {
		saved.StartTime = past.Unix()
	}
	for _, saved := range database.SuspendedTasks {
		saved.Snapshot.StartTime = past
	}
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	t.Cleanup(rt.Stop)
	rt.LoadQueuedTasks(database.QueuedTasks)
	if err := rt.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	return rt
}
