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
	used        time.Duration // of the quantum, by slices that carried the permit on
	wait        atomic.Int64
	mayCarry    bool // the dispatcher settles a carried reservation
	carried     bool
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

// EnterOrAsk enters if key may have a permit now. Otherwise it returns the
// request that waits for one, already in line: requests made one after another
// are served in that order where nothing else ranks them. since is the Grants
// count when the work came due.
func (c *Controller) EnterOrAsk(key Key, since uint64) (*Scope, *Request) {
	r, q := c.acquireOrEnqueue(key, since)
	if q != nil {
		return nil, q
	}
	return &Scope{controller: c, key: key, reservation: r}, nil
}

// Enter waits for the request's permit.
func (q *Request) Enter(ctx context.Context) (*Scope, error) {
	r, err := q.wait(ctx)
	if err != nil {
		return nil, err
	}
	return &Scope{controller: q.c, key: q.key, reservation: r}, nil
}

func (s *Scope) Resume(ctx context.Context) error {
	r, err := s.controller.Acquire(ctx, s.key)
	if err != nil {
		return err
	}
	s.reservation = r
	s.started, s.used = time.Time{}, 0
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

// Yield lends the reservation to waiting work once the invocation has used a
// quantum since it got or last lent it, and returns how long readmission took.
// Slices that carry the permit on share that quantum. The owner keeps its VM,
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
	if s.used+elapsed < Quantum {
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
	s.used = 0
	s.started = time.Now()
	return s.started.Sub(start)
}

// Idle marks the segment as waiting for another task, until the returned function
// is called. Awaited work may use its permit meanwhile. The owner never asks for
// the permit back, so it may hold locks and reservations through the wait; until
// the work it let in ends, one segment more than the limit runs.
func (s *Scope) Idle() (busy func()) {
	if s == nil || s.reservation == nil {
		return func() {}
	}
	c := s.controller
	borrowed := s.reservation.borrowed
	waiting := time.Now()
	c.mu.Lock()
	c.standing++
	// A borrower that starts waiting cannot fill a standing slot itself.
	if borrowed {
		c.borrowed--
	}
	c.dispatchLocked()
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.standing--
		if borrowed {
			c.borrowed++
			c.dispatchLocked()
		}
		c.mu.Unlock()
		// The permit was available to other work. Charge neither service
		// nor quantum to this owner for the retry wait. Gate waits are
		// reported separately and do not include this interval.
		s.ExcludeWait(time.Since(waiting))
	}
}

// ExcludeWait removes a stop from the owner's service and quantum without
// lending the reservation or counting the stop as a commit gate wait.
func (s *Scope) ExcludeWait(d time.Duration) {
	if s != nil && !s.started.IsZero() {
		s.started = s.started.Add(d)
	}
}

// AllowCarry lets the next slice end in Carry. The caller must then settle the
// scope with TakeCarried.
func (s *Scope) AllowCarry() { s.mayCarry = true }

// Carry charges the segment that ended and keeps its permit for the next one,
// for a slice that goes on at once. Finish leaves a carried permit alone.
// Without AllowCarry, or while a pause holds new work, it is Finish.
func (s *Scope) Carry() {
	if s == nil || s.reservation == nil {
		return
	}
	if s.mayCarry {
		elapsed := s.elapsed()
		if next := s.reservation.renew(elapsed, time.Duration(s.wait.Load())); next != nil {
			s.reservation, s.carried = next, true
			s.used += elapsed
			s.started = time.Time{}
			s.wait.Store(0)
			return
		}
		s.reservation = nil
		return
	}
	s.Finish()
}

// TakeCarried reports whether the last slice carried its permit over. Its
// caller now owns the permit: Finish returns it uncharged.
func (s *Scope) TakeCarried() bool {
	if s == nil {
		return false
	}
	carried := s.carried
	s.carried, s.mayCarry = false, false
	return carried
}

// For reports whether the scope's permit is charged to key.
func (s *Scope) For(key Key) bool { return s.key == key }

func (s *Scope) elapsed() time.Duration {
	if s.started.IsZero() {
		return 0
	}
	// A coarse platform clock can report zero for a completed tiny slice.
	// Zero is reserved for an unstarted/refunded grant, so retain its floor.
	return max(time.Since(s.started), time.Nanosecond)
}

func (s *Scope) Waited(d time.Duration) {
	if s != nil {
		s.wait.Add(int64(d))
	}
}
func (s *Scope) Finish() {
	if s == nil || s.reservation == nil || s.carried {
		return
	}
	s.reservation.Finish(s.elapsed(), time.Duration(s.wait.Load()))
	s.reservation = nil
}
