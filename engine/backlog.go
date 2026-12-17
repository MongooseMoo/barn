package engine

import (
	"slices"
	"sort"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// backlog holds ready tasks that wait for a worker, in one queue per admission
// key. Tasks with the same key rank equally, so a dispatch compares the keys
// and takes tasks from the best queue instead of ranking every waiting task.
// The scheduler's mutex guards it.
type backlog struct {
	lanes    map[admission.Key]*backlogLane
	owners   map[types.ObjID]int // queue_info() owners of the tasks held
	readiers map[*task.State]int // tasks held back until one here has run
	size     int
	last     int64 // sequence given to the newest arrival
	first    int64 // sequence given to the newest task let through from a hold
}

type backlogLane struct {
	key   admission.Key
	tasks []*Task // by backlogMark.sequence
}

// backlogMark is a task's place. A ready task keeps its sequence through a
// recheck. One that had to be held while it waited goes ahead of its lane when
// it is ready again, as the scan's retained list has always placed it. So does
// one that stops holding up a command, which had been sorted ahead. A new or
// refunded task, with neither mark, goes last. Dispatch clears both.
type backlogMark struct {
	lane     *backlogLane
	key      admission.Key // of the last lane
	sequence int64
	held     bool
	owner    types.ObjID
	owned    bool
	readier  *task.State
	// What the last scan read before it judged the task, for File.
	changes        uint64
	seenReadier    *task.State
	readierChanges uint64
}

func newBacklog() *backlog {
	return &backlog{lanes: make(map[admission.Key]*backlogLane), owners: make(map[types.ObjID]int), readiers: make(map[*task.State]int)}
}

func (l *backlogLane) position(sequence int64) int {
	return sort.Search(len(l.tasks), func(i int) bool { return l.tasks[i].backlogMark.sequence >= sequence })
}

func (b *backlog) add(t *Task, now time.Time) {
	mark := &t.backlogMark
	if mark.lane != nil {
		return
	}
	if mark.sequence == 0 {
		b.last++
		mark.sequence = b.last
	}
	mark.held = false
	key := backgroundAdmissionKey(t)
	lane := b.lanes[key]
	if lane == nil {
		lane = &backlogLane{key: key}
		b.lanes[key] = lane
	}
	lane.tasks = slices.Insert(lane.tasks, lane.position(mark.sequence), t)
	mark.lane, mark.key = lane, key
	b.size++
	if mark.owner, mark.owned = t.BackgroundQueueOwner(); mark.owned {
		b.owners[mark.owner]++
	}
	if mark.readier = t.PendingReadier(now); mark.readier != nil {
		b.readiers[mark.readier]++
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
	mark.lane = nil
	b.size--
	if mark.owned {
		if b.owners[mark.owner]--; b.owners[mark.owner] == 0 {
			delete(b.owners, mark.owner)
		}
	}
	if mark.readier != nil {
		if b.readiers[mark.readier]--; b.readiers[mark.readier] == 0 {
			delete(b.readiers, mark.readier)
		}
		mark.readier = nil
	}
}

// each visits the waiting tasks in dispatch order until visit returns false.
// skip drops the rest of a lane. visit may remove the task it is given.
func (b *backlog) each(controller *admission.Controller, skip func(admission.Key) bool, visit func(*Task) bool) {
	lanes := make([]*backlogLane, 0, len(b.lanes))
	for _, lane := range b.lanes {
		lanes = append(lanes, lane)
	}
	// Lanes whose principals rank equally are merged by sequence below. Start
	// from a fixed order so that the ranking sees the same input every time.
	slices.SortFunc(lanes, func(x, y *backlogLane) int {
		return int(x.tasks[0].backlogMark.sequence - y.tasks[0].backlogMark.sequence)
	})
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
	for _, group := range groups {
		next := make([]int, len(group))
		for {
			best := -1
			for i, n := range group {
				lane := lanes[n]
				if next[i] >= len(lane.tasks) || skip(lane.key) {
					continue
				}
				if best < 0 || lane.tasks[next[i]].backlogMark.sequence < lanes[group[best]].tasks[next[best]].backlogMark.sequence {
					best = i
				}
			}
			if best < 0 {
				break
			}
			lane := lanes[group[best]]
			t := lane.tasks[next[best]]
			if !visit(t) {
				return
			}
			if t.backlogMark.lane == lane {
				next[best]++
			}
		}
	}
}

// dispatchBacklogLocked is Dispatch for a scheduler whose catalog tells it
// which tasks changed. It starts the same tasks in the same order.
func (s *scheduler) dispatchBacklogLocked(now time.Time, claim func(*Task) bool, done func(schedulerResult)) int {
	before := s.inFlight + len(s.parked)
	fresh := s.refreshBacklogLocked(now)
	for _, l := range s.rooms {
		l.depth = 0
	}
	if metrics.RuntimeDiagnosticsEnabled() {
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
		t.backlogMark.sequence, t.backlogMark.held = 0, false
		s.dispatchLocked(t, lane, key, claim, done)
	}
	waiting := func(key admission.Key) bool { return len(s.parked) != 0 && s.parked[key] }
	overflow := false
	if !s.dispatchFullLocked() {
		s.backlog.each(s.admission, waiting, func(t *Task) bool {
			if s.dispatchFullLocked() {
				return false
			}
			lane := s.laneOf(t)
			if s.heldLocked(lane) || s.yieldHeldLocked(t) || t.Held() {
				t.dispatchWait.mark(now, dispatchHeld)
				return true
			}
			key := s.keyOf(t)
			if l := s.rooms[key.ID]; l != nil {
				l.depth++
				if l.waiting.IsZero() {
					l.waiting = now
				}
				overflow = overflow || l.overflow(now)
				t.dispatchWait.mark(now, dispatchLane)
				return true
			}
			start(t, lane, key)
			return true
		})
	}
	// Offer spare workers to independent rooms first. Only then split
	// crowded rooms, in the same admission order, respecting hard lanes.
	if overflow && !s.dispatchFullLocked() {
		s.backlog.each(s.admission, waiting, func(t *Task) bool {
			if s.dispatchFullLocked() {
				return false
			}
			key := s.keyOf(t)
			l := s.rooms[key.ID]
			lane := s.laneOf(t)
			if l == nil || !l.overflow(now) || s.heldLocked(lane) || s.yieldHeldLocked(t) || t.Held() {
				return true
			}
			start(t, lane, key)
			l.depth--
			return true
		})
	}
	if metrics.RuntimeDiagnosticsEnabled() && s.dispatchFullLocked() {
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
	for _, l := range s.rooms {
		if l.depth == 0 {
			l.waiting = time.Time{}
		}
	}
	return s.inFlight + len(s.parked) - before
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
	for _, t := range s.pending {
		t.backlogMark.sequence, t.backlogMark.held = 0, true
	}
	for _, t := range fresh {
		if mark := &t.backlogMark; mark.sequence != 0 {
			if command := backgroundAdmissionKey(t).Command; command != mark.key.Command {
				mark.sequence, mark.held = 0, mark.key.Command
			}
		}
	}
	for _, t := range slices.Backward(fresh) {
		if t.backlogMark.held {
			s.backlog.first--
			t.backlogMark.sequence = s.backlog.first
		}
	}
	for _, t := range fresh {
		s.backlog.add(t, now)
	}
	return fresh
}

// retainLocked moves waiting tasks to the retained list for another look. They
// go behind the tasks already held there and ahead of refunded ones, which is
// where a list of every waiting task would have them.
func (s *scheduler) retainLocked(tasks []*Task) {
	var moved []*Task
	for _, t := range tasks {
		if t.backlogMark.lane != nil {
			s.backlog.remove(t)
			moved = append(moved, t)
		}
	}
	if len(moved) == 0 {
		return
	}
	slices.SortFunc(moved, func(x, y *Task) int { return int(x.backlogMark.sequence - y.backlogMark.sequence) })
	refunded := slices.IndexFunc(s.pending, func(t *Task) bool { return !t.backlogMark.held && t.backlogMark.sequence == 0 })
	if refunded < 0 {
		refunded = len(s.pending)
	}
	s.pending = slices.Insert(s.pending, refunded, moved...)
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
	if s.index == nil || s.backlog.size == 0 {
		return
	}
	var tasks []*Task
	for _, lane := range s.backlog.lanes {
		tasks = append(tasks, lane.tasks...)
	}
	for _, t := range tasks {
		s.index.Unfile(t)
	}
	s.retainLocked(tasks)
}
