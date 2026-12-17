package engine

import (
	"testing"
	"time"
)

func TestSchedulerWaitingReusePreservesRequeueOrder(t *testing.T) {
	s := newScheduler(1, func(*Task) bool { return true }, func(*Task) error { return nil })
	t.Cleanup(s.Stop)
	now := time.Now()
	first, second := testTask(1, now), testTask(2, now)
	s.Enqueue(first)
	s.Enqueue(second)
	s.RequeueYield(first, now)
	ready := s.Ready(now, nil)
	if len(ready) != 2 || ready[0] != second || ready[1] != first {
		t.Fatalf("ready = %v; want task 2 then requeued task 1", ready)
	}
	if first.waiting.Load() != nil || second.waiting.Load() != nil {
		t.Fatal("heap retained ownership after dequeuing both tasks")
	}
}

func TestSchedulerWaitingCancellationUsesCurrentOwner(t *testing.T) {
	old := newScheduler(1, func(*Task) bool { return true }, func(*Task) error { return nil })
	current := newScheduler(1, func(*Task) bool { return true }, func(*Task) error { return nil })
	t.Cleanup(old.Stop)
	t.Cleanup(current.Stop)
	now := time.Now()
	later := now.Add(time.Hour)
	target, sibling := testTask(1, later), testTask(2, later)
	old.Enqueue(target)
	received(old)
	target.dropWaiting()
	current.Enqueue(target)
	current.Enqueue(sibling)
	received(current)
	old.removeWaiting(target)
	if !current.inWaitingLocked(target) || old.waiting.Len() != 0 {
		t.Fatal("stale owner changed the target's current heap membership")
	}
	target.Kill()
	current.Enqueue(target)
	received(current)
	if target.waiting.Load() != nil || current.waiting.Len() != 1 {
		t.Fatal("canceled task remained in the heap or was reinserted")
	}
	if ready := current.Ready(later, nil); len(ready) != 1 || ready[0] != sibling {
		t.Fatalf("ready = %v; want only untouched sibling", ready)
	}
}

// A commit that kills a task holds a permit, so it must not wait for a scan.
func TestKillDuringAScanLeavesTheHeapWithoutWaiting(t *testing.T) {
	s := newScheduler(1, func(*Task) bool { return true }, func(*Task) error { return nil })
	t.Cleanup(s.Stop)
	now := time.Now()
	later := now.Add(time.Hour)
	target, sibling := testTask(1, later), testTask(2, later)
	s.Enqueue(target)
	s.Enqueue(sibling)
	received(s)
	s.mu.Lock()
	killed := make(chan struct{})
	go func() {
		target.Kill()
		close(killed)
	}()
	select {
	case <-killed:
	case <-time.After(5 * time.Second):
		t.Error("killing a task waited for the scan")
	}
	s.mu.Unlock()
	<-killed
	received(s)
	if target.waiting.Load() != nil || s.waiting.Len() != 1 || s.waiting.Peek() != sibling {
		t.Fatalf("%d tasks wait, want only the sibling", s.waiting.Len())
	}
}

func BenchmarkSchedulerWaitingStorage(b *testing.B) {
	b.Run("requeue", func(b *testing.B) {
		s := newScheduler(1, func(*Task) bool { return true }, func(*Task) error { return nil })
		b.Cleanup(s.Stop)
		now := time.Now()
		t := testTask(1, now)
		s.RequeueYield(t, now)
		b.ReportAllocs()
		for b.Loop() {
			s.RequeueYield(t, now)
		}
	})
	b.Run("scan", func(b *testing.B) {
		s := newScheduler(1, func(*Task) bool { return true }, func(*Task) error { return nil })
		b.Cleanup(s.Stop)
		now := time.Now()
		const entries = 1024
		for i := range entries {
			s.Enqueue(testTask(int64(i+1), now))
		}
		b.ReportAllocs()
		for b.Loop() {
			var visited int
			s.mu.Lock()
			s.eachWaitingLocked(func(time.Time) bool { return false }, func(*Task) { visited++ })
			s.mu.Unlock()
			if visited != entries {
				b.Fatalf("visited %d heap entries, want %d", visited, entries)
			}
		}
	})
}
