package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/task"
)

// Every turn that became ready ends in one start or one cancellation, however
// often its grant came back, and every slice that started ends.
func TestTurnLedgerReconcilesAtDrain(t *testing.T) {
	rt := newRuntimeWithWorkerCount(newConflictTestStore(t), config.Options{AdmissionLimit: 2, AdmissionPrincipalLimit: 1}, 2)
	defer rt.Stop()
	rt.TrackTurns()
	held, err := rt.enterInput(0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Finish()
	const tasks, killed = 24, 8
	program := compileTestProgram(t, rt.registry, "suspend(0); return 1;")
	var ids []int64
	for range tasks {
		ids = append(ids, rt.CreateBackgroundTask(0, program, 0))
	}
	rt.DispatchReady()
	waitAdmission(t, rt, backgroundWaiters)
	// Some are waiting for a permit, the rest in the backlog. Kill both sorts.
	for n := range killed {
		rt.GetTask(ids[n*tasks/killed]).Kill()
	}
	_, stop := driveReadyTasks(rt)
	defer stop()
	held.Finish()
	deadline := time.Now().Add(10 * time.Second)
	for _, id := range ids {
		for {
			tk := rt.GetTask(id)
			if tk == nil || tk.GetState() == task.TaskCompleted || tk.GetState() == task.TaskKilled {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("task %d did not finish: %v", id, tk.GetState())
			}
			time.Sleep(time.Millisecond)
		}
	}
	var sum TurnStats
	var ended int64
	for {
		var kinds map[TurnKind]TurnStats
		kinds, ended = rt.Turns()
		sum = TurnStats{}
		for _, k := range kinds {
			sum.Ready += k.Ready
			sum.Asked += k.Asked
			sum.Started += k.Started
			sum.Returned += k.Returned
			sum.Canceled += k.Canceled
			sum.Open += k.Open
			sum.MaxBypass = max(sum.MaxBypass, k.MaxBypass)
		}
		if ended == sum.Started || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	t.Logf("%+v ended=%d", sum, ended)
	if background, command := rt.TurnWaits(); background.Count != sum.Started || command.Count != 0 ||
		background.AtMost(0.999) > background.Max || background.AtMost(0.5) > background.AtMost(0.999) {
		t.Errorf("waits of %d started turns: %+v and %+v", sum.Started, background, command)
	}
	if sum.Open != 0 || sum.Ready != sum.Started+sum.Canceled || sum.Canceled != killed || sum.Returned != 0 {
		t.Errorf("turns do not reconcile: %+v", sum)
	}
	if sum.Started < tasks-killed || ended != sum.Started {
		t.Errorf("started %d slices, %d ended", sum.Started, ended)
	}
}
