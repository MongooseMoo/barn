package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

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
