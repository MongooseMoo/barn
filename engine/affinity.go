package engine

import (
	"slices"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

type AffinityKind uint8

const (
	AffinityNone AffinityKind = iota
	AffinityZone
	AffinityRoom
	AffinityObject
	AffinityPlayer
	AffinityPrincipal
)

// AffinityKey describes a hint, never an exclusion or a transaction read.
// A task on a container and a task inside it share a lane by object ID.
type AffinityKey struct {
	Kind AffinityKind
	ID   types.ObjID
}

func (s *Runtime) taskAffinity(t *Task) AffinityKey {
	if t.FromCommand || t.VerbName == "do_command" && !t.IsForked {
		return s.locationAffinity(t.Owner, AffinityPlayer)
	}
	if holdsCommand(t) {
		// Never queue a delivery holding up a command behind another
		// delivery. forkFirstRunLane also exempts it from the hard lane.
		return AffinityKey{}
	}
	target := t.This
	if t.ForkInfo != nil {
		// A WAIF class's location says nothing about the instance.
		// forkFirstRunLane handles same-verb background forks on it.
		if t.ForkInfo.ThisValue.Type() == types.TYPE_WAIF {
			return AffinityKey{}
		}
		target = t.ForkInfo.ThisObj
	}
	key := s.locationAffinity(target, AffinityObject)
	if key.Kind == AffinityObject && t.IsForked && s.options.AdmissionPrincipalLimit == 1 {
		// Unlocated workers of one programmer share a single permit.
		// Opening an entire pool of snapshots just makes them take turns
		// invalidating one another at each admission quantum. Keep the same
		// bounded overflow as a busy room. Physical keys are positive.
		if p := backgroundAdmissionKey(t).Principal; p > 0 {
			return AffinityKey{AffinityPrincipal, -types.ObjID(p)}
		}
	}
	return key
}

func (s *Runtime) locationAffinity(id types.ObjID, fallback AffinityKind) AffinityKey {
	if id <= 0 { // The system object is common to unrelated server hooks.
		return AffinityKey{}
	}
	key := AffinityKey{fallback, id}
	for depth := 0; depth < 3; depth++ {
		loc := s.store.QuickLocation(key.ID)
		if loc <= 0 || loc == key.ID || loc == id {
			break
		}
		key = AffinityKey{AffinityZone, loc}
		if depth == 0 {
			key.Kind = AffinityRoom
		}
	}
	return key
}

const (
	crowdShedDepth = 4
	crowdShedWait  = 5 * time.Millisecond
	crowdMaxWidth  = 4
)

// Only active lanes are retained. The scheduler's ordered pending slice
// remains the single source of truth for VM readiness and cancellation.
type affinityLane struct {
	active  int
	depth   int
	waiting time.Time
	inputs  []*commandRequest
}

func (l *affinityLane) overflow(now time.Time) bool {
	return l.active < crowdMaxWidth && (l.depth+len(l.inputs) > crowdShedDepth ||
		!l.waiting.IsZero() && !now.Before(l.waiting.Add(crowdShedWait)))
}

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
	sequence int64  // the place to restore if the grant is returned
	due      uint64 // backlogMark.due
	key      AffinityKey
	claim    func(*Task) bool
	done     func(schedulerResult)
	input    *commandRequest
}

func (s *scheduler) keyOf(t *Task) AffinityKey {
	if s.affinity == nil || s.workers == 1 {
		return AffinityKey{}
	}
	return s.affinity(t)
}

// startLocked assigns an idle worker to the lane before publishing work.
// An idle neighbor takes the lane if its usual worker is occupied. Because
// assignment and release both hold mu, only overflow can split a lane. When
// every worker is occupied it adds one: admission bounds how many slices run,
// and the others are paused.
func (s *scheduler) startLocked(item dispatchItem) {
	idx := int(uint64(item.key.ID) % uint64(len(s.pool)))
	for tried := 0; s.pool[idx].busy; tried++ {
		if tried == len(s.pool) {
			idx = len(s.pool)
			s.pool = append(s.pool, &dispatchWorker{})
			break
		}
		idx = (idx + 1) % len(s.pool)
	}
	w := s.pool[idx]
	if w.work == nil {
		w.work = make(chan dispatchItem, 1)
		s.wg.Add(1)
		go s.serve(w)
	}
	if item.key.Kind != AffinityNone {
		l := s.rooms[item.key.ID]
		if l == nil {
			l = &affinityLane{}
			s.rooms[item.key.ID] = l
		}
		l.active++
	}
	s.inFlight++
	w.busy = true
	// At most one outstanding item per worker. Never wait on a receiver
	// while holding the scheduler mutex, even inside a completion callback.
	w.work <- item
}

func (s *scheduler) releaseLocked(w *dispatchWorker, key AffinityKey) {
	s.inFlight--
	w.busy = false
	if key.Kind == AffinityNone {
		return
	}
	l := s.rooms[key.ID]
	l.active--
	if l.active == 0 {
		if len(l.inputs) != 0 && s.ctx.Err() == nil {
			s.startInputLocked(key, l)
		} else {
			delete(s.rooms, key.ID)
		}
	}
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
		if req := item.input; req != nil {
			req.result, req.err = req.run(&cpu)
			s.mu.Lock()
			s.releaseLocked(w, item.key)
			s.mu.Unlock()
			close(req.done)
			continue
		}
		s.runDispatched(w, item, &cpu)
	}
}

type commandRequest struct {
	run    func(*task.CPUWorker) (types.Result, error)
	done   chan struct{}
	queued bool
	result types.Result
	err    error
}

func (s *scheduler) startInputLocked(key AffinityKey, l *affinityLane) {
	req := l.inputs[0]
	l.inputs[0] = nil
	l.inputs = l.inputs[1:]
	req.queued = false
	s.startLocked(dispatchItem{key: key, input: req})
}

// runCommandSlice is synchronous from the connection's point of view. It
// transfers neither the connection's thread clock nor the handoff wait to
// the worker. The caller already owns admission and remains responsible
// for settling this slice's result.
func (s *Runtime) runCommandSlice(t *Task, scope *admission.Scope, worker *CommandWorker) (types.Result, error) {
	run := func(cpu *task.CPUWorker) (types.Result, error) {
		return s.runTaskAdmittedWithContext(t, scope, true, nil, nil, cpu)
	}
	key := s.scheduler.keyOf(t)
	if key.Kind == AffinityNone {
		if worker != nil {
			return run(worker.clock())
		}
		return run(nil)
	}
	if worker != nil {
		worker.Close()
	}
	result, err := s.scheduler.runInput(key, run)
	s.taskManager.NotifyScheduleChange()
	return result, err
}

func (s *scheduler) runInput(key AffinityKey, run func(*task.CPUWorker) (types.Result, error)) (types.Result, error) {
	s.mu.Lock()
	if s.ctx.Err() != nil || s.workersFullLocked() {
		// Even an executing worker can lend its reservation at a VM
		// checkpoint. Never wait for capacity while admitted.
		s.mu.Unlock()
		return run(nil)
	}
	req := &commandRequest{run: run, done: make(chan struct{})}
	l := s.rooms[key.ID]
	if l == nil {
		s.startLocked(dispatchItem{key: key, input: req})
	} else {
		req.queued = true
		l.inputs = append(l.inputs, req)
		if l.overflow(time.Now()) {
			s.startInputLocked(key, l)
		}
	}
	queued := req.queued
	s.mu.Unlock()
	if queued {
		select {
		case <-req.done:
			return req.result, req.err
		case <-time.After(crowdShedWait):
			s.mu.Lock()
			if req.queued {
				for i, other := range l.inputs {
					if req == other {
						l.inputs = slices.Delete(l.inputs, i, i+1)
						break
					}
				}
				// Keep the pool width bounded. On saturation an admitted
				// command must still make progress, including when a slice
				// in this room yielded its admission reservation.
				if s.ctx.Err() != nil || s.workersFullLocked() || l.active >= crowdMaxWidth {
					s.mu.Unlock()
					return run(nil)
				}
				s.startLocked(dispatchItem{key: key, input: req})
			}
			s.mu.Unlock()
		}
	}
	<-req.done
	return req.result, req.err
}
