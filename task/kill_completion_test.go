package task

import (
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
)

func TestExplicitKillSettlesInactiveTaskOnce(t *testing.T) {
	for _, initial := range []TaskState{TaskQueued, TaskSuspended} {
		t.Run(initial.String(), func(t *testing.T) {
			state := NewState(10, 5, 1000, 2)
			state.Done = make(chan struct{})
			state.SetState(initial)
			before := metrics.TasksKilled.Value()
			if initial == TaskQueued {
				state.Kill()
			} else if !state.KillAtRow(5) {
				t.Fatal("new kill row was ignored")
			}
			select {
			case <-state.Done:
			default:
				t.Error("explicit kill left inactive task Done open")
			}
			start := make(chan struct{})
			var calls sync.WaitGroup
			calls.Go(func() {
				<-start
				state.Kill()
			})
			calls.Go(func() {
				<-start
				state.KillAtRow(6)
			})
			close(start)
			calls.Wait()
			state.CloseDoneIfSettled()
			if got := state.GetState(); got != TaskKilled {
				t.Fatalf("task state = %v, want killed", got)
			}
			if got := metrics.TasksKilled.Value() - before; got != 1 {
				t.Errorf("tasks killed increment = %d, want 1", got)
			}
		})
	}
}

func TestExplicitKillDoesNotReplaceCompletedTask(t *testing.T) {
	for _, row := range []bool{false, true} {
		state := NewState(10, 5, 1000, 2)
		state.SetState(TaskCompleted)
		if row {
			if state.KillAtRow(7) {
				t.Error("published row killed a completed task")
			}
		} else {
			state.Kill()
		}
		if got := state.GetState(); got != TaskCompleted || state.CancellationRequested() {
			t.Errorf("row=%v: state %v or cancellation changed after completion", row, got)
		}
	}
}

func TestExplicitKillWaitsForExecutionAndResultDelivery(t *testing.T) {
	state := NewState(10, 5, 1000, 2)
	state.Done = make(chan struct{})
	if !state.StartExecution() {
		t.Fatal("execution did not start")
	}
	state.Kill()
	state.CloseDoneIfSettled()
	select {
	case <-state.Done:
		t.Fatal("stale settle acknowledged Done during active execution")
	default:
	}

	state.SetOnComplete(func(types.Result) {})
	callback := state.TakeOnCompleteForDelivery()
	if callback == nil {
		t.Fatal("terminal callback was not taken for delivery")
	}
	state.SetExecutionActive(false)
	state.CloseDoneIfSettled()
	select {
	case <-state.Done:
		t.Fatal("stale settle acknowledged Done during result delivery")
	default:
	}
	callback(types.Ok(types.NewInt(1)))
	state.ResultDelivered()
	state.CloseDoneIfSettled()
	select {
	case <-state.Done:
	default:
		t.Fatal("settled kill left Done open")
	}
}
