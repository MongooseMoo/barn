package engine

import (
	"cmp"
	"slices"
	"sort"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// orderKey names a queue whose tasks run one at a time, in the order they
// became ready, as all of one programmer's tasks do in Toast. task.Order says
// which tasks share one. The zero orderKey has no queue.
type orderKey struct {
	order task.Order
	owner types.ObjID
}

// orderQueue holds the tasks of one orderKey that the backlog holds. The first
// of them stands in a lane, unless a slice of the queue is in flight. The
// scheduler's mutex guards it.
type orderQueue struct {
	running  *Task // dispatched, from before it asks for a permit until its slice ends
	request  *admission.Request
	tasks    []*Task // by orderMark
	commands int     // how many of tasks a player waits for
}

// orderMark is when a task became ready. Of two that did at the same time, the
// one queued first goes first.
type orderMark struct {
	at  time.Time
	seq int64
}

func (m orderMark) compare(other orderMark) int {
	return cmp.Or(m.at.Compare(other.at), cmp.Compare(m.seq, other.seq))
}

func orderKeyOf(t *Task) orderKey {
	order := t.Order()
	if order == 0 {
		return orderKey{}
	}
	owner, ok := t.BackgroundQueueOwner()
	if !ok {
		return orderKey{}
	}
	return orderKey{order, owner}
}

// becameReady records when t became ready. A task whose last slice ended only
// to commit has not given up its turn: Toast runs on there.
func (t *Task) becameReady(at time.Time, seq int64) {
	if !t.keepsOrderMark && !t.backlogMark.in {
		t.orderMark = orderMark{at, seq}
	}
}

func (q *orderQueue) add(t *Task) {
	i := sort.Search(len(q.tasks), func(i int) bool { return q.tasks[i].orderMark.compare(t.orderMark) > 0 })
	q.tasks = slices.Insert(q.tasks, i, t)
	if t.backlogMark.command {
		q.commands++
	}
}

func (q *orderQueue) remove(t *Task) {
	i := sort.Search(len(q.tasks), func(i int) bool { return q.tasks[i].orderMark.compare(t.orderMark) >= 0 })
	i += slices.Index(q.tasks[i:], t)
	q.tasks = slices.Delete(q.tasks, i, i+1)
	if t.backlogMark.command {
		q.commands--
	}
}

// first returns the task whose turn it is, passing over those that wait for
// something outside the server.
func (q *orderQueue) first() *Task {
	for _, t := range q.tasks {
		if !t.Held() {
			return t
		}
	}
	return nil
}

// orderHeldLocked reports whether t must wait for another task of its queue.
func (s *scheduler) orderHeldLocked(t *Task) bool {
	if t.behind || !t.backlogMark.in {
		return t.behind
	}
	q := s.orders[t.backlogMark.order]
	return q != nil && (q.running != nil || len(q.tasks) != 0 && q.first() != t)
}

// takeOrderLocked gives t, which is about to run, the turn of its queue.
func (s *scheduler) takeOrderLocked(key orderKey, t *Task) {
	if key == (orderKey{}) {
		return
	}
	q := s.orders[key]
	if q == nil {
		q = &orderQueue{}
		s.orders[key] = q
	}
	q.running = t
}

// leaveOrderLocked ends the turn t took and lines up the next task. It reports
// whether there is one.
func (s *scheduler) leaveOrderLocked(key orderKey, t *Task) bool {
	if key == (orderKey{}) {
		return false
	}
	q := s.orders[key]
	if q == nil || q.running != t {
		return false
	}
	q.running, q.request = nil, nil
	s.backlog.offer(key, q)
	return len(q.tasks) != 0
}

// offer puts the task whose turn it is in a lane. While a player waits for a
// later one it has a command's priority, and so has the one that is running if
// it still waits for its permit.
func (b *backlog) offer(key orderKey, q *orderQueue) {
	if q.running != nil {
		if q.commands != 0 && q.request != nil {
			q.request.Promote()
			q.request = nil
		}
		return
	}
	if len(q.tasks) == 0 {
		delete(b.orders, key)
		return
	}
	for _, t := range q.tasks {
		// One that is held keeps its place in a lane, where a scan finds it
		// once it no longer is.
		held := t.Held()
		if hurried := !held && q.commands != 0; t.backlogMark.lane == nil || t.backlogMark.hurried.Load() != hurried {
			b.leaveLane(t)
			t.backlogMark.hurried.Store(hurried)
			b.enterLane(t)
		}
		if !held {
			return
		}
	}
}

// orderReadyLocked is for the callers that take ready tasks without a backlog.
// It gives the tasks of each queue the places they hold in ready, first come
// first, and marks all but the first as waiting behind another. It reports
// whether there are any.
func (s *scheduler) orderReadyLocked(ready []*Task) (waiting bool) {
	var places map[orderKey][]int
	for i, t := range ready {
		if t.Order() == 0 && !t.behind && t.backlogMark.order == (orderKey{}) {
			continue // a scan can hold thousands of these
		}
		t.behind = false
		t.backlogMark.hurried.Store(false)
		if t.backlogMark.order = orderKeyOf(t); t.backlogMark.order != (orderKey{}) {
			if places == nil {
				places = make(map[orderKey][]int)
			}
			places[t.backlogMark.order] = append(places[t.backlogMark.order], i)
		}
	}
	for key, at := range places {
		tasks := make([]*Task, len(at))
		command := false
		for i, n := range at {
			tasks[i] = ready[n]
			command = command || backgroundAdmissionKey(ready[n]).Command
		}
		slices.SortStableFunc(tasks, func(a, b *Task) int { return a.orderMark.compare(b.orderMark) })
		q := s.orders[key]
		behind := q != nil && q.running != nil
		if behind && command && q.request != nil {
			q.request.Promote()
			q.request = nil
		}
		for i, t := range tasks {
			ready[at[i]] = t
			t.behind = behind
			waiting = waiting || behind
			if !behind && !t.Held() {
				behind = true
				t.backlogMark.hurried.Store(command)
			}
		}
	}
	return waiting
}

// orderBatchLocked is orderReadyLocked for a caller that runs all of ready,
// batch by batch (sharesOrder).
func (s *scheduler) orderBatchLocked(ready []*Task) {
	s.orderReadyLocked(ready)
	for _, t := range ready {
		t.behind, t.keepsOrderMark = false, false
	}
}

// sharesOrder reports whether batch holds a task that t must wait for.
func sharesOrder(batch []*Task, t *Task) bool {
	key := t.backlogMark.order
	return key != (orderKey{}) && slices.ContainsFunc(batch, func(other *Task) bool { return other.backlogMark.order == key })
}
