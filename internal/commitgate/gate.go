// Package commitgate implements FIFO shared cohorts and exclusive ownership.
package commitgate

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type Mode uint8

const (
	Shared Mode = iota
	Exclusive
)

// Gate state packs slow-path coordination, active shared reader count, and the
// exclusive generation into one atomic word:
//   - bit 0: gateSlowBit — set only under mu while the queue is non-empty or a
//     slow-path acquisition is inspecting/updating state; blocks fast-path CAS.
//   - bits 1..21: active shared reader count (up to 2,097,151 concurrent).
//   - bits 22..63: exclusive generation; bit 22 (gateWriterBit) is odd iff an
//     exclusive grant is active, so ownership and generation move indivisibly.
const (
	gateSlowBit     uint64 = 1 << 0
	gateReaderShift uint   = 1
	gateReaderBits  uint   = 21
	gateReaderUnit  uint64 = 1 << gateReaderShift
	gateReaderMask  uint64 = ((1 << gateReaderBits) - 1) << gateReaderShift
	gateGenShift    uint   = gateReaderShift + gateReaderBits
	gateGenUnit     uint64 = 1 << gateGenShift
	gateWriterBit   uint64 = gateGenUnit
)

// Grant lifecycle states. grantActive is zero so immediate fast-path grants
// need no atomic store at construction.
const (
	grantActive uint32 = iota
	grantQueued
	grantReleased
)

// Gate's zero value is ready for use. It never invokes owner code under mu.
type Gate struct {
	// state packs gateSlowBit, active shared readers, and exclusiveGen.
	state uint64
	// sequence assigns unique nonzero ticket numbers lazily on Grant.Ticket().
	sequence uint64

	mu    sync.Mutex
	queue []*Grant
	// labelOwner is the latest tracked exclusive request granted the gate. Its
	// label names the owner to later tracked requests while it is still the
	// active owner; an untracked owner leaves it stale, and stale means
	// unlabeled.
	labelOwner *Grant
}

// ExclusiveGeneration returns the gate's exclusive generation: odd while an
// exclusive grant is active. Two equal readings mean no exclusive grant was
// taken or released between them.
func (g *Gate) ExclusiveGeneration() uint64 { return atomic.LoadUint64(&g.state) >> gateGenShift }

func (g *Gate) activeReaders() int {
	return int((atomic.LoadUint64(&g.state) & gateReaderMask) >> gateReaderShift)
}

func (g *Gate) hasWriter() bool {
	return atomic.LoadUint64(&g.state)&gateWriterBit != 0
}

// Ahead is what stood in front of a tracked request when it was queued (see
// AcquireTracked): the exclusive owner's label (Holder, with HolderExclusive
// set) or the number of shared owners, and the requests queued before it.
// Depth is the number of queued requests ahead. Of the first maxAheadScan of
// them, the exclusive ones are named by label (the first MaxAheadLabels in
// Exclusive, the rest counted in ExclusiveMore) and the shared ones counted in
// Shared; Unscanned counts those past maxAheadScan. Labels are whatever the
// requesters passed to AcquireTracked (nil for an untracked one); the gate
// only stores them, so naming them costs nothing until the owner renders them.
type Ahead struct {
	HolderExclusive bool
	Holder          any
	SharedOwners    int
	Depth           int
	Exclusive       []any
	ExclusiveMore   int
	Shared          int
	Unscanned       int
}

// maxAheadScan bounds the queued requests an Ahead looks at under the gate's
// mutex, and MaxAheadLabels the exclusive labels it keeps.
const (
	maxAheadScan   = 64
	MaxAheadLabels = 8
)

// Grant is an opaque, single-release capability. Cancellation can withdraw a
// queued request, but cannot revoke a capability already returned to its owner.
//
// Pointer fields come first so GC scans only the first 24 bytes, and state/mode
// pack at the tail keeping Grant in the 48-byte size class.
type Grant struct {
	gate *Gate
	// ready is closed when a queued request is granted; nil for one granted
	// when it arrived, which never waits.
	ready chan struct{}
	// tracked is a tracked request's record; nil for Acquire.
	tracked          *trackedRequest
	ticket           uint64
	queuedSharedWait time.Duration
	state            uint32
	mode             Mode
}

// trackedRequest is AcquireTracked's record of a request: its label, whether
// it had to queue, and for an exclusive request what was in front of it.
type trackedRequest struct {
	label   any
	blocked bool
	ahead   Ahead
	labels  [MaxAheadLabels]any
}

func (g *Gate) Acquire(ctx context.Context, mode Mode) (*Grant, error) {
	if ctx.Done() != nil {
		return g.acquireCancelable(ctx, mode)
	}
	s := atomic.LoadUint64(&g.state)
	if mode == Exclusive {
		if s&(gateSlowBit|gateReaderMask|gateWriterBit) == 0 && atomic.CompareAndSwapUint64(&g.state, s, s+gateGenUnit) {
			return &Grant{gate: g, mode: Exclusive}, nil
		}
		return g.acquireSlow(ctx, Exclusive, nil, false)
	}
	if s&(gateSlowBit|gateWriterBit) == 0 && s&gateReaderMask != gateReaderMask && atomic.CompareAndSwapUint64(&g.state, s, s+gateReaderUnit) {
		return &Grant{gate: g, mode: Shared}, nil
	}
	return g.acquireSharedContended(ctx, false)
}

func (g *Gate) acquireCancelable(ctx context.Context, mode Mode) (*Grant, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if mode == Exclusive {
		s := atomic.LoadUint64(&g.state)
		if s&(gateSlowBit|gateReaderMask|gateWriterBit) == 0 && atomic.CompareAndSwapUint64(&g.state, s, s+gateGenUnit) {
			r := &Grant{gate: g, mode: Exclusive}
			return r.granted(ctx)
		}
		return g.acquireSlow(ctx, Exclusive, nil, true)
	}
	return g.acquireSharedContended(ctx, true)
}

func (g *Gate) acquireSharedContended(ctx context.Context, checkCtx bool) (*Grant, error) {
	for {
		s := atomic.LoadUint64(&g.state)
		if s&(gateSlowBit|gateWriterBit) != 0 || s&gateReaderMask == gateReaderMask {
			return g.acquireSlow(ctx, Shared, nil, checkCtx)
		}
		if atomic.CompareAndSwapUint64(&g.state, s, s+gateReaderUnit) {
			r := &Grant{gate: g, mode: Shared}
			if checkCtx {
				return r.granted(ctx)
			}
			return r, nil
		}
	}
}

// AcquireTracked is Acquire for a request named label that also records
// whether it had to queue (Grant.Blocked) and, when exclusive, what was in
// front of it (Grant.Ahead); while it owns the gate exclusively its label is
// what later tracked requests see as the holder. It costs one allocation and a
// bounded look at the queue that Acquire does not.
func (g *Gate) AcquireTracked(ctx context.Context, mode Mode, label any) (*Grant, error) {
	checkCtx := ctx.Done() != nil
	if checkCtx {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return g.acquireSlow(ctx, mode, &trackedRequest{label: label}, checkCtx)
}

func (g *Gate) acquireSlow(ctx context.Context, mode Mode, tr *trackedRequest, checkCtx bool) (*Grant, error) {
	g.mu.Lock()
	// Setting gateSlowBit freezes g.state against fast-path Acquire and Release
	// until we either clear it after an immediate grant or keep it set for our
	// queued waiter.
	s := atomic.OrUint64(&g.state, gateSlowBit) | gateSlowBit
	r := &Grant{gate: g, mode: mode}
	if tr != nil {
		g.trackLocked(r, tr, s)
	}
	// Nothing owns the gate exclusively and nothing is queued, and an
	// exclusive request also finds no shared owners: dispatchLocked would grant
	// r at once, so grant it without the channel, the queue slot and the select.
	if s&gateWriterBit == 0 && len(g.queue) == 0 && (s&gateReaderMask == 0 || mode == Shared && s&gateReaderMask != gateReaderMask) {
		g.grantImmediateLocked(r)
		atomic.AndUint64(&g.state, ^gateSlowBit)
		g.mu.Unlock()
		if checkCtx {
			return r.granted(ctx)
		}
		return r, nil
	}
	var waitStart time.Time
	if mode == Shared && tr == nil {
		waitStart = time.Now()
	}
	atomic.StoreUint32(&r.state, grantQueued)
	r.ready = make(chan struct{})
	g.queue = append(g.queue, r)
	g.dispatchLocked()
	g.mu.Unlock()
	select {
	case <-r.ready:
		if !waitStart.IsZero() {
			r.queuedSharedWait = time.Since(waitStart)
		}
		if checkCtx {
			return r.granted(ctx)
		}
		return r, nil
	case <-ctx.Done():
		g.mu.Lock()
		if atomic.CompareAndSwapUint32(&r.state, grantActive, grantReleased) {
			g.releaseHeldLocked(r)
		} else {
			atomic.StoreUint32(&r.state, grantReleased)
			for i, q := range g.queue {
				if q == r {
					g.queue = slices.Delete(g.queue, i, i+1)
					break
				}
			}
			g.dispatchLocked()
		}
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

// granted returns r, now active, unless ctx was cancelled meanwhile; then it
// releases r and returns ctx's error.
func (r *Grant) granted(ctx context.Context) (*Grant, error) {
	if err := ctx.Err(); err != nil {
		r.Release()
		return nil, err
	}
	return r, nil
}

// trackLocked fills tr for r as the gate stands before r is queued. A shared
// request is held back only by an exclusive owner or by a queue, whose head is
// then exclusive; an exclusive one also by shared owners.
func (g *Gate) trackLocked(r *Grant, tr *trackedRequest, s uint64) {
	r.tracked = tr
	writer := s&gateWriterBit != 0
	readers := int((s & gateReaderMask) >> gateReaderShift)
	tr.blocked = writer || len(g.queue) > 0 || (r.mode == Exclusive && readers > 0) || s&gateReaderMask == gateReaderMask
	if r.mode != Exclusive {
		return
	}
	a := &tr.ahead
	a.HolderExclusive, a.SharedOwners, a.Depth = writer, readers, len(g.queue)
	if o := g.labelOwner; writer && o != nil && atomic.LoadUint32(&o.state) == grantActive && o.mode == Exclusive {
		a.Holder = o.tracked.label
	}
	scan := g.queue
	if len(scan) > maxAheadScan {
		a.Unscanned = len(scan) - maxAheadScan
		scan = scan[:maxAheadScan]
	}
	n := 0
	for _, q := range scan {
		switch {
		case q.mode != Exclusive:
			a.Shared++
		case n == MaxAheadLabels:
			a.ExclusiveMore++
		default:
			var label any
			if q.tracked != nil {
				label = q.tracked.label
			}
			tr.labels[n] = label
			n++
		}
	}
	a.Exclusive = tr.labels[:n:n]
}

func (g *Gate) dispatchLocked() {
	if len(g.queue) == 0 {
		if atomic.LoadUint64(&g.state)&gateSlowBit != 0 {
			atomic.AndUint64(&g.state, ^gateSlowBit)
		}
		return
	}
	s := atomic.LoadUint64(&g.state)
	if s&gateWriterBit != 0 {
		return
	}
	for len(g.queue) > 0 {
		r := g.queue[0]
		if s&gateReaderMask == gateReaderMask || r.mode == Exclusive && s&gateReaderMask != 0 {
			return
		}
		g.queue[0] = nil
		g.queue = g.queue[1:]
		s = g.grantQueuedLocked(r)
		close(r.ready)
		if s&gateWriterBit != 0 {
			break
		}
	}
	if len(g.queue) == 0 && atomic.LoadUint64(&g.state)&gateSlowBit != 0 {
		atomic.AndUint64(&g.state, ^gateSlowBit)
	}
}

// grantImmediateLocked makes an unqueued grant (already in grantActive) an owner.
func (g *Gate) grantImmediateLocked(r *Grant) {
	if r.mode == Exclusive {
		atomic.AddUint64(&g.state, gateGenUnit)
		if r.tracked != nil {
			g.labelOwner = r
		}
	} else {
		atomic.AddUint64(&g.state, gateReaderUnit)
	}
}

// grantQueuedLocked makes a queued grant an owner and returns the updated state.
func (g *Gate) grantQueuedLocked(r *Grant) uint64 {
	atomic.StoreUint32(&r.state, grantActive)
	if r.mode == Exclusive {
		if r.tracked != nil {
			g.labelOwner = r
		}
		return atomic.AddUint64(&g.state, gateGenUnit)
	}
	return atomic.AddUint64(&g.state, gateReaderUnit)
}

func (g *Gate) releaseHeldLocked(r *Grant) {
	if r.mode == Exclusive && g.labelOwner == r {
		g.labelOwner = nil
	}
	g.releaseModeLocked(r.mode)
}

func (g *Gate) releaseModeLocked(mode Mode) {
	if len(g.queue) > 0 && atomic.LoadUint64(&g.state)&gateSlowBit == 0 {
		atomic.OrUint64(&g.state, gateSlowBit)
	}
	if mode == Exclusive {
		atomic.AddUint64(&g.state, gateGenUnit)
	} else {
		atomic.AddUint64(&g.state, ^uint64(gateReaderUnit-1))
	}
	g.dispatchLocked()
}

func (r *Grant) releaseSlow(committed bool) bool {
	g := r.gate
	if !committed {
		// Tracked exclusive grants release under mu so labelOwner and
		// gateWriterBit clear atomically with respect to AcquireTracked.
		g.mu.Lock()
		if !atomic.CompareAndSwapUint32(&r.state, grantActive, grantReleased) {
			g.mu.Unlock()
			return false
		}
		g.releaseHeldLocked(r)
		g.mu.Unlock()
		return true
	}
	if r.mode == Shared {
		for {
			s := atomic.LoadUint64(&g.state)
			if s&gateSlowBit != 0 {
				break
			}
			if atomic.CompareAndSwapUint64(&g.state, s, s-gateReaderUnit) {
				return true
			}
		}
	}
	g.mu.Lock()
	g.releaseModeLocked(r.mode)
	g.mu.Unlock()
	return true
}

func (r *Grant) Release() bool {
	if r.tracked != nil && r.mode == Exclusive {
		return r.releaseSlow(false)
	}
	if !atomic.CompareAndSwapUint32(&r.state, grantActive, grantReleased) {
		return false
	}
	g := r.gate
	s := atomic.LoadUint64(&g.state)
	if s&gateSlowBit == 0 {
		if r.mode == Exclusive {
			if atomic.CompareAndSwapUint64(&g.state, s, s+gateGenUnit) {
				return true
			}
		} else if atomic.CompareAndSwapUint64(&g.state, s, s-gateReaderUnit) {
			return true
		}
	}
	return r.releaseSlow(true)
}

// Blocked reports whether a tracked request had to queue: it was not granted
// at once when it arrived. It is false for an untracked one.
func (r *Grant) Blocked() bool { return r.tracked != nil && r.tracked.blocked }

// QueuedSharedWait is the time an untracked shared grant spent acquiring
// ownership after it had to queue. An immediately granted request has no wait.
func (r *Grant) QueuedSharedWait() time.Duration { return r.queuedSharedWait }

// Ahead reports what was in front of a tracked exclusive request when it was
// queued; it is empty for any other.
func (r *Grant) Ahead() Ahead {
	if r.tracked == nil {
		return Ahead{}
	}
	return r.tracked.ahead
}

func (r *Grant) Ticket() uint64 {
	if t := atomic.LoadUint64(&r.ticket); t != 0 {
		return t
	}
	t := atomic.AddUint64(&r.gate.sequence, 1)
	if atomic.CompareAndSwapUint64(&r.ticket, 0, t) {
		return t
	}
	return atomic.LoadUint64(&r.ticket)
}

func (r *Grant) Owns(g *Gate, mode Mode) bool {
	return r.gate == g && r.mode == mode && atomic.LoadUint32(&r.state) == grantActive
}
func (g *Gate) Queued() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.queue) }
