package task

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// The row kept for an unstarted fork must always be the one that would be
// built now, whatever has happened to the task since it was kept.
func TestForkRowMatchesFreshRow(t *testing.T) {
	kept := 0
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 5))
		now := time.Unix(1_700_000_000, 0)
		tk := &State{ID: int64(seed) + 1, Kind: TaskForked, IsForked: true, Programmer: 10, StartTime: now,
			VerbName: "tick", VerbLoc: 5, This: 6, ReadingPlayer: types.ObjNothing,
			ForkInfo: &types.ForkInfo{Variables: map[string]types.Value{"a": types.NewStr("a"), "b": types.NewInt(4)}}}
		other := &State{ID: 9000}
		for step := range 60 {
			switch rng.IntN(11) {
			case 0:
				tk.SetQueueSeq(int64(step))
			case 1:
				tk.ResetExecutionBudget(1000, 5, now.Add(time.Duration(step)*time.Second))
			case 2:
				tk.SetReadier(other)
			case 3:
				if tk.ReserveAdmission() {
					tk.ReleaseAdmission()
				}
			case 4:
				tk.SetState(TaskRunning)
				tk.PushFrame(types.ActivationFrame{Verb: "tick", VerbLoc: 5, Programmer: 11, This: 6, LineNumber: step})
			case 5:
				tk.SetState(TaskQueued)
			case 6:
				tk.Suspend(time.Second)
			case 7:
				tk.Resume(types.NewInt(1))
			}
			held := tk.forkRow.Load()
			got, visible := tk.QueuedTaskSnapshot(nil, false, false)
			listed := tk.ListedByQueuedTasks()
			tk.forkRow.Store(nil)
			want, _ := tk.QueuedTaskSnapshot(nil, false, false)
			if !visible || got.Programmer != want.Programmer || !got.StartTime.Equal(want.StartTime) || got.QueueSeq != want.QueueSeq ||
				got.Reading != want.Reading || !got.This.Equal(want.This) || !got.Info.Equal(want.Info) {
				t.Fatalf("seed %d step %d: kept %v, want %v", seed, step, got, want)
			}
			if held != nil {
				kept++
				tk.forkRow.Store(nil)
				if listed != tk.ListedByQueuedTasks() {
					t.Fatalf("seed %d step %d: listed %v with a kept row", seed, step, listed)
				}
			}
			if rng.IntN(2) == 0 {
				tk.QueuedTaskSnapshot(nil, false, false)
			}
		}
	}
	if kept == 0 {
		t.Fatal("no row was ever kept")
	}
	t.Logf("%d kept rows checked", kept)
}

func BenchmarkQueuedForkRows(b *testing.B) {
	const count = 4000
	tasks := make([]*State, count)
	for i := range tasks {
		tasks[i] = &State{ID: int64(i) + 1, Kind: TaskForked, Status: TaskQueued, IsForked: true, Programmer: 10, VerbName: "tick",
			ForkInfo: &types.ForkInfo{Variables: map[string]types.Value{"a": types.NewStr("a"), "b": types.NewInt(4)}}}
	}
	for _, keep := range []bool{false, true} {
		b.Run(map[bool]string{false: "fresh", true: "kept"}[keep], func(b *testing.B) {
			for b.Loop() {
				for _, t := range tasks {
					if !keep {
						t.forkRow.Store(nil)
					}
					if t.ListedByQueuedTasks() {
						t.QueuedTaskSnapshot(nil, false, false)
					}
				}
			}
		})
	}
}
