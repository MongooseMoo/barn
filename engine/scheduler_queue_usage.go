package engine

import (
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// backgroundQueueUsage observes scheduler work without affecting selection.
// The ready scan owns waiting; admitted slices own running and usedSeconds.
type backgroundQueueUsage struct {
	waiting     int
	running     int
	usedSeconds int64
}

func (s *scheduler) minimumBackgroundQueueUsageLocked() int64 {
	var initial int64
	first := true
	for _, active := range s.backgroundUsage {
		if active.waiting == 0 && active.running == 0 {
			continue
		}
		if first || active.usedSeconds < initial {
			initial = active.usedSeconds
			first = false
		}
	}
	return initial
}

func (s *scheduler) newBackgroundQueueLocked(owner types.ObjID, initial int64) *backgroundQueueUsage {
	entry := &backgroundQueueUsage{usedSeconds: initial}
	if s.backgroundUsage == nil {
		s.backgroundUsage = make(map[types.ObjID]*backgroundQueueUsage)
	}
	s.backgroundUsage[owner] = entry
	return entry
}

func (s *scheduler) refreshBackgroundQueueUsageLocked(ready []*Task) {
	for _, entry := range s.backgroundUsage {
		entry.waiting = 0
	}
	var newQueues map[types.ObjID]int
	for owner, waiting := range s.backlog.owners {
		if entry := s.backgroundUsage[owner]; entry != nil {
			entry.waiting += waiting
		} else {
			if newQueues == nil {
				newQueues = make(map[types.ObjID]int)
			}
			newQueues[owner] += waiting
		}
	}
	for _, t := range ready {
		if owner, ok := t.BackgroundQueueOwner(); ok {
			if entry := s.backgroundUsage[owner]; entry != nil {
				entry.waiting++
			} else {
				if newQueues == nil {
					newQueues = make(map[types.ObjID]int)
				}
				newQueues[owner]++
			}
		}
	}
	// Dispatch removes a task from the ready set before the worker
	// enters beginBackgroundQueueSlice. A scan in that interval must
	// still count the reservation, including a direct yield rollover.
	// A flight blocked on input or a future wake is not ready work.
	for _, t := range s.flights {
		if t.GetState() == task.TaskQueued {
			s.countDueLocked(t)
		}
	}
	for owner, entry := range s.backgroundUsage {
		if entry.waiting == 0 && entry.running == 0 {
			delete(s.backgroundUsage, owner)
		}
	}
	if len(newQueues) > 0 {
		initial := s.minimumBackgroundQueueUsageLocked()
		for owner, waiting := range newQueues {
			s.newBackgroundQueueLocked(owner, initial).waiting = waiting
		}
	}
}

func (s *scheduler) beginBackgroundQueueSlice(owner types.ObjID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.backgroundUsage[owner]
	if entry == nil {
		entry = s.newBackgroundQueueLocked(owner, s.minimumBackgroundQueueUsageLocked())
	}
	if entry.waiting > 0 {
		entry.waiting--
	}
	entry.running++
}

// finishBackgroundQueueSlice ends a slice of t, or of a task that is gone when
// t is nil. Toast drops a queue only when it finds nothing due on it, and one
// that gets its first task meanwhile starts at the lowest usage
// (tasks.cc run_ready_tasks, ensure_usage). So before this queue goes, count the
// tasks that are due by now: t itself if it yielded, and forks.
func (s *scheduler) finishBackgroundQueueSlice(owner types.ObjID, elapsed int64, t *Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.backgroundUsage[owner]
	entry.usedSeconds += elapsed
	if entry.waiting == 0 && entry.running == 1 && entry.usedSeconds != 0 {
		now := time.Now()
		if t != nil && t.GetState() == task.TaskQueued {
			s.countDueLocked(t)
		}
		s.receiveLocked()
		s.eachWaitingLocked(func(order time.Time) bool { return order.After(now) }, func(t *Task) {
			if at := t.ReadyDeadline(now); !at.IsZero() && !at.After(now) {
				s.countDueLocked(t)
			}
		})
	}
	entry.running--
	if entry.waiting == 0 && entry.running == 0 {
		delete(s.backgroundUsage, owner)
	}
}

// countDueLocked counts a due task on its queue until the next ready scan
// counts them all.
func (s *scheduler) countDueLocked(t *Task) {
	owner, ok := t.BackgroundQueueOwner()
	if !ok {
		return
	}
	entry := s.backgroundUsage[owner]
	if entry == nil {
		entry = s.newBackgroundQueueLocked(owner, s.minimumBackgroundQueueUsageLocked())
	}
	entry.waiting++
}

func (s *scheduler) backgroundQueuePosition(owner types.ObjID) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.backgroundUsage[owner]; entry != nil {
		return entry.usedSeconds, true
	}
	return 0, false
}
