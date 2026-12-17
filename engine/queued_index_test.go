package engine

import (
	"maps"
	"math/rand/v2"
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// queuedByScan counts a programmer's background tasks the way the quota is
// defined: by looking at every unfinished task.
func queuedByScan(m *TaskManager, txn *dbstore.StoreTxn, programmer types.ObjID) int {
	n := 0
	for _, t := range m.Unfinished() {
		if owner, queued := t.BackgroundQueueOwner(); !queued || owner != programmer {
			continue
		}
		if row, staged := txn.StagedTaskRow(t.ID); staged && !row.Live() {
			continue
		}
		n++
	}
	return n
}

func visibleTo(tasks []*task.State, programmer types.ObjID) map[int64]bool {
	ids := make(map[int64]bool)
	for _, t := range tasks {
		if _, visible := t.QueuedTaskSnapshot(&programmer, false, true); visible {
			ids[t.ID] = true
		}
	}
	return ids
}

func TestQueueLimitCountMatchesFullScan(t *testing.T) {
	full, checked := 0, 0
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 9))
		m := NewTaskManager()
		store := newConflictTestStore(t)
		txn := store.BeginSnapshot(0)
		var tasks []*Task
		for step := range 300 {
			var tk *Task
			if len(tasks) > 0 {
				tk = tasks[rng.IntN(len(tasks))]
			}
			switch op := rng.IntN(10); {
			case op < 4 || tk == nil:
				programmer := types.ObjID(10 + rng.IntN(3))
				tk = NewTask(int64(len(tasks)+1), programmer, 1000, 1)
				tk.Programmer = programmer
				if rng.IntN(4) != 0 {
					tk.Kind, tk.IsForked = task.TaskForked, true
					tk.PushFrame(types.ActivationFrame{Programmer: programmer, Verb: "v"})
				}
				tasks = append(tasks, tk)
				m.RegisterTask(tk)
			case op == 4:
				tk.SetState(task.TaskRunning)
			case op == 5:
				if tk.GetState() == task.TaskRunning {
					tk.Suspend(time.Hour)
				}
			case op == 6:
				tk.Resume(types.NewInt(0))
			case op == 7:
				tk.SetState(task.TaskCompleted)
			case op == 8:
				tk.Kill()
			case op == 9:
				txn.StageTaskRow(tk.ID, dbstore.TaskRow{Status: dbstore.TaskRowKilled})
			}
			listed := len(m.GetQueuedTasks(nil))
			want := 0
			for _, t := range m.Unfinished() {
				if t.ListedByQueuedTasks() {
					want++
				}
			}
			if listed != want {
				t.Fatalf("seed %d step %d: %d tasks listed, want %d", seed, step, listed, want)
			}
			for programmer := types.ObjID(10); programmer < 13; programmer++ {
				if got, want := visibleTo(m.GetQueuedTasks(&programmer), programmer), visibleTo(m.GetQueuedTasks(nil), programmer); !maps.Equal(got, want) {
					t.Fatalf("seed %d step %d: #%d sees %v, want %v", seed, step, programmer, got, want)
				}
				n := queuedByScan(m, txn, programmer)
				for _, limit := range []int{1, n - 1, n, n + 1, n + 40} {
					if limit < 1 {
						continue
					}
					checked++
					if got := m.backgroundQueueFull(txn, programmer, limit); got != (n >= limit) {
						t.Fatalf("seed %d step %d: #%d has %d queued, limit %d, full = %v", seed, step, programmer, n, limit, got)
					} else if got {
						full++
					}
				}
			}
		}
		for _, tk := range tasks {
			m.RemoveTask(tk.ID)
		}
		if len(m.queued.forks) != 0 || len(m.queued.rest) != 0 {
			t.Fatalf("seed %d: %d programmers and %d tasks left in an empty catalog", seed, len(m.queued.forks), len(m.queued.rest))
		}
	}
	t.Logf("%d checks, %d found the queue full", checked, full)
}
