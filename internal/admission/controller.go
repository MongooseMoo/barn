// Package admission bounds execution occupancy and shares service between
// principals. It does not own VM state, worker goroutines, or commit gates.
package admission

import (
	"container/heap"
	"context"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Quantum is how long a root invocation keeps its reservation while another
// request waits. MOO slices are cooperative and can run for seconds; without a
// quantum a single-slot controller serializes every player behind them.
const Quantum = 10 * time.Millisecond

type Class uint8

const (
	Input Class = iota
	Background
)

type Group uint8

const (
	User Group = iota
	Anonymous
	System
)

type Key struct {
	Principal int64
	Group     Group
	Class     Class
	// Command marks Background-class work that someone is waiting on at a
	// connection: the continuation of a player's command after it suspended,
	// or a system entry such as a login hook. It is charged as Background but
	// a pause treats it like Input.
	Command bool
}
type identity struct {
	principal int64
	group     Group
}

func (k Key) identity() identity { return identity{k.Principal, k.Group} }

// awaited reports whether a player waits for this work at a connection.
func (k Key) awaited() bool { return k.Class == Input || k.Command }

// drainsFirst reports whether a pause holds this work from its start and waits
// for it before holding anything else (see Pause).
func (k Key) drainsFirst() bool { return k.Class == Background && !k.Command }

type Options struct {
	Limit, PrincipalLimit                                        int
	InputWeight, BackgroundWeight, AnonymousWeight, SystemWeight int
}
type ledger struct {
	settled, reserved float64
	last              uint64
}
type principal struct {
	ledger
	id      identity
	index   int // position in the active slice or idle debt heap, or -1
	classes [2]ledger
	// input is the service of the principal's Input alone and awaited that of all
	// its awaited work, on the scale of the principal's own ledger. awaiting
	// counts the active and queued requests for awaited work. See rankOf.
	input, awaited           ledger
	awaiting, awaitedActive  int
	estimate                 [2]time.Duration
	active, queued           int
	classActive, classQueued [2]int
	classWatermark           float64
	// turns splits background service between tasks starting a slice and
	// slices that used up a quantum. Several long loops would otherwise make
	// each short task wait for every loop's quantum, one after another.
	turns [2]turn
	// lastOther is the last grant to work that nobody awaits. See lastOf.
	lastOther uint64
	// overrun is the recent share of its background tasks that outlasted
	// their first quantum.
	overrun float64
}

// rankOf is the ledger a request competes with against other principals.
// Unawaited work answers for all of the principal's service, and the rest of a
// suspended command for awaited work, so it does not wait out the debt of
// background work that the player owns. Input answers only for Input: Command
// also marks tasks that a suspended command waits for, which can run for
// seconds, and a new command does not wait those out either.
func (p *principal) rankOf(key Key) ledger {
	switch {
	case key.Class == Input:
		return p.input
	case key.Command:
		return p.awaited
	}
	return p.ledger
}

// lastOf is the last grant to the principal's awaited or to its other work,
// whichever key is. Turns for its commands do not make its other work wait
// longer for a periodic turn.
func (p *principal) lastOf(key Key) uint64 {
	if key.awaited() {
		return p.awaited.last
	}
	return p.lastOther
}

// finishesFirst reports whether p's paused segments go on before it starts more
// tasks. Sharing the slot lets short tasks pass long ones, but a task that is
// itself long only becomes one more open transaction.
func (p *principal) finishesFirst() bool { return p.overrun > 0.5 }

// before orders two of p's requests of one class; false keeps the earlier one.
func (p *principal) before(q, b *Request) bool {
	if q.key.Command == b.key.Command && q.resume && b.resume {
		// Of one principal's paused segments the first begun goes on. Each
		// keeps its transaction open, so taking turns would let whichever
		// commits first void the work of the others.
		return q.began < b.began
	}
	if q.key.Class != Background {
		return false
	}
	// Within one background queue, give the work a player is
	// waiting for the next turn, including after a quantum.
	if q.key.Command != b.key.Command {
		return q.key.Command
	}
	if q.resume == b.resume {
		return false
	}
	if p.finishesFirst() {
		return q.resume
	}
	return p.turns[turnOf(q.resume)].service < p.turns[turnOf(b.resume)].service
}

func (p *principal) noteFirstQuantum(outlasted bool) {
	const weight = 1.0 / 8
	p.overrun -= p.overrun * weight
	if outlasted {
		p.overrun += weight
	}
}

type turn struct {
	service time.Duration
	waiting int
	running int
}

func turnOf(resume bool) int {
	if resume {
		return 1
	}
	return 0
}

// startTurnLocked readies one side for new work. A side that had none earns
// no credit for that time.
func (p *principal) startTurnLocked(side int) *turn {
	t := &p.turns[side]
	if t.waiting+t.running == 0 {
		t.service = max(t.service, p.turns[1-side].service)
	}
	return t
}

// idleDebt contains only idle principals whose service exceeds the watermark.
// The lowest debt is reclaimed first as the watermark advances.
type idleDebt []*principal

func (d idleDebt) Len() int           { return len(d) }
func (d idleDebt) Less(i, j int) bool { return d[i].settled < d[j].settled }
func (d idleDebt) Swap(i, j int) {
	d[i], d[j] = d[j], d[i]
	d[i].index, d[j].index = i, j
}
func (d *idleDebt) Push(value any) {
	p := value.(*principal)
	p.index = len(*d)
	*d = append(*d, p)
}
func (d *idleDebt) Pop() any {
	last := len(*d) - 1
	p := (*d)[last]
	(*d)[last] = nil
	*d = (*d)[:last]
	p.index = -1
	return p
}

type Controller struct {
	mu                             sync.Mutex
	options                        Options
	principals                     map[identity]*principal
	activePrincipals               []*principal
	idleDebt                       idleDebt
	recentPrincipal                *principal // single covered ledger retained for reuse
	queue                          []*Request
	active                         int
	standing                       int // active segments that wait for another task
	borrowed                       int // awaited segments granted in place of standing ones
	preempted                      int // yielded segments awaiting readmission
	background                     int // active and preempted segments that drain first
	paused                         int
	inputHeld                      int // pausers whose first drain is over
	waiting                        atomic.Int32
	grants                         atomic.Uint64 // sequence, for Grants
	preemptions                    uint64
	idle                           chan struct{}
	backgroundIdle                 chan struct{}
	sequence                       uint64
	lastAged, aged, maxBypass      uint64
	watermark                      float64
	service, gateWait, maintenance time.Duration
}
type Request struct {
	c       *Controller
	key     Key
	ready   chan *Reservation
	queued  bool
	atGrant uint64
	since   uint64 // the grant count when the work came due, for the turn old work gets
	resume  bool   // readmits a preempted segment; granted even while paused
	began   uint64 // for a resume, the sequence of the invocation's first grant
}
type Reservation struct {
	c                   *Controller
	key                 Key
	estimate            time.Duration
	weight, classWeight float64
	resume              bool
	began, since        uint64
	borrowed            bool
	finished            bool
}
type Stats struct {
	Active, Queued, Preempted      int
	Preemptions                    uint64
	AgedGrants, MaxBypass          uint64
	Service, GateWait, Maintenance time.Duration
}

func New(o Options) *Controller {
	if o.Limit <= 0 {
		o.Limit = 1
	}
	if o.PrincipalLimit <= 0 {
		o.PrincipalLimit = o.Limit
	}
	if o.InputWeight <= 0 {
		o.InputWeight = 3
	}
	if o.BackgroundWeight <= 0 {
		o.BackgroundWeight = 1
	}
	if o.AnonymousWeight <= 0 {
		o.AnonymousWeight = 1
	}
	if o.SystemWeight <= 0 {
		o.SystemWeight = 1
	}
	idle := make(chan struct{})
	close(idle)
	return &Controller{options: o, principals: make(map[identity]*principal), idle: idle, backgroundIdle: idle}
}

// Pause excludes new owners and drains existing reservations, including
// preempted segments, which it readmits so they can reach a real boundary.
// Callers must not own a reservation or run admission-taking hooks until the
// returned resume.
//
// The drain has two steps. Background slices are cooperative and can run for
// seconds, so while they drain only new Background work is held: Input and
// Command work is still admitted, and a player's command does not wait out
// another task's slice. Once no such Background segment is in flight,
// everything is held and the pause waits for what is left.
// Several maintenance callers can pause concurrently; only the last resumes.
func (c *Controller) Pause(ctx context.Context) (func(), error) {
	c.mu.Lock()
	c.paused++
	drained := c.backgroundIdle
	c.mu.Unlock()
	holdsInput := false
	var once sync.Once
	resume := func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.paused--
			if holdsInput {
				c.inputHeld--
			}
			c.dispatchLocked()
		})
	}
	select {
	case <-drained:
	case <-ctx.Done():
		resume()
		return nil, ctx.Err()
	}
	c.mu.Lock()
	c.inputHeld++
	holdsInput = true
	idle := c.idle
	c.mu.Unlock()
	select {
	case <-idle:
		if err := ctx.Err(); err != nil {
			resume()
			return nil, err
		}
		return resume, nil
	case <-ctx.Done():
		resume()
		return nil, ctx.Err()
	}
}

func (c *Controller) Enqueue(key Key) *Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	q := c.enqueueLocked(key, false)
	c.dispatchLocked()
	return q
}
func (c *Controller) enqueueLocked(key Key, resume bool) *Request {
	p := c.activatePrincipalLocked(key, c.principals[key.identity()])
	p.queued++
	p.classQueued[key.Class]++
	if key.awaited() {
		p.awaiting++
	}
	if key.Class == Background {
		p.startTurnLocked(turnOf(resume)).waiting++
	}
	q := &Request{c: c, key: key, ready: make(chan *Reservation, 1), queued: true, resume: resume, atGrant: c.sequence, since: c.sequence}
	c.queue = append(c.queue, q)
	c.waiting.Store(int32(len(c.queue)))
	return q
}

func (c *Controller) activatePrincipalLocked(key Key, p *principal) *principal {
	if p == nil {
		id := key.identity()
		p = &principal{id: id, index: -1, estimate: [2]time.Duration{time.Millisecond, time.Millisecond}}
		c.principals[id] = p
	}
	if p.active+p.queued == 0 {
		if c.recentPrincipal == p {
			c.recentPrincipal = nil
		}
		if p.index >= 0 {
			heap.Remove(&c.idleDebt, p.index)
		}
		p.index = len(c.activePrincipals)
		c.activePrincipals = append(c.activePrincipals, p)
		p.settled = max(p.settled, c.watermark)
	}
	cl := key.Class
	if p.classActive[cl]+p.classQueued[cl] == 0 {
		p.classes[cl].settled = max(p.classes[cl].settled, p.classWatermark)
		if cl == Input {
			p.input.settled = max(p.input.settled, c.watermark)
		}
	}
	if key.awaited() {
		c.beginAwaitedLocked(p)
	}
	return p
}

// beginAwaitedLocked readies p for awaited work. A principal that had none earns
// no credit for that time.
func (c *Controller) beginAwaitedLocked(p *principal) {
	if p.awaiting == 0 {
		p.awaited.settled = max(p.awaited.settled, c.watermark)
	}
}

func (c *Controller) retirePrincipalLocked(p *principal, completed bool) {
	if p.active+p.queued != 0 {
		return
	}
	last := len(c.activePrincipals) - 1
	moved := c.activePrincipals[last]
	c.activePrincipals[p.index] = moved
	moved.index = p.index
	c.activePrincipals[last] = nil
	c.activePrincipals = c.activePrincipals[:last]
	p.index = -1

	if p.settled > c.watermark {
		heap.Push(&c.idleDebt, p)
		return
	}
	if !completed {
		delete(c.principals, p.id)
		return
	}
	// Keep the last completed ledger's estimates and avoid re-inserting it
	// for the next request from the same principal.
	if c.recentPrincipal != nil {
		delete(c.principals, c.recentPrincipal.id)
	}
	c.recentPrincipal = p
}

func (q *Request) Ready() <-chan *Reservation { return q.ready }

// Promote gives a request that has not been granted a command's priority.
func (q *Request) Promote() {
	q.c.mu.Lock()
	defer q.c.mu.Unlock()
	if q.queued && !q.key.Command {
		p := q.c.principals[q.key.identity()]
		if !q.key.awaited() {
			q.c.beginAwaitedLocked(p)
			p.awaiting++
		}
		q.key.Command = true
		q.c.dispatchLocked()
	}
}

// Cancel only removes an ungranted request. A grant belongs to its recipient;
// cancellation of its originating context cannot revoke a running invocation.
func (q *Request) Cancel() bool {
	c := q.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if !q.queued {
		return false
	}
	for i, r := range c.queue {
		if r == q {
			c.queue = slices.Delete(c.queue, i, i+1)
			break
		}
	}
	c.waiting.Store(int32(len(c.queue)))
	q.queued = false
	p := c.principals[q.key.identity()]
	p.queued--
	p.classQueued[q.key.Class]--
	if q.key.awaited() {
		p.awaiting--
	}
	if q.key.Class == Background {
		p.turns[turnOf(q.resume)].waiting--
	}
	c.retirePrincipalLocked(p, false)
	c.dispatchLocked()
	return true
}
func (c *Controller) Acquire(ctx context.Context, key Key) (*Reservation, error) {
	return c.acquireSince(ctx, key, c.Grants())
}

// acquireSince is Acquire for work that came due when Grants was since.
func (c *Controller) acquireSince(ctx context.Context, key Key, since uint64) (*Reservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r, q := c.acquireOrEnqueue(key, since)
	if q != nil {
		return q.wait(ctx)
	}
	if err := ctx.Err(); err != nil {
		r.Finish(0, 0)
		return nil, err
	}
	return r, nil
}

// wait returns the request's grant. Canceled, it withdraws the request, or
// hands back a grant that was already made.
func (q *Request) wait(ctx context.Context) (*Reservation, error) {
	select {
	case r := <-q.ready:
		if err := ctx.Err(); err != nil {
			r.Finish(0, 0)
			return nil, err
		}
		return r, nil
	case <-ctx.Done():
		if !q.Cancel() {
			(<-q.ready).Finish(0, 0)
		}
		return nil, ctx.Err()
	}
}

func (c *Controller) acquireOrEnqueue(key Key, since uint64) (*Reservation, *Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.tryGrantLocked(key); r != nil {
		return r, nil
	}
	q := c.enqueueLocked(key, false)
	q.since = min(q.since, since)
	c.dispatchLocked()
	return nil, q
}

// An existing queue cannot contain an eligible request while capacity
// remains: every release and pause transition dispatches under this mutex.
func (c *Controller) tryGrantLocked(key Key) *Reservation {
	if !c.heldLocked(key, false) {
		p := c.principals[key.identity()]
		if p == nil || p.active < c.options.PrincipalLimit {
			p = c.activatePrincipalLocked(key, p)
			return c.grantLocked(key, p, false)
		}
	}
	return nil
}

func (c *Controller) pauseHoldsLocked(key Key, resume bool) bool {
	// A pause holds new Background work at once, and new Input only
	// after the Background drain (see Pause).
	return c.paused != 0 && !resume && (key.drainsFirst() || c.inputHeld != 0)
}

// freeLocked reports ordinary capacity. A borrower occupies its lender's
// slot, not the next ordinary slot to be released. Once a lender resumes,
// its borrower counts against the limit until a slot becomes available.
func (c *Controller) freeLocked() bool {
	return c.active-min(c.standing, c.borrowed) < c.options.Limit
}

// heldLocked reports whether a request may not have a permit now, whatever its
// principal. A permit whose owner waits for another task serves awaited work.
// Other work would only become one more open transaction.
func (c *Controller) heldLocked(key Key, resume bool) bool {
	room := c.freeLocked() || key.awaited() && c.active-c.standing < c.options.Limit
	return !room || c.pauseHoldsLocked(key, resume)
}

func less(a, b ledger) bool {
	av, bv := a.settled+a.reserved, b.settled+b.reserved
	return av < bv || av == bv && a.last < b.last
}

// shareWithBackgroundLocked gives a principal's Background its weighted part
// of the principal's turns. Once the principal has won a turn, only its
// own class ledgers decide how to spend it. Comparing principals again here
// starves deliveries as other players' commands accumulate service.
func (c *Controller) shareWithBackgroundLocked(chosen int) int {
	input := c.queue[chosen]
	p := c.principals[input.key.identity()]
	if input.key.Class != Input || p.classQueued[Background] == 0 || !less(p.classes[Background], p.classes[Input]) {
		return chosen
	}
	best := -1
	for i, q := range c.queue {
		if q.key.Class != Background || q.key.identity() != p.id || c.heldLocked(q.key, q.resume) {
			continue
		}
		if best < 0 || p.before(q, c.queue[best]) {
			best = i
		}
	}
	if best < 0 {
		return chosen
	}
	return best
}

// overdueLocked reports whether q may have a periodic turn: a pool width of
// grants went by since it came due and since the last grant to work like it.
// Background work that has had its weighted part is not overdue while its
// principal's Input waits.
func (c *Controller) overdueLocked(q *Request, p *principal) bool {
	if !q.key.awaited() && p.classQueued[Input] != 0 && less(p.classes[Input], p.classes[Background]) {
		return false
	}
	width, last := uint64(c.options.Limit), p.lastOf(q.key)
	return c.sequence >= q.since && c.sequence-q.since >= width && c.sequence >= last && c.sequence-last >= width
}
func (c *Controller) dispatchLocked() {
	for c.active-c.standing < c.options.Limit {
		best := -1
		// A VM can keep a pool worker while lending its permit. Service
		// debt from one long slice can otherwise strand it behind thousands
		// of short inputs. Periodically give the oldest eligible principal
		// a turn, retaining its debt and the weighted choice of class.
		width := uint64(c.options.Limit)
		// Under sustained contention, give one bounded periodic turn per pool
		// width of grants to the oldest continuously eligible principal that
		// has been bypassed for at least one width, rotating ties by its last
		// grant and choosing the oldest eligible request of the class whose
		// turn it is.
		var aged *principal
		var oldest, agedLast uint64
		if c.sequence-c.lastAged >= width {
			for _, q := range c.queue {
				p := c.principals[q.key.identity()]
				if c.overdueLocked(q, p) && p.active < c.options.PrincipalLimit && !c.heldLocked(q.key, q.resume) {
					// A queue can hold thousands of old forks. Service since
					// they came due ends the principal's previous wait.
					since := max(q.since, p.lastOf(q.key))
					if aged == nil || since < oldest || (since == oldest && p.last < agedLast) {
						aged, oldest, agedLast = p, since, p.last
					}
				}
			}
		}
		for i, q := range c.queue {
			if c.heldLocked(q.key, q.resume) {
				continue
			}
			p := c.principals[q.key.identity()]
			if p.active >= c.options.PrincipalLimit || aged != nil && (p != aged || !c.overdueLocked(q, p)) {
				continue
			}
			if best < 0 {
				best = i
				continue
			}
			b := c.queue[best]
			if aged != nil {
				// A player's own background work can use up the principal's
				// service. Its commands still get their weighted part of these
				// turns instead of waiting out that older backlog.
				if q.key.Class != b.key.Class {
					if less(p.classes[q.key.Class], p.classes[b.key.Class]) {
						best = i
					}
					continue
				}
				// For a principal whose tasks mostly outlast a quantum, finish
				// its already-open paused segments before starting more long
				// transactions that would pile up open snapshots and retries.
				if p.finishesFirst() && q.resume != b.resume {
					if q.resume {
						best = i
					}
					continue
				}
				if q.resume && b.resume && q.key.Class == b.key.Class && q.key.Command == b.key.Command {
					if q.began < b.began {
						best = i
					}
					continue
				}
				if q.since != b.since {
					if q.since < b.since {
						best = i
					}
				} else if q.atGrant < b.atGrant {
					best = i
				}
				continue
			}
			bp := c.principals[b.key.identity()]
			if p == bp && q.key.Class == b.key.Class {
				if p.before(q, b) {
					best = i
				}
				continue
			}
			if p != bp {
				if less(p.rankOf(q.key), bp.rankOf(b.key)) {
					best = i
				}
			} else if q.key.Class < b.key.Class {
				best = i
			}
		}
		if best < 0 {
			return
		}
		if aged == nil {
			best = c.shareWithBackgroundLocked(best)
		}
		q := c.queue[best]
		c.maxBypass = max(c.maxBypass, c.sequence-q.atGrant)
		if aged != nil {
			c.lastAged = c.sequence
			c.aged++
		}
		c.queue = slices.Delete(c.queue, best, best+1)
		c.waiting.Store(int32(len(c.queue)))
		q.queued = false
		p := c.principals[q.key.identity()]
		p.queued--
		p.classQueued[q.key.Class]--
		if q.key.awaited() {
			p.awaiting--
		}
		if q.key.Class == Background {
			p.turns[turnOf(q.resume)].waiting--
		}
		r := c.grantLocked(q.key, p, q.resume)
		r.since = q.since
		if q.resume {
			r.began = q.began
		}
		q.ready <- r
	}
}

func (c *Controller) grantLocked(key Key, p *principal, resume bool) *Reservation {
	cl := key.Class
	w := 1.0
	if key.Group == Anonymous {
		w = float64(c.options.AnonymousWeight)
	}
	if key.Group == System {
		w = float64(c.options.SystemWeight)
	}
	cw := float64(c.options.InputWeight)
	if cl == Background {
		cw = float64(c.options.BackgroundWeight)
	}
	r := &Reservation{c: c, key: key, estimate: p.estimate[cl], weight: w, classWeight: cw, resume: resume}
	if key.awaited() && !c.freeLocked() {
		r.borrowed = true
		c.borrowed++
	}
	p.reserved += float64(r.estimate) / w
	p.classes[cl].reserved += float64(r.estimate) / cw
	c.sequence++
	c.grants.Store(c.sequence)
	p.last = c.sequence
	p.classes[cl].last = c.sequence
	if cl == Input {
		p.input.reserved += float64(r.estimate) / w
		p.input.last = c.sequence
	}
	if key.awaited() {
		p.awaited.reserved += float64(r.estimate) / w
		p.awaited.last = c.sequence
		p.awaiting++
		p.awaitedActive++
	} else {
		p.lastOther = c.sequence
	}
	r.began, r.since = c.sequence, c.sequence
	p.active++
	p.classActive[cl]++
	if cl == Background {
		p.startTurnLocked(turnOf(resume)).running++
	}
	if c.active+c.preempted == 0 {
		c.idle = make(chan struct{})
	}
	if resume {
		c.preempted--
	} else if key.drainsFirst() {
		// A readmitted segment was counted when it first started.
		if c.background == 0 {
			c.backgroundIdle = make(chan struct{})
		}
		c.background++
	}
	c.active++
	return r
}

// Grants is how many grants have been made, the clock by which work ages.
func (c *Controller) Grants() uint64 { return c.grants.Load() }

// Limit returns the controller's concurrency limit (pool width).
func (c *Controller) Limit() int { return c.options.Limit }

// AgedOrder returns the indices of candidates eligible for a bounded periodic
// turn (waited at least Limit grants since due and since their principal's
// last grant, with at least Limit grants since lastAged), ordered by longest
// continuous wait and rotating ties by each principal's last grant.
func (c *Controller) AgedOrder(keys []Key, dues []uint64, lastAged uint64) []int {
	if len(keys) == 0 {
		return nil
	}
	width := uint64(c.options.Limit)
	type candidate struct {
		idx  int
		due  uint64
		last uint64
	}
	c.mu.Lock()
	if c.sequence < lastAged || c.sequence-lastAged < width {
		c.mu.Unlock()
		return nil
	}
	var out []candidate
	for i, key := range keys {
		due := dues[i]
		if c.sequence < due || c.sequence-due < width {
			continue
		}
		if c.pauseHoldsLocked(key, false) {
			continue
		}
		var pLast uint64
		if p := c.principals[key.identity()]; p != nil {
			if p.active >= c.options.PrincipalLimit || p.queued > 0 {
				continue
			}
			pLast = p.lastOf(key)
		}
		if c.sequence < pLast || c.sequence-pLast < width {
			continue
		}
		out = append(out, candidate{idx: i, due: max(due, pLast), last: pLast})
	}
	c.mu.Unlock()
	if len(out) == 0 {
		return nil
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].due != out[j].due {
			return out[i].due < out[j].due
		}
		return out[i].last < out[j].last
	})
	order := make([]int, len(out))
	for i, cand := range out {
		order[i] = cand.idx
	}
	return order
}

// PrincipalService is the service charged to key's principal.
func (c *Controller) PrincipalService(key Key) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p := c.principals[key.identity()]; p != nil {
		return time.Duration(p.settled)
	}
	return 0
}

// Free reports whether a permit is available to new work.
func (c *Controller) Free() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.freeLocked() && c.paused == 0
}

// Finish replaces the dispatch estimate with measured execution occupancy.
// Gate wait is retained separately. A zero elapsed duration cancels an unstarted
// grant without service charge. Only the invocation owner calls Finish.
func (r *Reservation) Finish(elapsed, gateWait time.Duration) {
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	r.finishLocked(elapsed, gateWait)
	r.c.dispatchLocked()
}

func (r *Reservation) finishLocked(elapsed, gateWait time.Duration) {
	if !r.finished && !r.resume && r.key.Class == Background && elapsed > 0 {
		r.c.principals[r.key.identity()].noteFirstQuantum(false)
	}
	r.settleLocked(elapsed, gateWait)
}

// renew is Finish followed by a new grant for the same key that no waiting
// request can take first. It returns nil when a pause holds the key.
func (r *Reservation) renew(elapsed, gateWait time.Duration) *Reservation {
	c := r.c
	c.mu.Lock()
	defer c.mu.Unlock()
	r.finishLocked(elapsed, gateWait)
	if c.pauseHoldsLocked(r.key, false) {
		c.dispatchLocked()
		return nil
	}
	return c.grantLocked(r.key, c.activatePrincipalLocked(r.key, c.principals[r.key.identity()]), false)
}

// preempt settles the owner's segment and queues its readmission atomically,
// so a concurrent Pause can never observe the in-flight invocation as idle.
func (r *Reservation) preempt(elapsed, gateWait time.Duration) *Request {
	c := r.c
	c.mu.Lock()
	defer c.mu.Unlock()
	c.preempted++
	c.preemptions++
	q := c.enqueueLocked(r.key, true)
	q.began = r.began
	if !r.resume && r.key.Class == Background {
		c.principals[r.key.identity()].noteFirstQuantum(true)
	}
	if r.key.drainsFirst() && !r.finished {
		c.background++ // still in flight: cancels the settlement's decrement
	}
	r.settleLocked(elapsed, gateWait)
	c.dispatchLocked()
	return q
}

func (r *Reservation) settleLocked(elapsed, gateWait time.Duration) {
	c := r.c
	if r.finished {
		return
	}
	r.finished = true
	p := c.principals[r.key.identity()]
	cl := r.key.Class
	p.reserved -= float64(r.estimate) / r.weight
	p.classes[cl].reserved -= float64(r.estimate) / r.classWeight
	p.active--
	p.classActive[cl]--
	if p.active == 0 {
		p.reserved = 0
	}
	if cl == Input {
		p.input.reserved -= float64(r.estimate) / r.weight
	}
	if r.key.awaited() {
		p.awaited.reserved -= float64(r.estimate) / r.weight
		p.awaiting--
		p.awaitedActive--
		if p.awaitedActive == 0 {
			p.awaited.reserved = 0
		}
	}
	if p.classActive[cl] == 0 {
		p.classes[cl].reserved = 0
		if cl == Input {
			p.input.reserved = 0
		}
	}
	c.active--
	if r.borrowed {
		c.borrowed--
	}
	if c.active+c.preempted == 0 {
		close(c.idle)
	}
	if r.key.drainsFirst() {
		c.background--
		if c.background == 0 {
			close(c.backgroundIdle)
		}
	}
	gateWait = min(max(gateWait, 0), elapsed)
	service := max(elapsed-gateWait, 0)
	if elapsed > 0 {
		service = max(service, time.Microsecond)
	}
	c.service += service
	c.gateWait += gateWait
	p.settled += float64(service) / r.weight
	p.classes[cl].settled += float64(service) / r.classWeight
	if cl == Input {
		p.input.settled += float64(service) / r.weight
	}
	if r.key.awaited() {
		p.awaited.settled += float64(service) / r.weight
	}
	if cl == Background {
		t := &p.turns[turnOf(r.resume)]
		t.service += service
		t.running--
	}
	if service > 0 {
		p.estimate[cl] = min(max((7*p.estimate[cl]+service)/8, time.Microsecond), 100*time.Millisecond)
	}
	minimum := p.settled
	for _, other := range c.activePrincipals {
		minimum = min(minimum, other.settled)
	}
	c.watermark = max(c.watermark, minimum)
	classMin := p.classes[cl].settled
	for i := range p.classes {
		if p.classActive[i]+p.classQueued[i] > 0 {
			classMin = min(classMin, p.classes[i].settled)
		}
	}
	p.classWatermark = max(p.classWatermark, classMin)
	c.retirePrincipalLocked(p, true)
	for len(c.idleDebt) != 0 && c.idleDebt[0].settled <= c.watermark {
		covered := heap.Pop(&c.idleDebt).(*principal)
		delete(c.principals, covered.id)
	}
}
func (r *Reservation) Active() bool { r.c.mu.Lock(); defer r.c.mu.Unlock(); return !r.finished }
func (c *Controller) Snapshot() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Stats{Active: c.active, Queued: len(c.queue), Preempted: c.preempted, Preemptions: c.preemptions,
		AgedGrants: c.aged, MaxBypass: c.maxBypass,
		Service: c.service, GateWait: c.gateWait, Maintenance: c.maintenance}
}

// Order ranks candidates against one consistent ledger snapshot. It does not
// grant execution. Dormant principals cannot regain old idle credit.
func (c *Controller) Order(keys []Key) []int {
	order, _ := c.rank(keys)
	return order
}

// Groups is Order with the candidates that rank equally grouped together.
func (c *Controller) Groups(keys []Key) [][]int {
	order, ledgers := c.rank(keys)
	var groups [][]int
	for i, n := range order {
		if i > 0 {
			p := order[i-1]
			if keys[p].Command == keys[n].Command && !less(ledgers[p], ledgers[n]) {
				groups[len(groups)-1] = append(groups[len(groups)-1], n)
				continue
			}
		}
		groups = append(groups, []int{n})
	}
	return groups
}

func (c *Controller) rank(keys []Key) ([]int, []ledger) {
	ledgers := make([]ledger, len(keys))
	c.mu.Lock()
	for i, key := range keys {
		p := c.principals[key.identity()]
		if p == nil {
			ledgers[i].settled = c.watermark
			continue
		}
		ledgers[i] = p.rankOf(key)
		if p.active+p.queued == 0 || key.awaited() && p.awaiting == 0 ||
			key.Class == Input && p.classActive[Input]+p.classQueued[Input] == 0 {
			ledgers[i].settled = max(ledgers[i].settled, c.watermark)
		}
	}
	c.mu.Unlock()
	order := make([]int, len(keys))
	for i := range order {
		order[i] = i
	}
	// Dispatch has a finite number of slots, including work queued for
	// admission. Get command continuations and the tasks holding them into
	// that queue before filling every slot with unrelated work. Admission
	// still charges and selects principals by service.
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if keys[a].Command != keys[b].Command {
			return keys[a].Command
		}
		return less(ledgers[a], ledgers[b])
	})
	return order, ledgers
}

// Maintenance is exempt from admission because it owns the GC start barrier.
// Keep its occupancy visible separately; it is not principal execution service.
func (c *Controller) NoteMaintenance(elapsed time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maintenance += max(elapsed, 0)
}
