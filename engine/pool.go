package engine

import (
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
)

type dispatchWorker struct {
	busy bool
	work chan dispatchItem
}

type dispatchItem struct {
	delays   *dispatchWait
	scope    *admission.Scope
	wait     time.Duration
	task     *Task
	lane     any
	flight   int64
	order    orderKey
	sequence int64  // the place to restore if the grant is returned
	due      uint64 // backlogMark.due
	claim    func(*Task) bool
	done     func(schedulerResult)
}

// startLocked gives the item to the first idle worker. When every worker is
// occupied it adds one: admission bounds how many slices run, and the others
// are paused.
func (s *scheduler) startLocked(item dispatchItem) {
	idx := 0
	for idx < len(s.pool) && s.pool[idx].busy {
		idx++
	}
	if idx == len(s.pool) {
		s.pool = append(s.pool, &dispatchWorker{})
	}
	w := s.pool[idx]
	if w.work == nil {
		w.work = make(chan dispatchItem, 1)
		s.wg.Add(1)
		go s.serve(w)
	}
	s.inFlight++
	w.busy = true
	// At most one outstanding item per worker. Never wait on a receiver
	// while holding the scheduler mutex, even inside a completion callback.
	w.work <- item
}

func (s *scheduler) releaseLocked(w *dispatchWorker) {
	s.inFlight--
	w.busy = false
}

// A Dispatch completion can call Run even with one worker. Its synchronous
// workers must remain independent of this pool.
func (s *scheduler) serve(w *dispatchWorker) {
	defer s.wg.Done()
	var cpu task.CPUWorker
	defer cpu.Close()
	for {
		var item dispatchItem
		var ok bool
		select {
		case item, ok = <-w.work:
		default:
			// Reuse the thread clock across consecutive slices. Parking a
			// pinned goroutine would force an OS wake for the next batch.
			cpu.Close()
			item, ok = <-w.work
		}
		if !ok {
			return
		}
		s.runDispatched(w, item, &cpu)
	}
}
