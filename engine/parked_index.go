package engine

import (
	"container/heap"
	"time"

	"github.com/MongooseMoo/barn/task"
)

// parkedIndex separates unfinished tasks asleep until a later time, or until
// an explicit event, from the ones a scheduling scan has to look at. A world
// keeps thousands of sleeping tasks, and every dispatch and wake computation
// used to copy and visit all of them. TaskManager.unfinishedMu guards it.
//
// A task is in exactly one place: awake, timers, filed, or none of them when
// its wait has no deadline. A timer that comes due moves to awake and stays
// there until the task's state changes.
//
// A filed task was found ready and waits in the scheduler's backlog. Nothing
// about it can change without a TaskChanged on it or on the task that readied
// it, and that returns it to awake for another look.
type parkedIndex struct {
	awake  map[int64]*Task
	timers parkedTimers
	// filedBy lists the filed tasks each readier readied. Their readiness and
	// rank follow the readier's lease and state.
	filedBy map[*task.State]map[*Task]struct{}
	// returned are tasks that were filed and changed since the last
	// TakeReturned. It includes finished ones, which are not awake.
	returned []*Task
}

// filedMark is guarded like the index.
type filedMark struct {
	filed   bool
	readier *task.State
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
	if p.awake[t.leaseKey()] == t {
		delete(p.awake, t.leaseKey())
	}
	if t.parkedMark.position != 0 {
		heap.Remove(&p.timers, t.parkedMark.position-1)
	}
	p.unfile(t)
}

// unfile hands a filed task back to the scheduler, without making it awake.
func (p *parkedIndex) unfile(t *Task) bool {
	if !t.filedMark.filed {
		return false
	}
	t.filedMark.filed = false
	if readier := t.filedMark.readier; readier != nil {
		t.filedMark.readier = nil
		siblings := p.filedBy[readier]
		delete(siblings, t)
		if len(siblings) == 0 {
			delete(p.filedBy, readier)
		}
	}
	p.returned = append(p.returned, t)
	return true
}

// TaskChanged returns t, and every filed task it readied, for another look.
// State.Mu is held.
func (t *Task) TaskChanged() {
	m := t.catalog
	if m == nil {
		return
	}
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	if m.unfinished[t.leaseKey()] == t {
		m.queued.place(t)
		if _, parked := t.ParkedWake(); !parked && t.parkedMark.position != 0 {
			m.placeLocked(t) // a delayed fork that is no longer one
		}
	}
	if m.parked.unfile(t) && m.unfinished[t.leaseKey()] == t {
		m.parked.awake[t.leaseKey()] = t
	}
	for child := range m.parked.filedBy[&t.State] {
		m.parked.unfile(child)
		if m.unfinished[child.leaseKey()] == child {
			m.parked.awake[child.leaseKey()] = child
		}
	}
}

// File takes an awake task out of scheduling scans until it changes. The
// caller read changes before it found t ready and readied by readier. File
// reports false, leaving t awake, when either task has changed since.
func (m *TaskManager) File(t *Task, changes uint64, readier *task.State, readierChanges uint64) bool {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	if t.filedMark.filed || m.parked.awake[t.leaseKey()] != t || t.Changes() != changes ||
		readier != nil && readier.Changes() != readierChanges {
		return false
	}
	delete(m.parked.awake, t.leaseKey())
	t.filedMark.filed = true
	if readier != nil {
		t.filedMark.readier = readier
		siblings := m.parked.filedBy[readier]
		if siblings == nil {
			siblings = make(map[*Task]struct{})
			if m.parked.filedBy == nil {
				m.parked.filedBy = make(map[*task.State]map[*Task]struct{})
			}
			m.parked.filedBy[readier] = siblings
		}
		siblings[t] = struct{}{}
	}
	return true
}

// Changed returns the awake tasks together with the tasks whose filing ended
// since the last call. The scheduler drops the latter from its backlog before
// it scans the former. One lock interval covers both, so a task is never awake
// here while the scheduler still believes it is filed.
func (m *TaskManager) Changed(now time.Time) (awake, returned []*Task) {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	returned = m.parked.returned
	m.parked.returned = nil
	return m.awakeLocked(now), returned
}

// Unfile makes a filed task awake again. The scheduler has already dropped it.
func (m *TaskManager) Unfile(t *Task) {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	if m.parked.unfile(t) && m.unfinished[t.leaseKey()] == t {
		m.parked.awake[t.leaseKey()] = t
	}
}

func (m *TaskManager) unfinishedTask(state *task.State) *Task {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	if t := m.unfinished[state.ID]; t != nil && &t.State == state {
		return t
	}
	return nil
}

// HoldsFiled reports whether a filed task was readied by readier.
func (m *TaskManager) HoldsFiled(readier *task.State) bool {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	return len(m.parked.filedBy[readier]) != 0
}

// placeLocked files an unfinished task by its wait: the one it published, or
// the delay of a fork that has not started. State.Mu is held.
func (m *TaskManager) placeLocked(t *Task) {
	wake, parked := t.ParkedWake()
	if !parked && t.WaitingForkLocked() && t.StartTime.After(time.Now()) {
		wake, parked = t.StartTime, true
	}
	m.parked.place(t, wake, parked)
}

// place files t by its published wait. A zero wake is a wait with no deadline.
func (p *parkedIndex) place(t *Task, wake time.Time, parked bool) {
	p.remove(t)
	switch {
	case !parked:
		p.awake[t.leaseKey()] = t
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
	if m.unfinished[t.leaseKey()] == t {
		m.parked.place(t, wake, parked)
	}
}

// Awake returns the unfinished tasks a scheduling scan at now has to consider.
// It leaves out exactly the tasks such a scan would skip because ParkedWake
// reports a wait that is not over, or because they are forks not yet due.
func (m *TaskManager) Awake(now time.Time) []*Task {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	return m.awakeLocked(now)
}

func (m *TaskManager) awakeLocked(now time.Time) []*Task {
	for len(m.parked.timers) != 0 && !m.parked.timers[0].parkedMark.wake.After(now) {
		t := heap.Pop(&m.parked.timers).(*Task)
		m.parked.awake[t.leaseKey()] = t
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
