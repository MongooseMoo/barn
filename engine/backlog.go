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

// backlog holds ready tasks that wait for a worker, in one queue per admission
// key and room. Tasks with the same key rank equally, so a dispatch compares
// the keys and takes tasks from the best queue instead of ranking every waiting
// task, and it leaves the queue of a busy room without visiting all of it.
// The scheduler's mutex guards it.
type backlog struct {
	lanes    map[backlogKey]*backlogLane
	owners   map[types.ObjID]int // queue_info() owners of the tasks held
	readiers map[*task.State]int // tasks held back until one here has run
	size     int
	last     int64 // sequence given to the newest arrival
	grants   func() uint64
	numbered func(*Task) // told of each place given; nil for none
}

type backlogKey struct {
	admission.Key
	room types.ObjID // AffinityKey.ID, zero for none
}

type backlogLane struct {
	key   backlogKey
	tasks []*Task // by backlogMark.sequence
}

// backlogMark is a task's place. It takes the next sequence when a scan first
// finds it due and keeps that until a worker runs it: through a hold, a change
// of priority and a grant returned for want of a worker. New arrivals that went
// ahead of it for any of those would leave it waiting for ever under load.
type backlogMark struct {
	lane     *backlogLane
	exclude  any         // laneOf; a change to what it reads takes the task back
	room     AffinityKey // keyOf when the wait began; a hint, so it may go stale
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
	return &backlog{grants: func() uint64 { return 0 }, lanes: make(map[backlogKey]*backlogLane), owners: make(map[types.ObjID]int), readiers: make(map[*task.State]int)}
}

func (l *backlogLane) position(sequence int64) int {
	return sort.Search(len(l.tasks), func(i int) bool { return l.tasks[i].backlogMark.sequence >= sequence })
}

func (b *backlog) add(t *Task, now time.Time) {
	mark := &t.backlogMark
	if mark.lane != nil {
		return
	}
	key := backlogKey{backgroundAdmissionKey(t), mark.room.ID}
	lane := b.lanes[key]
	if lane == nil {
		lane = &backlogLane{key: key}
		b.lanes[key] = lane
	}
	lane.tasks = slices.Insert(lane.tasks, lane.position(mark.sequence), t)
	mark.lane = lane
	b.size++
	if mark.owner, mark.owned = t.BackgroundQueueOwner(); mark.owned {
		b.owners[mark.owner]++
	}
	if mark.readier = t.PendingReadier(now); mark.readier != nil {
		// blockedReadiersLocked drops the ones that finish.
		b.readiers[mark.readier]++
	}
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

func (b *backlog) remove(t *Task) {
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
	mark.lane, mark.exclude = nil, nil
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

// backlogStep is what a visit wants next.
type backlogStep int

const (
	nextTask backlogStep = iota
	leaveLane
	stopVisiting
)

// laneVisit is a lane and how far a visit has come in it.
type laneVisit struct {
	*backlogLane
	next int
}

func (v laneVisit) sequence() int64 { return v.tasks[v.next].backlogMark.sequence }

// each visits the waiting tasks in dispatch order. It leaves out the lanes of a
// key while skip holds for it. Only starting a task may change skip's answer,
// and only for that task's key, from false to true. visit may remove the task
// it is given.
func (b *backlog) each(controller *admission.Controller, skip func(admission.Key) bool, visit func(*Task) backlogStep) {
	lanes := make([]laneVisit, 0, len(b.lanes))
	for _, lane := range b.lanes {
		if !skip(lane.key.Key) {
			lanes = append(lanes, laneVisit{backlogLane: lane})
		}
	}
	// Lanes whose principals rank equally are merged by sequence below. Start
	// from a fixed order so that the ranking sees the same input every time.
	slices.SortFunc(lanes, func(x, y laneVisit) int { return cmp.Compare(x.sequence(), y.sequence()) })
	groups := [][]int{make([]int, len(lanes))}
	for i := range lanes {
		groups[0][i] = i
	}
	if controller != nil {
		keys := make([]admission.Key, len(lanes))
		for i, lane := range lanes {
			keys[i] = lane.key.Key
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
			step := visit(t)
			if step == stopVisiting {
				return
			}
			if t.backlogMark.lane == lane {
				v.next++
			} else if skip(lane.key.Key) {
				merged = slices.DeleteFunc(merged, func(v laneVisit) bool { return v.key.Key == lane.key.Key })
				continue
			}
			if step == leaveLane || v.next >= len(lane.tasks) {
				merged = slices.Delete(merged, 0, 1)
				continue
			}
			for i := 1; i < len(merged) && merged[i].sequence() < merged[i-1].sequence(); i++ {
				merged[i-1], merged[i] = merged[i], merged[i-1]
			}
		}
	}
}

// crowdCounted is as deep as a busy room's queue is counted. Splitting the room
// takes one off the depth for each task it starts, at most crowdMaxWidth, and
// asks after each whether more than crowdShedDepth are left.
const crowdCounted = crowdShedDepth + crowdMaxWidth + 1

// dispatchBacklogLocked is Dispatch for a scheduler whose catalog tells it
// which tasks changed. It starts the same tasks in the same order.
func (s *scheduler) dispatchBacklogLocked(now time.Time, claim func(*Task) bool, done func(schedulerResult)) int {
	before := s.inFlight + s.permitWaiters
	fresh := s.refreshBacklogLocked(now)
	for _, l := range s.rooms {
		l.depth = 0
	}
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
	start := func(t *Task, lane any, key AffinityKey) {
		s.backlog.remove(t)
		s.dispatchLocked(t, lane, key, claim, done)
	}
	waiting := s.enoughWaitingLocked
	overflow := false
	if !s.dispatchFullLocked() {
		s.backlog.each(s.admission, waiting, func(t *Task) backlogStep {
			if s.dispatchFullLocked() {
				return stopVisiting
			}
			lane, key := t.backlogMark.exclude, t.backlogMark.room
			if s.heldLocked(lane) || s.yieldHeldLocked(t) || t.Held() {
				t.dispatchWait.mark(now, dispatchHeld)
				return nextTask
			}
			if l := s.rooms[key.ID]; l != nil {
				l.depth++
				if l.waiting.IsZero() {
					l.waiting = now
				}
				overflow = overflow || l.overflow(now)
				t.dispatchWait.mark(now, dispatchLane)
				if l.depth >= crowdCounted {
					return leaveLane
				}
				return nextTask
			}
			start(t, lane, key)
			return nextTask
		})
	}
	// Offer spare workers to independent rooms first. Only then split
	// crowded rooms, in the same admission order, respecting hard lanes.
	if overflow && !s.dispatchFullLocked() {
		s.backlog.each(s.admission, waiting, func(t *Task) backlogStep {
			if s.dispatchFullLocked() {
				return stopVisiting
			}
			lane, key := t.backlogMark.exclude, t.backlogMark.room
			l := s.rooms[key.ID]
			if l == nil || !l.overflow(now) {
				// The rest of the lane is for the same room.
				return leaveLane
			}
			if s.heldLocked(lane) || s.yieldHeldLocked(t) || t.Held() {
				return nextTask
			}
			start(t, lane, key)
			l.depth--
			return nextTask
		})
	}
	if s.timesWaits() && s.dispatchFullLocked() {
		for _, lane := range s.backlog.lanes {
			s.markCapacityLocked(lane.tasks, now)
		}
	}
	for _, t := range fresh {
		mark := &t.backlogMark
		if mark.lane == nil {
			continue
		}
		if !s.index.File(t, mark.changes, mark.seenReadier, mark.readierChanges) {
			// It changed during this scan. Look again on the next one.
			s.backlog.remove(t)
			s.pending = append(s.pending, t)
		}
	}
	s.awaitReadiersLocked()
	for _, l := range s.rooms {
		if l.depth == 0 {
			l.waiting = time.Time{}
		}
	}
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
		t.backlogMark.exclude, t.backlogMark.room = s.laneOf(t), s.keyOf(t)
		s.backlog.add(t, now)
	}
	return fresh
}

// retainLocked moves waiting tasks to the retained list for another look.
func (s *scheduler) retainLocked(tasks []*Task) {
	for _, t := range tasks {
		_, awaited := s.awaiting[t]
		delete(s.awaiting, t)
		if t.backlogMark.lane != nil {
			s.backlog.remove(t)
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
		if t := s.index.unfinishedTask(readier); t != nil && t.backlogMark.lane != nil {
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
		tasks = append(tasks, lane.tasks...)
	}
	for _, t := range tasks {
		s.index.Unfile(t)
	}
	s.retainLocked(tasks)
}
