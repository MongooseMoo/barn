package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
)

func TestTransportBackpressureAppearsInQueueObservation(t *testing.T) {
	conn := NewConnection(1, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for range maxPendingTransportInputs {
		if !conn.inputBuffer.acquire(ctx, conn.ctx, 1) {
			t.Fatal("could not fill transport budget")
		}
	}
	done := make(chan bool, 1)
	go func() { done <- conn.inputBuffer.acquire(ctx, conn.ctx, 1) }()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !conn.InputSuspended() {
		select {
		case <-ctx.Done():
			t.Fatal("transport backpressure did not become visible")
		case <-ticker.C:
		}
	}
	conn.inputBuffer.release(1)
	if !<-done {
		t.Fatal("reader did not acquire released capacity")
	}
	if conn.InputSuspended() {
		t.Fatal("transport queue still reports suspension after capacity was released")
	}
}

func TestQueueInputUsageFollowsActiveLane(t *testing.T) {
	store := dbstore.NewStore()
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	p := NewInputProcessor(store, rt)
	t.Cleanup(p.Stop)

	const connectionID = 32
	first, second := make(chan struct{}), make(chan struct{})
	releaseFirst, releaseSecond := make(chan struct{}), make(chan struct{})
	finishFirst := sync.OnceFunc(func() { close(releaseFirst) })
	finishSecond := sync.OnceFunc(func() { close(releaseSecond) })
	t.Cleanup(finishFirst)
	t.Cleanup(finishSecond)
	enqueue := func(started, release chan struct{}) {
		p.EnqueueInput(command.InputEvent{
			ConnID: connectionID, Player: 7, UserHook: "unused",
			OnProcessed: func() {
				close(started)
				<-release
			},
		})
	}
	wait := func(started chan struct{}) {
		t.Helper()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("input worker did not begin the event")
		}
	}

	enqueue(first, releaseFirst)
	p.routePendingInputs()
	wait(first)
	if _, usage := p.QueueInputInfo(7, connectionID); usage != 0 {
		t.Errorf("usage before any completed work = %d, want 0", usage)
	}
	enqueue(second, releaseSecond)
	time.Sleep(time.Second)
	finishFirst()
	wait(second)
	if _, usage := p.QueueInputInfo(7, connectionID); usage < 1 {
		t.Errorf("active lane usage after one second of work = %d, want at least 1", usage)
	}
	finishSecond()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(5 * time.Second)
	for {
		if _, usage := p.QueueInputInfo(7, connectionID); usage == -1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("finished input lane did not report idle usage")
		case <-ticker.C:
		}
	}
}
