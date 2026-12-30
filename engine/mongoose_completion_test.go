package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestRealCommandCompletionWaitsForFinalOutputFlush(t *testing.T) {
	queued := NewTask(1, 0, 30000, 3)
	queued.Done = make(chan struct{})
	completion := realCommandCompletion{task: queued, result: make(chan types.Result, 1)}
	completion.result <- types.Ok(types.NewInt(1))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan bool, 1)
	go func() {
		ok, _ := completion.wait(ctx)
		returned <- ok
	}()
	// Even the terminal callback is insufficient: output has not flushed yet.
	select {
	case <-returned:
		t.Fatal("credited a command before the final output flush")
	default:
	}
	queued.CloseDone()
	if !<-returned {
		t.Fatal("completed command was not successful")
	}
}

func TestRealCommandCompletionRejectsLateSynchronousFlush(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	// Both channels are ready at the start of wait after a slow synchronous
	// call. The select can choose either one.
	for range 32 {
		queued := NewTask(1, 0, 30000, 3)
		queued.Done = make(chan struct{})
		completion := realCommandCompletion{task: queued, result: make(chan types.Result, 1)}
		completion.result <- types.Ok(types.NewInt(1))
		queued.CloseDone()
		if ok, failure := completion.wait(ctx); ok || !strings.HasPrefix(failure, "timeout:") || !strings.Contains(failure, "timeline:") {
			t.Fatalf("late flush: ok=%v failure=%s", ok, failure)
		}
	}
}

func TestRealCommandCompletionCannotCreditUnflushedCallback(t *testing.T) {
	queued := NewTask(1, 0, 30000, 3)
	queued.Done = make(chan struct{})
	completion := realCommandCompletion{task: queued, result: make(chan types.Result, 1)}
	queued.SetOnComplete(func(result types.Result) { completion.result <- result })
	deliver := queued.TakeOnCompleteForDelivery()
	queued.SetState(task.TaskCompleted)
	deliver(types.Ok(types.NewInt(1)))
	defer queued.ResultDelivered()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, failure := completion.wait(ctx); ok || !strings.HasPrefix(failure, "unsettled:") {
		t.Fatalf("unflushed callback credited: ok=%v failure=%s", ok, failure)
	}
}

func TestRealCommandSynchronousCompletionClosesAfterFlush(t *testing.T) {
	store := newConflictTestStore(t)
	admissionVerb(t, store, "do_command", "return 1;")
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	var completion realCommandCompletion
	_, err := rt.RunServerVerbTaskWithArgstr(0, "do_command", nil, 0, "", func(id int64) { completion.capture(rt, id) })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-completion.task.Done:
	default:
		t.Fatal("synchronous terminal execution did not acknowledge its flush")
	}
	if ok, failure := completion.wait(context.Background()); !ok {
		t.Fatal(failure)
	}
}

// A suspended slice settles after it releases its execution lease, so another
// worker may already be finishing the task: it has published TaskCompleted but
// not yet delivered the result. That stale settle must not acknowledge Done,
// or a waiter wakes to a terminal task with no result (seen in the Mongoose
// harness as a `look` "killed-before-completion" with state=completed).
func TestStaleSettleCannotAcknowledgeDoneBeforeResultDelivery(t *testing.T) {
	store := newConflictTestStore(t)
	admissionVerb(t, store, "do_command", "return 1;")
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	var running *Task
	closedDuringDelivery := false
	onStart := func(id int64) {
		running = rt.GetTask(id)
		running.Done = make(chan struct{})
		running.SetOnComplete(func(types.Result) {
			rt.settleTaskResult(running, nil) // the stale worker's settle, in the window
			select {
			case <-running.Done:
				closedDuringDelivery = true
			default:
			}
		})
	}
	if _, err := rt.RunServerVerbTaskWithArgstr(0, "do_command", nil, 0, "", onStart); err != nil {
		t.Fatal(err)
	}
	if closedDuringDelivery {
		t.Fatal("Done was acknowledged before the result was delivered")
	}
	select {
	case <-running.Done:
	default:
		t.Fatal("the finishing execution did not acknowledge Done after delivery")
	}
}

func TestRealCommandCompletionRejectsTerminalErrorsAndKills(t *testing.T) {
	for _, killed := range []bool{false, true} {
		queued := NewTask(1, 0, 30000, 3)
		queued.Done = make(chan struct{})
		completion := realCommandCompletion{task: queued, result: make(chan types.Result, 1)}
		if !killed {
			completion.result <- types.Err(types.E_TYPE)
		}
		queued.CloseDone()
		if ok, failure := completion.wait(context.Background()); ok || failure == "" {
			t.Fatalf("killed=%v: ok=%v failure=%q", killed, ok, failure)
		}
	}
}
