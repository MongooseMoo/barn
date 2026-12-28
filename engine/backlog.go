package engine

import (
	"cmp"
	"slices"
	"sort"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// backlog holds ready tasks that have not asked for a permit, in one queue per
// admission key. Tasks with the same key rank equally, so a dispatch compares
// the keys and takes tasks from the best queue instead of ranking every waiting
// task. The scheduler's mutex guards it.
type backlog struct {
	lanes    map[admission.Key]*backlogLane
	owners   map[types.ObjID]int      // queue_info() owners of the tasks held
	readiers map[*task.State]int      // tasks held back until one here has run
	orders   map[orderKey]*orderQueue // also those with only a task in flight
	size     int
	last     int64 // sequence given to the newest arrival
	lastAged uint64
	grants   func() uint64
	numbered func(*Task) // told of each place given; nil for none
}

type backlogLane struct {
	key   admission.Key
	tasks []*Task // by backlogMark.sequence
}

// backlogMark is a task's place. It takes the next sequence when a scan first
// finds it due and keeps that until a worker runs it: through a hold, a change
// of priority and a grant returned for want of a worker. New arrivals that went
// ahead of it for any of those would leave it waiting for ever under load.
type backlogMark struct {
	lane    *backlogLane // nil while others of the order go first
	in      bool         // in the backlog
	order   orderKey
	command bool // counted in orderQueue.commands
	// hurried says that a player waits for a task behind this one. It is set
	// under the scheduler's lock. A worker starting the task reads it without.
	hurried  atomic.Bool
	exclude  any // laneOf; a change to what it reads takes the task back
	sequence int64
	due      uint64 // admission grants made when it took its place
	owner    types.ObjID
	owned    bool
	readier  *task.State
	// What the last scan read before it judged the task, for File.
	changes        uint64
	seenReadier    *task.State
	readierChanges uint64
}

func newBacklog() *backlog {
	return &backlog{grants: func() uint64 { return 0 }, lanes: make(map[admission.Key]*backlogLane), orders: make(map[orderKey]*orderQueue), owners: make(map[types.ObjID]int), readiers: make(map[*task.State]int)}
}

func (l *backlogLane) position(sequence int64) int {
	return sort.Search(len(l.tasks), func(i int) bool { return l.tasks[i].backlogMark.sequence >= sequence })
}

func (b *backlog) add(t *Task, now time.Time) {
	mark := &t.backlogMark
	if mark.in {
		return
	}
	mark.in = true
	mark.hurried.Store(false)
	b.size++
	if mark.owner, mark.owned = t.BackgroundQueueOwner(); mark.owned {
		b.owners[mark.owner]++
	}
	if mark.readier = t.PendingReadier(now); mark.readier != nil {
		// blockedReadiersLocked drops the ones that finish.
		b.readiers[mark.readier]++
	}
	if mark.order = orderKeyOf(t); mark.order == (orderKey{}) {
		b.enterLane(t)
		return
	}
	mark.command = backgroundAdmissionKey(t).Command
	q := b.orders[mark.order]
	if q == nil {
		q = &orderQueue{}
		b.orders[mark.order] = q
	}
	q.add(t)
	b.offer(mark.order, q)
}

func (b *backlog) enterLane(t *Task) {
	mark := &t.backlogMark
	key := backgroundAdmissionKey(t)
	lane := b.lanes[key]
	if lane == nil {
		lane = &backlogLane{key: key}
		b.lanes[key] = lane
	}
	lane.tasks = slices.Insert(lane.tasks, lane.position(mark.sequence), t)
	mark.lane = lane
}

// number gives each task without a place the next one, in the order given.
func (b *backlog) number(tasks []*Task) {
	for _, t := range tasks {
		if t.backlogMark.sequence == 0 {
			b.last++
			t.backlogMark.sequence = b.last
			t.backlogMark.due = b.grants()
			if b.numbered != nil {
				b.numbered(t)
			}
		}
	}
}

func (b *backlog) leaveLane(t *Task) {
	mark := &t.backlogMark
	lane := mark.lane
	if lane == nil {
		return
	}
	i := lane.position(mark.sequence)
	lane.tasks = slices.Delete(lane.tasks, i, i+1)
	if len(lane.tasks) == 0 {
		delete(b.lanes, lane.key)
	}
	mark.lane = nil
}

// remove takes t out. The caller offers the order it leaves to the next task,
// unless t is about to run.
func (b *backlog) remove(t *Task) {
	mark := &t.backlogMark
	if !mark.in {
		return
	}
	b.leaveLane(t)
	if q := b.orders[mark.order]; q != nil {
		q.remove(t)
	}
	mark.in, mark.exclude = false, nil
	b.size--
	if mark.owned {
		if b.owners[mark.owner]--; b.owners[mark.owner] == 0 {
			delete(b.owners, mark.owner)
		}
	}
	if mark.readier != nil {
		if n := b.readiers[mark.readier]; n > 1 {
			b.readiers[mark.readier] = n - 1
		} else {
			delete(b.readiers, mark.readier)
		}
		mark.readier = nil
	}
}

// laneVisit is a lane and how far a visit has come in it.
type laneVisit struct {
	*backlogLane
	next int
}

func (v laneVisit) sequence() int64 { return v.tasks[v.next].backlogMark.sequence }

// each visits the waiting tasks in dispatch order. It leaves out the lanes of a
// key while skip holds for it. Only starting a task may change skip's answer,
// and only for that task's key, from false to true. When controller is non-nil,
// a bounded periodic turn is offered first to the oldest bypassed principal not
// excluded by agedSkip. visit may remove the task it is given, and reports
// whether to go on.
func (b *backlog) each(controller *admission.Controller, skip, agedSkip func(admission.Key) bool, visit func(*Task) bool) {
	lanes := make([]laneVisit, 0, len(b.lanes))
	for _, lane := range b.lanes {
		if !skip(lane.key) {
			lanes = append(lanes, laneVisit{backlogLane: lane})
		}
	}
	if len(lanes) == 0 {
		return
	}
	// Lanes whose principals rank equally are merged by sequence below. Start
	// from a fixed order so that the ranking sees the same input every time.
	slices.SortFunc(lanes, func(x, y laneVisit) int { return cmp.Compare(x.sequence(), y.sequence()) })
	if controller != nil {
		agedKeys := make([]admission.Key, 0, len(lanes))
		agedDues := make([]uint64, 0, len(lanes))
		agedLanes := make([]int, 0, len(lanes))
		for i, lane := range lanes {
			if agedSkip != nil && agedSkip(lane.key) {
				continue
			}
			agedKeys = append(agedKeys, lane.key)
			agedDues = append(agedDues, lane.tasks[0].backlogMark.due)
			agedLanes = append(agedLanes, i)
		}
		if aged := controller.AgedOrder(agedKeys, agedDues, b.lastAged); len(aged) > 0 {
			dispatched := false
			for _, aIdx := range aged {
				laneIdx := agedLanes[aIdx]
				lane := lanes[laneIdx].backlogLane
				for i := 0; i < len(lane.tasks); {
					t := lane.tasks[i]
					if !visit(t) {
						return
					}
					if t.backlogMark.lane != lane {
						b.lastAged = controller.Grants()
						dispatched = true
						if len(lane.tasks) == 0 || skip(lane.key) {
							lanes = slices.Delete(lanes, laneIdx, laneIdx+1)
						} else {
							slices.SortFunc(lanes, func(x, y laneVisit) int { return cmp.Compare(x.sequence(), y.sequence()) })
						}
						break
					}
					i++
				}
				if dispatched {
					break
				}
			}
			if len(lanes) == 0 {
				return
			}
		}
	}
	groups := [][]int{make([]int, len(lanes))}
	for i := range lanes {
		groups[0][i] = i
	}
	if controller != nil {
		keys := make([]admission.Key, len(lanes))
		for i, lane := range lanes {
			keys[i] = lane.key
		}
		groups = controller.Groups(keys)
	}
	var merged []laneVisit
	for _, group := range groups {
		// The lane with the earliest next task stays first.
		slices.Sort(group)
		merged = merged[:0]
		for _, n := range group {
			merged = append(merged, lanes[n])
		}
		for len(merged) != 0 {
			v := &merged[0]
			lane, t := v.backlogLane, v.tasks[v.next]
			if !visit(t) {
				return
			}
			if t.backlogMark.lane == lane {
				v.next++
			} else if skip(lane.key) {
				merged = slices.Delete(merged, 0, 1)
				continue
			}
			if v.next >= len(lane.tasks) {
				merged = slices.Delete(merged, 0, 1)
				continue
			}
			for i := 1; i < len(merged) && merged[i].sequence() < merged[i-1].sequence(); i++ {
				merged[i-1], merged[i] = merged[i], merged[i-1]
			}
		}
	}
}

// reofferLocked lines up the next task of the order t left without running. It
// reports whether there is one.
func (s *scheduler) reofferLocked(t *Task) bool {
	q := s.orders[t.backlogMark.order]
	if q == nil {
		return false
	}
	s.backlog.offer(t.backlogMark.order, q)
	return len(q.tasks) != 0
}

// dispatchBacklogLocked is Dispatch for a scheduler whose catalog tells it
// which tasks changed. It starts the same tasks in the same order.
func (s *scheduler) dispatchBacklogLocked(now time.Time, claim func(*Task) bool, done func(schedulerResult)) int {
	before := s.inFlight + s.permitWaiters
	fresh := s.refreshBacklogLocked(now)
	if s.timesWaits() {
		for _, t := range fresh {
			if t.dispatchWait == nil {
				t.dispatchWait = &dispatchWait{since: now}
			}
		}
		for _, t := range s.pending {
			t.dispatchWait.mark(now, dispatchHeld)
		}
	}
	for _, t := range fresh {
		if t.backlogMark.in && t.backlogMark.lane == nil {
			t.dispatchWait.mark(now, dispatchHeld) // others of its order go first
		}
	}
	var canceled []*Task
	if !s.dispatchFullLocked() {
		s.backlog.each(s.admission, s.enoughWaitingLocked, s.hasParkedLocked, func(t *Task) bool {
			if s.dispatchFullLocked() {
				return false
			}
			lane := t.backlogMark.exclude
			if s.heldLocked(lane) || s.yieldHeldLocked(t) || t.Held() || s.orderHeldLocked(t) {
				t.dispatchWait.mark(now, dispatchHeld)
				return true
			}
			s.backlog.remove(t)
			if !s.dispatchLocked(t, lane, claim, done) {
				canceled = append(canceled, t)
			}
			return true
		})
	}
	for _, t := range canceled {
		// The lanes must not change under each, so the next one waits for
		// another scan.
		if s.reofferLocked(t) && s.notify != nil {
			s.notify()
		}
	}
	if s.timesWaits() && s.dispatchFullLocked() {
		for _, lane := range s.backlog.lanes {
			s.markCapacityLocked(lane.tasks, now)
		}
	}
	for _, t := range fresh {
		mark := &t.backlogMark
		if !mark.in {
			continue
		}
		if !s.index.File(t, mark.changes, mark.seenReadier, mark.readierChanges) {
			// It changed during this scan. Look again on the next one.
			s.backlog.remove(t)
			s.reofferLocked(t)
			s.pending = append(s.pending, t)
		}
	}
	s.awaitReadiersLocked()
	return s.inFlight + s.permitWaiters - before
}

// awaitReadiersLocked files the retained tasks that can do nothing until the
// slice that readied them ends. A task that forks many others keeps them all
// waiting for as long as it runs.
func (s *scheduler) awaitReadiersLocked() {
	left := s.pending[:0]
	for _, t := range s.pending {
		mark := &t.backlogMark
		if mark.seenReadier != nil && t.AwaitingReadier() && s.index.File(t, mark.changes, mark.seenReadier, mark.readierChanges) {
			s.awaiting[t] = struct{}{}
			continue
		}
		left = append(left, t)
	}
	clear(s.pending[len(left):])
	s.pending = left
}

// refreshBacklogLocked rechecks the tasks that changed and adds the ones that
// are ready to the backlog. It returns those.
func (s *scheduler) refreshBacklogLocked(now time.Time) []*Task {
	awake, returned := s.index.Changed(now)
	s.retainLocked(returned)
	for _, t := range awake {
		mark := &t.backlogMark
		mark.changes = t.Changes()
		mark.seenReadier = t.Readier()
		if mark.readierChanges = 0; mark.seenReadier != nil {
			mark.readierChanges = mark.seenReadier.Changes()
		}
	}
	fresh := s.readyLocked(now, awake)
	for _, t := range fresh {
		t.backlogMark.exclude = s.laneOf(t)
		s.backlog.add(t, now)
	}
	return fresh
}

// retainLocked moves waiting tasks to the retained list for another look.
func (s *scheduler) retainLocked(tasks []*Task) {
	for _, t := range tasks {
		_, awaited := s.awaiting[t]
		delete(s.awaiting, t)
		if t.backlogMark.in {
			s.backlog.remove(t)
			s.reofferLocked(t)
		} else if !awaited {
			continue
		}
		s.pending = append(s.pending, t)
	}
}

// holdBlockedBacklogLocked takes back waiting tasks that must now follow a task
// they readied. The waiting task itself has not changed: a delayed fork it
// started came due.
func (s *scheduler) holdBlockedBacklogLocked(blocked map[*task.State]bool) {
	if s.index == nil || s.backlog.size == 0 {
		return
	}
	var held []*Task
	for readier := range blocked {
		if t := s.index.unfinishedTask(readier); t != nil && t.backlogMark.in {
			s.index.Unfile(t)
			held = append(held, t)
		}
	}
	s.retainLocked(held)
}

// emptyBacklogLocked returns every waiting task to the retained list, for the
// callers that take ready tasks without Dispatch.
func (s *scheduler) emptyBacklogLocked() {
	if s.index == nil || s.backlog.size == 0 && len(s.awaiting) == 0 {
		return
	}
	var tasks []*Task
	for t := range s.awaiting {
		tasks = append(tasks, t)
	}
	for _, lane := range s.backlog.lanes {
		for _, t := range lane.tasks {
			if t.backlogMark.order == (orderKey{}) {
				tasks = append(tasks, t)
			}
		}
	}
	for _, q := range s.backlog.orders {
		tasks = append(tasks, q.tasks...)
	}
	for _, t := range tasks {
		s.index.Unfile(t)
	}
	s.retainLocked(tasks)
}
