package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestReadOnlyTaskFinishAfterConcurrentWriter(t *testing.T) {
	for _, tc := range []struct {
		name, expression, want string
		retries                uint64
	}{
		{"unobserved", "1", "0", 0},
		{"queued_tasks", "queued_tasks(0, 1)", "1", 1},
		{"queue_info", `queue_info(#5)["num_bg_tasks"]`, "1", 1},
		// A running fork has not suspended, so Toast's find_suspended_task does
		// not find it; the call still reads its row.
		{"task_stack", "`task_stack(6411) ! E_INVARG => 1'", "1", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBoundaryTestStore(t)
			var rt *Runtime
			var writer *Task
			rt = newTestRuntimeWithWorkersAndBuiltins(t, s, config.Options{}, 2, runOtherOnce(t, &rt, &writer))
			defer rt.Stop()
			reader := registerRowTask(t, rt, 6411, 5, "v = #0.read_value; run_other(); return v;")
			reader.Kind = task.TaskForked // A running fork is visible to queued_tasks().
			writer = newRowTask(t, rt, 6412, 0, "v = "+tc.expression+"; #0.read_value = 1; return v;")
			if err := rt.runTask(reader); err != nil {
				t.Fatal(err)
			}
			if got := resultString(writer); got != "1" {
				t.Fatalf("writer result = %s, want 1", got)
			}
			if got := resultString(reader); got != tc.want || s.CommitRetries() != tc.retries {
				t.Fatalf("reader result = %s, retries = %d, want %s and %d", got, s.CommitRetries(), tc.want, tc.retries)
			}
		})
	}
}

func TestReadOnlyTaskFinishKeepsReplacementRow(t *testing.T) {
	s := newBoundaryTestStore(t)
	rt := newTestRuntimeWithWorkersAndBuiltins(t, s, config.Options{}, 1)
	defer rt.Stop()
	tk := registerRowTask(t, rt, 6408, 5, "return 7;")
	var replacement uint64
	s.SetTaskRowObserver(func(rows []dbstore.PublishedTaskRow) {
		for _, row := range rows {
			if row.ID == tk.ID && row.Status == dbstore.TaskRowFinished {
				// Reuse the ID between the commit and physical settlement.
				replacement = s.PutTaskRow(tk.ID, dbstore.TaskRow{Status: dbstore.TaskRowRunning})
			}
		}
	})
	before, _ := s.SharedGateWait()
	if err := rt.runTask(tk); err != nil {
		t.Fatal(err)
	}
	if got := resultString(tk); got != "7" {
		t.Fatalf("result = %s", got)
	}
	if after, _ := s.SharedGateWait(); after != before {
		t.Fatalf("read-only finish took %d shared grants", after-before)
	}
	if row, ok := s.TaskRow(tk.ID); !ok || replacement == 0 || row.Version != replacement {
		t.Fatalf("settlement lost replacement version %d, got %v", replacement, row)
	}
}

func TestReadOnlyTaskFinishDiscardsEffectsAfterKill(t *testing.T) {
	s := newBoundaryTestStore(t)
	var rt *Runtime
	var killer *Task
	var queued, published bool
	var queue builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		queued = true
		ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{
			Kind: task.PendingEffectAsyncStart, Start: func() { published = true },
		})
		return types.Ok(types.NewInt(0))
	}
	rt = newTestRuntimeWithWorkersAndBuiltins(t, s, config.Options{}, 2,
		testBuiltinSlot("queue_effect", 0, 0, []int64{}, &queue), runOtherOnce(t, &rt, &killer))
	defer rt.Stop()
	victim := registerRowTask(t, rt, 6409, 5, "queue_effect(); run_other(); return 1;")
	killer = newRowTask(t, rt, 6410, 5, "return kill_task(6409);")
	if err := rt.runTask(victim); err != nil {
		t.Fatal(err)
	}
	if !queued || published || victim.GetState() != task.TaskKilled || len(victim.ContextValue().PendingEffects) != 0 {
		t.Fatalf("effect queued = %v, published = %v, task state = %v", queued, published, victim.GetState())
	}
	if _, ok := s.TaskRow(victim.ID); ok {
		t.Fatal("killed task retained its row")
	}
}
