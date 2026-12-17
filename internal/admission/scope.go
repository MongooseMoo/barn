package admission

import (
	"context"
	"sync/atomic"
	"time"
)

// Scope follows one synchronous invocation and is explicitly borrowed by its
// nested VMs. Only its owner starts/finishes segments. A real MOO suspension
// ends a segment; reacquisition can therefore let the awaited child run.
type Scope struct {
	controller  *Controller
	key         Key
	reservation *Reservation
	started     time.Time
	wait        atomic.Int64
}

// TryEnter returns nil if this invocation would have to wait. A dispatcher
// must not park a worker while another invocation owns its principal's slot.
func (c *Controller) TryEnter(key Key) *Scope {
	c.mu.Lock()
	r := c.tryGrantLocked(key)
	c.mu.Unlock()
	if r == nil {
		return nil
	}
	return &Scope{controller: c, key: key, reservation: r}
}

func (c *Controller) Enter(ctx context.Context, key Key) (*Scope, error) {
	s := &Scope{controller: c, key: key}
	if err := s.Resume(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// EnterSince is Enter for work that came due when Grants was since and has
// waited elsewhere until now.
func (c *Controller) EnterSince(ctx context.Context, key Key, since uint64) (*Scope, error) {
	r, err := c.acquireSince(ctx, key, since)
	if err != nil {
		return nil, err
	}
	return &Scope{controller: c, key: key, reservation: r}, nil
}

func (s *Scope) Resume(ctx context.Context) error {
	r, err := s.controller.Acquire(ctx, s.key)
	if err != nil {
		return err
	}
	s.reservation = r
	s.started = time.Time{}
	s.wait.Store(0)
	return nil
}

func (s *Scope) ResumeBackground(ctx context.Context, principal int64) error {
	s.key.Principal, s.key.Class = principal, Background
	return s.Resume(ctx)
}

// IsInput reports whether this invocation is servicing synchronous input.
func (s *Scope) IsInput() bool { return s != nil && s.key.Class == Input }

// Start begins service after the physical VM lease, excluding GC barrier wait.
func (s *Scope) Start() { s.started = time.Now() }

// Yield lends the reservation to waiting work once this segment has used a
// quantum, and returns how long readmission took. The owner keeps its VM,
// transaction and physical lease: this is neither a MOO suspension nor a commit
// boundary. Only a root VM holding no gate or lock another admitted invocation
// could need may yield; readmission is therefore not cancellable. Before a
// blocking wait, pause may release the caller's execution thread and return
// the function that reacquires its clock after admission.
func (s *Scope) Yield(pause func() func()) time.Duration {
	if s == nil || s.reservation == nil || s.started.IsZero() || s.controller.waiting.Load() == 0 {
		return 0
	}
	elapsed := time.Since(s.started)
	if elapsed < Quantum {
		return 0
	}
	start := time.Now()
	q := s.reservation.preempt(elapsed, time.Duration(s.wait.Load()))
	select {
	case s.reservation = <-q.ready:
	default:
		var resume func()
		if pause != nil {
			resume = pause()
		}
		s.reservation = <-q.ready
		if resume != nil {
			resume()
		}
	}
	s.wait.Store(0)
	s.started = time.Now()
	return s.started.Sub(start)
}
func (s *Scope) Waited(d time.Duration) { s.wait.Add(int64(d)) }
func (s *Scope) Finish() {
	if s == nil || s.reservation == nil {
		return
	}
	elapsed := time.Duration(0)
	if !s.started.IsZero() {
		// A coarse platform clock can report zero for a completed tiny slice.
		// Zero is reserved for an unstarted/refunded grant, so retain its floor.
		elapsed = max(time.Since(s.started), time.Nanosecond)
	}
	s.reservation.Finish(elapsed, time.Duration(s.wait.Load()))
	s.reservation = nil
}
