package engine

import (
	"container/heap"
	"time"
)

// parkedIndex separates unfinished tasks asleep until a later time, or until
// an explicit event, from the ones a scheduling scan has to look at. A world
// keeps thousands of sleeping tasks, and every dispatch and wake computation
// used to copy and visit all of them. TaskManager.unfinishedMu guards it.
//
// A task is in exactly one place: awake, timers, or neither when its wait has
// no deadline. A timer that comes due moves to awake and stays there until the
// task's state changes.
type parkedIndex struct {
	awake  map[int64]*Task
	timers parkedTimers
}

// parkedMark is a task's place in the timer heap, guarded like the index.
type parkedMark struct {
	position int // one more than the heap index, zero when absent
	wake     time.Time
}

type parkedTimers []*Task

func (h parkedTimers) Len() int           { return len(h) }
func (h parkedTimers) Less(i, j int) bool { return h[i].parkedMark.wake.Before(h[j].parkedMark.wake) }
func (h parkedTimers) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].parkedMark.position, h[j].parkedMark.position = i+1, j+1
}
func (h *parkedTimers) Push(x any) {
	t := x.(*Task)
	*h = append(*h, t)
	t.parkedMark.position = len(*h)
}
func (h *parkedTimers) Pop() any {
	last := len(*h) - 1
	t := (*h)[last]
	(*h)[last] = nil
	*h = (*h)[:last]
	t.parkedMark = parkedMark{}
	return t
}

func (p *parkedIndex) remove(t *Task) {
	if p.awake[t.ID] == t {
		delete(p.awake, t.ID)
	}
	if t.parkedMark.position != 0 {
		heap.Remove(&p.timers, t.parkedMark.position-1)
	}
}

// place files t by its published wait. A zero wake is a wait with no deadline.
func (p *parkedIndex) place(t *Task, wake time.Time, parked bool) {
	p.remove(t)
	switch {
	case !parked:
		p.awake[t.ID] = t
	case !wake.IsZero():
		t.parkedMark.wake = wake
		heap.Push(&p.timers, t)
	}
}

// TaskParked files t under its new wait, or among the awake tasks. State.Mu is
// held, and the scheduler is notified only after this returns, so a scan that
// follows the notification sees the change.
func (t *Task) TaskParked(wake time.Time, parked bool) {
	m := t.catalog
	if m == nil {
		return
	}
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	if m.unfinished[t.ID] == t {
		m.parked.place(t, wake, parked)
	}
}

// Awake returns the unfinished tasks a scheduling scan at now has to consider.
// It leaves out exactly the tasks such a scan would skip because ParkedWake
// reports a wait that is not over.
func (m *TaskManager) Awake(now time.Time) []*Task {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	for len(m.parked.timers) != 0 && !m.parked.timers[0].parkedMark.wake.After(now) {
		t := heap.Pop(&m.parked.timers).(*Task)
		m.parked.awake[t.ID] = t
	}
	tasks := make([]*Task, 0, len(m.parked.awake))
	for _, t := range m.parked.awake {
		tasks = append(tasks, t)
	}
	return tasks
}

// NextParkedWake is the earliest deadline among the tasks Awake leaves out, or
// zero when none has one.
func (m *TaskManager) NextParkedWake() time.Time {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	if len(m.parked.timers) == 0 {
		return time.Time{}
	}
	return m.parked.timers[0].parkedMark.wake
}
