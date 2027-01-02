package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestBackgroundQueueUsageDuringAdmission(t *testing.T) {
	// Hold a reserved continuation before the worker begins the next
	// slice. Another scheduler scan must not treat its queue as idle.
	release := make(chan struct{})
	s := newScheduler(1, func(*Task) bool { return false }, func(f *Task) error {
		<-release
		f.ReleaseAdmission()
		return nil
	})
	t.Cleanup(s.Stop)
	defer close(release)
	now := time.Now()
	f := testTask(1, now)
	f.Kind, f.Programmer = task.TaskSuspendedTask, 7
	s.beginBackgroundQueueSlice(7)
	s.finishBackgroundQueueSlice(7, 2, f)
	s.Enqueue(f)
	dispatch := func() int {
		return s.Dispatch(now, nil, (*Task).ReserveAdmission, func(schedulerResult) {})
	}
	if dispatch() != 1 || dispatch() != 0 {
		t.Fatal("expected a single reserved continuation")
	}
	if got, active := s.backgroundQueuePosition(7); !active || got != 2 {
		t.Fatalf("reserved queue usage = %d, active = %t", got, active)
	}
}

func TestBackgroundQueueUsageTracksReadyOwnersAndCompletedSlices(t *testing.T) {
	s := newScheduler(1, func(*Task) bool { return false }, func(*Task) error { return nil })
	t.Cleanup(s.Stop)
	now := time.Unix(123, 0)
	fork := func(id int64, owner types.ObjID, at time.Time) *Task {
		f := testTask(id, at)
		f.Kind = task.TaskForked
		f.Programmer = owner
		s.Enqueue(f)
		return f
	}
	requireUsage := func(owner types.ObjID, usage int64, present bool) {
		t.Helper()
		if got, active := s.backgroundQueuePosition(owner); got != usage || active != present {
			t.Fatalf("queue #%d usage = %d, active = %t; want %d, %t", owner, got, active, usage, present)
		}
	}
	fork(1, 7, now)
	second := fork(2, 7, now)
	fork(3, 8, now.Add(time.Second))
	s.ReadyBatch(now, nil)
	requireUsage(7, 0, true)
	requireUsage(8, 0, false)
	s.beginBackgroundQueueSlice(7)
	s.finishBackgroundQueueSlice(7, 3, nil)
	requireUsage(7, 3, true)
	s.ReadyBatch(now.Add(time.Second), nil)
	requireUsage(8, 3, true)
	s.beginBackgroundQueueSlice(7)
	s.finishBackgroundQueueSlice(7, 2, nil)
	requireUsage(7, 0, false)
	second.SetState(task.TaskCompleted)
	s.ReadyBatch(now.Add(time.Second), nil)
	s.beginBackgroundQueueSlice(8)
	s.finishBackgroundQueueSlice(8, 1, nil)
	requireUsage(8, 0, false)

	// A queue keeps its usage while a task of it is due: the one that just ran
	// and yielded, or one it forked.
	now = time.Now()
	s.beginBackgroundQueueSlice(9)
	yielded := testTask(4, now)
	yielded.Kind, yielded.Programmer = task.TaskForked, 9
	s.finishBackgroundQueueSlice(9, 2, yielded)
	requireUsage(9, 2, true)
	s.beginBackgroundQueueSlice(9)
	fork(5, 9, now)
	s.finishBackgroundQueueSlice(9, 1, nil)
	requireUsage(9, 3, true)
	// One that moves to another programmer's queue takes the usage along.
	s.ReadyBatch(now, nil)
	s.beginBackgroundQueueSlice(9)
	yielded.Programmer = 11
	s.finishBackgroundQueueSlice(9, 1, yielded)
	requireUsage(9, 0, false)
	requireUsage(11, 4, true)
	s.beginBackgroundQueueSlice(10)
	fork(6, 10, now.Add(time.Hour))
	s.finishBackgroundQueueSlice(10, 1, nil)
	requireUsage(10, 0, false)
}
