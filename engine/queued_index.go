package engine

import (
	"slices"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// queuedIndex splits the unfinished tasks into forks that have not started, by
// programmer, and the rest. There can be thousands of the former and only a
// worker's or a sleeper's worth of the latter, so the fork quota and
// queued_tasks() look only at the forks they ask about.
// TaskManager.unfinishedMu guards it.
type queuedIndex struct {
	forks map[types.ObjID][]*Task
	rest  []*Task
}

// queuedMark is a task's place in the index, guarded like it.
type queuedMark struct {
	programmer types.ObjID // of a waiting fork
	fork       bool
	position   int // in its list, from 1; zero when in none
}

// place files an unfinished task by its present state. State.Mu is held.
func (q *queuedIndex) place(t *Task) {
	fork := t.WaitingForkLocked()
	mark := &t.queuedMark
	if mark.position != 0 && mark.fork == fork && (!fork || mark.programmer == t.Programmer) {
		return
	}
	q.remove(t)
	mark.fork = fork
	if fork {
		mark.programmer = t.Programmer
		q.forks[t.Programmer] = append(q.forks[t.Programmer], t)
		mark.position = len(q.forks[t.Programmer])
		return
	}
	q.rest = append(q.rest, t)
	mark.position = len(q.rest)
}

func (q *queuedIndex) remove(t *Task) {
	mark := t.queuedMark
	if mark.position == 0 {
		return
	}
	t.queuedMark = queuedMark{}
	if !mark.fork {
		q.rest = withoutPosition(q.rest, mark.position)
		return
	}
	left := withoutPosition(q.forks[mark.programmer], mark.position)
	if len(left) == 0 {
		delete(q.forks, mark.programmer)
		return
	}
	q.forks[mark.programmer] = left
}

// withoutPosition fills the gap with the last task, since order is not kept.
func withoutPosition(tasks []*Task, position int) []*Task {
	last := len(tasks) - 1
	moved := tasks[last]
	tasks[position-1] = moved
	tasks[last] = nil
	if position-1 != last {
		moved.queuedMark.position = position
	}
	return tasks[:last]
}

// waitingForks returns the number of forks programmer has waiting. If the other
// tasks could bring it to limit, near is true and rest holds them.
func (m *TaskManager) waitingForks(programmer types.ObjID, limit int) (waiting int, rest []*Task, near bool) {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	waiting = len(m.queued.forks[programmer])
	if waiting+len(m.queued.rest) < limit {
		return waiting, nil, false
	}
	return waiting, slices.Clone(m.queued.rest), true
}

// isWaitingFork reports whether t is one of programmer's waiting forks.
func (m *TaskManager) isWaitingFork(t *Task, programmer types.ObjID) bool {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	return t.queuedMark.fork && t.queuedMark.programmer == programmer
}

// GetQueuedTasks returns the tasks Toast's queued_tasks() lists: queued and
// suspended tasks, and running tasks Toast would hold in a background queue.
// With a programmer it leaves out the waiting forks of others, which that
// programmer cannot see. The caller excludes its own task, and checks who may
// see each of the rest.
func (m *TaskManager) GetQueuedTasks(programmer *types.ObjID) []*task.State {
	m.unfinishedMu.Lock()
	rest := slices.Clone(m.queued.rest)
	var forks []*Task
	if programmer != nil {
		forks = slices.Clone(m.queued.forks[*programmer])
	} else {
		n := 0
		for _, waiting := range m.queued.forks {
			n += len(waiting)
		}
		forks = make([]*Task, 0, n)
		for _, waiting := range m.queued.forks {
			forks = append(forks, waiting...)
		}
	}
	m.unfinishedMu.Unlock()
	tasks := make([]*task.State, 0, len(forks)+len(rest))
	for _, t := range forks {
		tasks = append(tasks, &t.State)
	}
	for _, t := range rest {
		// A finished slice sends its output before it settles the task's state.
		if !t.rowFinished.Load() && t.ListedByQueuedTasks() {
			tasks = append(tasks, &t.State)
		}
	}
	return tasks
}

// OwnsQueuedTasks reports whether queue_info() counts a background task for
// programmer (Toast's num_bg_tasks).
func (s *Runtime) OwnsQueuedTasks(programmer types.ObjID) bool {
	for _, t := range s.taskManager.GetQueuedTasks(&programmer) {
		if t.WaitsOffQueue() {
			continue
		}
		if _, owned := t.QueuedTaskSnapshot(&programmer, false, true); owned {
			return true
		}
	}
	return false
}
