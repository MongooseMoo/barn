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

func TestCheckpointDeliveredStdin(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		code        types.ErrorCode
	}{
		{"prefix", "a-prefixed input\n", types.E_NACC},
		{"eof", "", types.E_INVARG},
		{"overflow", strings.Repeat("x", 5*1024*1024) + "\n", types.E_INVARG},
		{"resume", "", types.E_NACC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := checkpointTaskOrderStore(t)
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 1)
			r, w := io.Pipe()
			defer r.Close()
			defer w.Close()
			configureTestHost(rt.session, func(h *builtins.Host) { h.ProcessStdin = builtins.NewProcessStdin(r) })
			call, branch := "read_stdin()", "returned"
			if tc.name == "resume" {
				call, branch = "suspend()", "raised"
			}
			start := rt.Eval(3, []string{
				`add_property(#0, "outcome", 0, {#3, "rw"});`,
				"fork f (0)",
				"  try",
				`    #0.outcome = {"returned", ` + call + `};`,
				"  except e (ANY)",
				`    #0.outcome = {"raised", e[1]};`,
				"  endtry",
				"endfork",
				"return f;",
			})
			if start.Result.Flow != types.FlowReturn {
				t.Fatal(start.Result)
			}
			id := start.Result.Val.Int()
			rt.ProcessReadyTasks()
			waiter := rt.GetTask(id)
			if waiter == nil || waiter.GetState() != task.TaskSuspended {
				t.Fatalf("task %d did not suspend", id)
			}
			if tc.name == "resume" {
				waiter.Resume(types.NewErr(tc.code))
			} else if tc.input == "" {
				_ = w.Close()
			} else if _, err := io.WriteString(w, tc.input); err != nil {
				t.Fatal(err)
			}
			for until := time.Now().Add(5 * time.Second); waiter.GetState() != task.TaskQueued; {
				if time.Now().After(until) {
					t.Fatal("delivery did not queue task")
				}
				time.Sleep(time.Millisecond)
			}
			q, s := rt.TaskSnapshots()
			if len(s) != 1 || s[0].ID != id || s[0].WakeValue != types.NewErr(tc.code) {
				t.Fatalf("queued task %d missing pending %v", id, tc.code)
			}
			path := filepath.Join(t.TempDir(), "delivery.db")
			if err := dbformat.WriteCheckpoint(path, store, q, s, nil); err != nil {
				t.Fatal(err)
			}
			db, err := dbformat.LoadDatabaseReadOnly(path + ".new")
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := db.NewStoreFromDatabase()
			if err != nil {
				t.Fatal(err)
			}
			next := newTestRuntimeWithWorkersAndBuiltins(t, loaded, config.DefaultOptions(), 1)
			if err := next.LoadSuspendedTasks(db.SuspendedTasks); err != nil {
				t.Fatal(err)
			}
			for _, world := range []*Runtime{rt, next} {
				now := time.Now().Add(time.Second)
				ready := world.scheduler.Ready(now, world.taskManager.Awake(now))
				if ran := world.runReadyTasks(ready); ran != 1 {
					t.Fatalf("reloaded=%t task %d: ran %d", world == next, id, ran)
				}
				got := world.Eval(3, []string{"return #0.outcome;"}).Result.Val
				if !got.Equal(types.NewList([]types.Value{types.NewStr(branch), types.NewErr(tc.code)})) {
					t.Fatalf("reloaded=%t got %v, want %s %v", world == next, got, branch, tc.code)
				}
			}
		})
	}
}
