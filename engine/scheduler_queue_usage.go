package engine

import "github.com/MongooseMoo/barn/types"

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

func (s *scheduler) finishBackgroundQueueSlice(owner types.ObjID, elapsed int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.backgroundUsage[owner]
	entry.running--
	entry.usedSeconds += elapsed
	if entry.waiting == 0 && entry.running == 0 {
		delete(s.backgroundUsage, owner)
	}
}

func (s *scheduler) backgroundQueuePosition(owner types.ObjID) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.backgroundUsage[owner]; entry != nil {
		return entry.usedSeconds, true
	}
	return 0, false
}
