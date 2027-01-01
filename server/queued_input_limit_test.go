package server

import (
	"context"
	"testing"
	"time"
)

// Toast suspends a connection's input once more than 65536 bytes of lines are
// queued, held ones included, and resumes it below 32768 (tasks.cc).
func TestQueuedInputLimitCountsHeldLines(t *testing.T) {
	conn := NewConnection(1, nil)
	buffer := conn.inputBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const size = 8192
	for range 8 {
		if !buffer.acquire(ctx, conn.ctx, size) {
			t.Fatal("a line within the limit was refused")
		}
		buffer.release(size) // hold-input keeps the line
	}
	if conn.InputSuspended() {
		t.Fatal("suspended at the limit")
	}
	removeForced := buffer.enqueued(1)
	if !conn.InputSuspended() {
		t.Fatal("not suspended above the limit")
	}
	admitted := make(chan bool, 1)
	go func() { admitted <- buffer.acquire(ctx, conn.ctx, 1) }()
	removeForced()
	for range 4 {
		buffer.dequeued(size)
	}
	select {
	case <-admitted:
		t.Fatal("resumed at half the limit")
	case <-time.After(20 * time.Millisecond):
	}
	buffer.dequeued(1)
	if !<-admitted || conn.InputSuspended() {
		t.Fatal("did not resume below half the limit")
	}
}
