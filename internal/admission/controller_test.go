package admission

import (
	"context"
	"slices"
	"testing"
	"time"
)

// A pooled VM lends its permit at a checkpoint. A stream of cheap input
// must not strand its transaction (and worker) until all service debt clears.
func TestReadmissionUnderContinuousInput(t *testing.T) {
	c := New(Options{Limit: 1})
	bg := Key{Principal: 1, Class: Background}
	owner, err := c.Acquire(t.Context(), bg)
	if err != nil {
		t.Fatal(err)
	}
	input := Key{Principal: 2, Class: Input}
	next := c.Enqueue(input)
	resume := owner.preempt(Quantum, 0)
	for turns := 0; turns < 32; turns++ {
		select {
		case r := <-resume.Ready():
			if turns == 0 {
				t.Fatal("yield never lent its permit")
			}
			r.Finish(time.Millisecond, 0)
			(<-next.Ready()).Finish(time.Microsecond, 0)
			if s := c.Snapshot(); s.Active != 0 || s.Queued != 0 || s.Preempted != 0 {
				t.Fatalf("leaked admission: %+v", s)
			}
			return
		case r := <-next.Ready():
			next = c.Enqueue(input)
			r.Finish(time.Microsecond, 0)
		default:
			t.Fatal("no eligible grant")
		}
	}
	t.Fatalf("still waiting after 32 input grants: %+v", c.Snapshot())
}

func TestServiceDebtAndReservationsPreventMonopoly(t *testing.T) {
	c := New(Options{Limit: 1, PrincipalLimit: 1, InputWeight: 3, BackgroundWeight: 1})
	a := Key{Principal: 10, Class: Background}
	b := Key{Principal: 20, Class: Input}
	first, err := c.Acquire(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	qa := c.Enqueue(a)
	qb := c.Enqueue(b)
	first.Finish(10*time.Millisecond, 0)
	select {
	case r := <-qb.Ready():
		r.Finish(time.Millisecond, 0)
	default:
		t.Fatal("uncharged principal lost to charged principal")
	}
	select {
	case r := <-qa.Ready():
		r.Finish(time.Millisecond, 0)
	default:
		t.Fatal("background principal did not make progress")
	}
	if s := c.Snapshot(); s.Active != 0 || s.Queued != 0 {
		t.Fatalf("leaked reservations: %+v", s)
	}
}

func TestAdmissionCancellationDoesNotReleaseAnExecutingReservation(t *testing.T) {
	c := New(Options{Limit: 1})
	ctx, cancel := context.WithCancel(context.Background())
	r, err := c.Acquire(ctx, Key{Principal: 1})
	if err != nil {
		t.Fatal(err)
	}
	q := c.Enqueue(Key{Principal: 2})
	cancel()
	select {
	case <-q.Ready():
		t.Fatal("cancellation released a running owner")
	default:
	}
	r.Finish(time.Millisecond, 0)
	(<-q.Ready()).Finish(0, 0)
}

func TestAdmissionQueueClearsRemovedRequests(t *testing.T) {
	for _, remove := range []string{"cancel", "dispatch"} {
		t.Run(remove, func(t *testing.T) {
			c := New(Options{Limit: 1})
			held := <-c.Enqueue(Key{Principal: 1}).Ready()
			defer held.Finish(0, 0)
			q := c.Enqueue(Key{Principal: 2})
			backing := c.queue
			if remove == "cancel" {
				if !q.Cancel() {
					t.Fatal("could not cancel queued request")
				}
			} else {
				held.Finish(0, 0)
				(<-q.Ready()).Finish(0, 0)
			}
			if len(c.queue) != 0 || backing[0] != nil {
				t.Fatalf("empty queue retains removed request: %p", backing[0])
			}
		})
	}
}

func TestAdmissionClearsWeightedReserveWhenIdle(t *testing.T) {
	background := Key{Principal: 7, Group: System, Class: Background}
	for _, keepInput := range []bool{false, true} {
		name := "principal and class idle"
		if keepInput {
			name = "class idle with active principal"
		}
		t.Run(name, func(t *testing.T) {
			c := New(Options{Limit: 4, PrincipalLimit: 4, SystemWeight: 3, BackgroundWeight: 3})
			var grants [3]*Reservation
			for i := range grants {
				grants[i] = <-c.Enqueue(background).Ready()
			}
			var input *Reservation
			if keepInput {
				input = <-c.Enqueue(Key{Principal: 7, Group: System, Class: Input}).Ready()
				defer input.Finish(0, 0)
			}
			for _, grant := range grants {
				grant.Finish(0, 0)
			}
			p := c.principals[background.identity()]
			if got := p.classes[Background].reserved; got != 0 {
				t.Errorf("idle background class retains %g reserved service", got)
			}
			if keepInput && p.reserved <= 0 || !keepInput && p.reserved != 0 {
				t.Errorf("principal with %d active reservations retains %g reserved service", p.active, p.reserved)
			}
		})
	}
}

func TestAdmissionOrderKeepsEqualCandidatesStable(t *testing.T) {
	c := New(Options{Limit: 1})
	key := Key{Principal: 1, Class: Input}
	held := <-c.Enqueue(key).Ready()
	defer held.Finish(0, 0)
	keys := []Key{key, {Principal: 2}, key, {Principal: 3}}
	if got, want := c.Order(keys), []int{1, 3, 0, 2}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func BenchmarkAdmissionOrder(b *testing.B) {
	c := New(Options{Limit: 64})
	for i := int64(0); i < 64; i++ {
		<-c.Enqueue(Key{Principal: i}).Ready()
	}
	keys := make([]Key, 1024)
	for i := range keys {
		keys[i] = Key{Principal: int64((i * 37) % 64)}
	}
	b.ReportAllocs()
	for b.Loop() {
		c.Order(keys)
	}
}

func TestPrincipalCapDoesNotSerializeAllPrincipals(t *testing.T) {
	c := New(Options{Limit: 3, PrincipalLimit: 2})
	r1, _ := c.Acquire(context.Background(), Key{Principal: 1})
	r2, _ := c.Acquire(context.Background(), Key{Principal: 1})
	blocked := c.Enqueue(Key{Principal: 1})
	other := c.Enqueue(Key{Principal: 2})
	select {
	case r := <-other.Ready():
		r.Finish(time.Millisecond, 0)
	default:
		t.Fatal("eligible principal blocked by cap")
	}
	select {
	case <-blocked.Ready():
		t.Fatal("principal cap exceeded")
	default:
	}
	blocked.Cancel()
	r1.Finish(time.Millisecond, 0)
	r2.Finish(time.Millisecond, 0)
}

func TestGateWaitIsNotExecutionService(t *testing.T) {
	c := New(Options{Limit: 1})
	r, _ := c.Acquire(context.Background(), Key{Principal: 1})
	r.Finish(100*time.Millisecond, 99*time.Millisecond)
	s := c.Snapshot()
	if s.Service != time.Millisecond || s.GateWait != 99*time.Millisecond {
		t.Fatalf("accounting = %+v", s)
	}
	r.Finish(time.Second, 0)
	if c.Snapshot().Service != time.Millisecond {
		t.Fatal("duplicate settlement charged twice")
	}
}

func TestWeightedClassesShareServiceWithinOnePrincipal(t *testing.T) {
	c := New(Options{Limit: 1, InputWeight: 3, BackgroundWeight: 1})
	held, _ := c.Acquire(context.Background(), Key{Principal: 1})
	queues := [2][]*Request{}
	for i := 0; i < 400; i++ {
		for cl := Input; cl <= Background; cl++ {
			queues[cl] = append(queues[cl], c.Enqueue(Key{Principal: 1, Class: cl}))
		}
	}
	held.Finish(0, 0)
	counts := [2]int{}
	for i := 0; i < 320; i++ {
		found := false
		for cl := Input; cl <= Background; cl++ {
			select {
			case r := <-queues[cl][counts[cl]].Ready():
				counts[cl]++
				r.Finish(time.Millisecond, 0)
				found = true
			default:
			}
			if found {
				break
			}
		}
		if !found {
			t.Fatal("eligible work not dispatched")
		}
	}
	if counts[Input] < 238 || counts[Input] > 242 {
		t.Fatalf("3:1 share=%v", counts)
	}
	for cl := Input; cl <= Background; cl++ {
		for _, q := range queues[cl][counts[cl]:] {
			if !q.Cancel() {
				(<-q.Ready()).Finish(0, 0)
			}
		}
	}
	if got := c.Snapshot(); got.Active != 0 || got.Queued != 0 {
		t.Fatalf("leak=%+v", got)
	}
}

func TestAdmissionCancellationRacingGrantReclaimsOnlyUnstartedWork(t *testing.T) {
	for i := 0; i < 100; i++ {
		c := New(Options{Limit: 1})
		held, _ := c.Acquire(context.Background(), Key{Principal: 1})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r, err := c.Acquire(ctx, Key{Principal: 2})
			if err == nil {
				r.Finish(time.Microsecond, 0)
			}
		}()
		cancel()
		held.Finish(0, 0)
		<-done
		if got := c.Snapshot(); got.Active != 0 || got.Queued != 0 {
			t.Fatalf("race leak=%+v", got)
		}
	}
}

func TestPauseDrainsOwnersAndHoldsNewGrantsUntilResume(t *testing.T) {
	c := New(Options{Limit: 1})
	held, _ := c.Acquire(context.Background(), Key{Principal: 1})
	paused := make(chan func(), 1)
	go func() {
		resume, err := c.Pause(context.Background())
		if err != nil {
			panic(err)
		}
		paused <- resume
	}()
	deadline := time.Now().Add(time.Second)
	for {
		c.mu.Lock()
		waiting := c.inputHeld != 0 // until then new input is still admitted
		c.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pause not registered")
		}
		time.Sleep(time.Millisecond)
	}
	next := c.Enqueue(Key{Principal: 2})
	select {
	case <-paused:
		t.Fatal("pause ignored active owner")
	default:
	}
	held.Finish(time.Millisecond, 0)
	resume := <-paused
	select {
	case <-next.Ready():
		t.Fatal("grant escaped checkpoint pause")
	default:
	}
	resume()
	resume()
	(<-next.Ready()).Finish(time.Millisecond, 0)
	if got := c.Snapshot(); got.Active != 0 || got.Queued != 0 {
		t.Fatalf("leak=%+v", got)
	}
}

func TestCancelledPauseReopensAdmissionWithoutRevokingOwner(t *testing.T) {
	c := New(Options{Limit: 2})
	held, _ := c.Acquire(context.Background(), Key{Principal: 1})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if resume, err := c.Pause(ctx); err != context.Canceled || resume != nil {
		t.Fatalf("cancelled pause: resume=%v err=%v", resume != nil, err)
	}
	if !held.Active() {
		t.Fatal("pause cancellation revoked active owner")
	}
	next, _ := c.Acquire(context.Background(), Key{Principal: 2})
	next.Finish(0, 0)
	held.Finish(0, 0)
}

func TestCommandContinuationPrecedesUnrelatedBackgroundSibling(t *testing.T) {
	c := New(Options{Limit: 2, PrincipalLimit: 1})
	key := Key{Principal: 36, Class: Background}
	command := key
	command.Command = true
	if got := c.Order([]Key{key, command}); !slices.Equal(got, []int{1, 0}) {
		t.Fatalf("dispatch order %v", got)
	}
	owner, err := c.Acquire(context.Background(), command)
	if err != nil {
		t.Fatal(err)
	}
	sibling := c.Enqueue(key)
	resume := owner.preempt(Quantum, 0)
	select {
	case r := <-resume.Ready():
		r.Finish(time.Millisecond, 0)
	case <-sibling.Ready():
		t.Fatal("started unrelated background work ahead of the command")
	default:
		t.Fatal("no owner admitted")
	}
	select {
	case r := <-sibling.Ready():
		r.Finish(time.Millisecond, 0)
	default:
		t.Fatal("sibling did not run after the first slice finished")
	}
}

func TestYieldLendsReservationToWaiterAndReadmitsOwner(t *testing.T) {
	c := New(Options{Limit: 1})
	owner, err := c.Enter(context.Background(), Key{Principal: 10, Class: Background})
	if err != nil {
		t.Fatal(err)
	}
	owner.Start()
	if waited := owner.Yield(nil); waited != 0 {
		t.Fatalf("uncontended yield waited %v", waited)
	}
	waiter := c.Enqueue(Key{Principal: 20, Class: Input})
	if waited := owner.Yield(nil); waited != 0 {
		t.Fatal("yield before a full quantum")
	}
	time.Sleep(Quantum)
	yielded := make(chan time.Duration, 1)
	paused := make(chan struct{})
	resumed := make(chan struct{})
	go func() {
		yielded <- owner.Yield(func() func() {
			close(paused)
			return func() { close(resumed) }
		})
	}()
	var granted *Reservation
	select {
	case granted = <-waiter.Ready():
	case <-time.After(time.Second):
		t.Fatal("waiter was not granted the yielded reservation")
	}
	if s := c.Snapshot(); s.Active != 1 || s.Preempted != 1 || s.Preemptions != 1 || s.Service <= 0 {
		t.Fatalf("during handoff = %+v", s)
	}
	select {
	case <-paused:
	case <-time.After(time.Second):
		t.Fatal("preempted owner did not pause before waiting")
	}
	select {
	case <-resumed:
		t.Fatal("preempted owner resumed before readmission")
	default:
	}
	time.Sleep(5 * time.Millisecond)
	granted.Finish(time.Millisecond, 0)
	select {
	case waited := <-yielded:
		if waited <= 0 {
			t.Fatalf("readmission wait = %v", waited)
		}
	case <-time.After(time.Second):
		t.Fatal("preempted owner was not readmitted")
	}
	select {
	case <-resumed:
	default:
		t.Fatal("readmitted owner did not resume")
	}
	owner.Finish()
	if s := c.Snapshot(); s.Active != 0 || s.Preempted != 0 || s.Queued != 0 {
		t.Fatalf("after settlement = %+v", s)
	}
}

// A checkpoint must see every started slice at a real boundary. A preempted
// segment is still in flight: Pause waits for it, and readmits it (while still
// excluding new Background work) so that the wait can finish.
func TestPauseWaitsForPreemptedSegmentAndReadmitsIt(t *testing.T) {
	c := New(Options{Limit: 1})
	owner, _ := c.Enter(context.Background(), Key{Principal: 10, Class: Background})
	owner.Start()
	other := c.Enqueue(Key{Principal: 20, Class: Input})
	time.Sleep(Quantum)
	yielded := make(chan struct{})
	go func() { owner.Yield(nil); close(yielded) }()
	granted := <-other.Ready()

	paused := make(chan func(), 1)
	go func() {
		resume, err := c.Pause(context.Background())
		if err != nil {
			t.Error(err)
		}
		paused <- resume
	}()
	for registered := false; !registered; {
		c.mu.Lock()
		registered = c.paused == 1
		c.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	fresh := c.Enqueue(Key{Principal: 30, Class: Background})
	granted.Finish(time.Millisecond, 0)
	select {
	case <-yielded:
	case <-time.After(time.Second):
		t.Fatal("pause refused to readmit the preempted segment")
	}
	select {
	case <-paused:
		t.Fatal("pause completed while a preempted segment was in flight")
	case <-fresh.Ready():
		t.Fatal("pause admitted new work")
	case <-time.After(20 * time.Millisecond):
	}
	owner.Finish()
	var resume func()
	select {
	case resume = <-paused:
	case <-time.After(time.Second):
		t.Fatal("pause did not complete after the preempted segment finished")
	}
	select {
	case <-fresh.Ready():
		t.Fatal("new work admitted before resume")
	default:
	}
	resume()
	(<-fresh.Ready()).Finish(time.Millisecond, 0)
}

// A background slice can run for seconds. While a pause waits for one, a
// player's command must still be admitted; new background work must not. Once
// the background slice is gone the pause holds input too, waits for the input
// still running, and only then completes.
func TestPauseAdmitsInputWhileBackgroundDrainsThenHoldsIt(t *testing.T) {
	c := New(Options{Limit: 4})
	background, _ := c.Acquire(context.Background(), Key{Principal: 10, Class: Background})

	paused := make(chan func(), 1)
	go func() {
		resume, err := c.Pause(context.Background())
		if err != nil {
			t.Error(err)
		}
		paused <- resume
	}()
	for registered := false; !registered; {
		c.mu.Lock()
		registered = c.paused == 1
		c.mu.Unlock()
		time.Sleep(time.Millisecond)
	}

	moreBackground := c.Enqueue(Key{Principal: 11, Class: Background})
	command := c.Enqueue(Key{Principal: 20, Class: Input})
	var running *Reservation
	select {
	case running = <-command.Ready():
	case <-moreBackground.Ready():
		t.Fatal("pause admitted new background work")
	case <-time.After(time.Second):
		t.Fatal("input waited behind a background slice during a pause")
	}
	select {
	case <-moreBackground.Ready():
		t.Fatal("pause admitted new background work")
	case <-paused:
		t.Fatal("pause completed with a background slice in flight")
	case <-time.After(20 * time.Millisecond):
	}

	// A suspended command resuming is charged as Background, but its player is
	// waiting on it just the same.
	continuation := c.Enqueue(Key{Principal: 20, Class: Background, Command: true})
	select {
	case r := <-continuation.Ready():
		r.Finish(time.Millisecond, 0)
	case <-time.After(time.Second):
		t.Fatal("a command's continuation waited behind a background slice during a pause")
	}
	select {
	case <-paused:
		t.Fatal("pause completed with a background slice in flight")
	default:
	}

	background.Finish(time.Millisecond, 0)
	for held := false; !held; {
		c.mu.Lock()
		held = c.inputHeld == 1
		c.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	late := c.Enqueue(Key{Principal: 21, Class: Input})
	select {
	case <-late.Ready():
		t.Fatal("input admitted after the background drain, while input was still running")
	case <-paused:
		t.Fatal("pause completed with input still running")
	case <-time.After(20 * time.Millisecond):
	}

	running.Finish(time.Millisecond, 0)
	var resume func()
	select {
	case resume = <-paused:
	case <-time.After(time.Second):
		t.Fatal("pause did not complete once everything had drained")
	}
	select {
	case <-late.Ready():
		t.Fatal("input admitted before resume")
	case <-moreBackground.Ready():
		t.Fatal("background admitted before resume")
	default:
	}
	resume()
	(<-late.Ready()).Finish(time.Millisecond, 0)
	(<-moreBackground.Ready()).Finish(time.Millisecond, 0)
	if got := c.Snapshot(); got.Active != 0 || got.Queued != 0 || got.Preempted != 0 {
		t.Fatalf("leak=%+v", got)
	}
}

// Loops that use up quantum after quantum must not make each short task of the
// same programmer wait for all of them, nor may short tasks shut them out.
func TestShortTasksShareTurnsWithLongLoops(t *testing.T) {
	c := New(Options{Limit: 4, PrincipalLimit: 1})
	key := Key{Principal: 10, Class: Background}
	running, err := c.Acquire(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	loops := make([]*Request, 0, 11)
	for range 10 {
		loops = append(loops, c.enqueueForTest(key, true))
	}
	waiting := make([]*Request, 4)
	for i := range waiting {
		waiting[i] = c.Enqueue(key)
	}
	var loopTime, shortTime time.Duration
	shorts := 0
	runningLoop := true
	for range 2000 {
		if runningLoop {
			loops = append(loops, running.preempt(Quantum, 0))
			loopTime += Quantum
		} else {
			running.Finish(2*time.Millisecond, 0)
			shortTime += 2 * time.Millisecond
			shorts++
			// The dispatcher keeps a few new tasks waiting per programmer.
			waiting = append(waiting, c.Enqueue(key))
		}
		if len(waiting[0].ready) > 0 {
			running, runningLoop = <-waiting[0].ready, false
			waiting = waiting[1:]
			continue
		}
		granted := slices.IndexFunc(loops, func(q *Request) bool { return len(q.ready) > 0 })
		if granted < 0 {
			t.Fatal("nothing was granted")
		}
		running, runningLoop = <-loops[granted].ready, true
		loops = slices.Delete(loops, granted, granted+1)
	}
	// An even split, less the turn in four that goes to the oldest request.
	if share := float64(shortTime) / float64(shortTime+loopTime); share < 0.3 || share > 0.6 {
		t.Errorf("short tasks got %.0f%% of the time (%d tasks, loops %v), want 30%% to 60%%", 100*share, shorts, loopTime)
	}
}

func (c *Controller) enqueueForTest(key Key, resume bool) *Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.preempted++
	return c.enqueueLocked(key, resume)
}

// Paused segments keep their transactions open. With one slot between them, the
// first to begin must go on before a later one, or all of them stay open for as
// long as they take together. Short tasks still get their turns meanwhile.
func TestPausedSegmentsGoOnInTheOrderTheyBegan(t *testing.T) {
	c := New(Options{Limit: 4, PrincipalLimit: 1})
	key := Key{Principal: 10, Class: Background}
	running, err := c.Acquire(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	const loops, quanta = 6, 20
	id, next := 0, 1
	fresh := map[int]*Request{}
	for i := 1; i < loops; i++ {
		fresh[i] = c.Enqueue(key)
	}
	paused, used := map[int]*Request{}, map[int]int{}
	var finished []int
	for len(finished) < loops {
		if used[id]++; used[id] == quanta {
			running.Finish(Quantum, 0)
			finished = append(finished, id)
		} else {
			paused[id] = running.preempt(Quantum, 0)
		}
		granted := false
		if q := fresh[next]; q != nil && len(q.ready) > 0 {
			running, id, granted = <-q.ready, next, true
			next++
		}
		for other, q := range paused {
			if len(q.ready) == 0 {
				continue
			}
			for earlier := range paused {
				if earlier < other {
					t.Errorf("task %d went on while task %d, begun before it, was paused", other, earlier)
				}
			}
			running, id, granted = <-q.ready, other, true
			delete(paused, other)
			break
		}
		if !granted && len(finished) < loops {
			t.Fatal("nothing was granted")
		}
	}
	if !slices.IsSorted(finished) {
		t.Errorf("finished in order %v, want the order they began", finished)
	}
}

// A paused slice that stays behind an earlier one grows older than any other
// request. The turn kept for old requests must not go to the earlier slice
// each time, or tasks that have not started get almost no service.
func TestNewTasksShareTheSlotWithSeveralPausedSegments(t *testing.T) {
	c := New(Options{Limit: 4, PrincipalLimit: 1})
	key := Key{Principal: 10, Class: Background}
	first, err := c.Acquire(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	second := c.Enqueue(key)
	paused := []*Request{first.preempt(Quantum, 0)}
	for len(second.ready) == 0 {
		paused[0] = (<-paused[0].ready).preempt(Quantum, 0)
	}
	paused = append(paused, (<-second.ready).preempt(Quantum, 0))
	var fresh []*Request
	for range 4 {
		fresh = append(fresh, c.Enqueue(key))
	}
	// Work of another programmer moves the grant count on, as on a server.
	other := Key{Principal: 11, Class: Background}
	var long, short time.Duration
	for range 2000 {
		if r, err := c.Acquire(t.Context(), other); err != nil {
			t.Fatal(err)
		} else {
			r.Finish(time.Millisecond, 0)
		}
		granted := false
		for i, q := range paused {
			if len(q.ready) != 0 {
				paused[i] = (<-q.ready).preempt(Quantum, 0)
				long += Quantum
				granted = true
				break
			}
		}
		for i := 0; !granted && i < len(fresh); i++ {
			if len(fresh[i].ready) != 0 {
				r := <-fresh[i].ready
				fresh[i] = c.Enqueue(key)
				r.Finish(time.Millisecond, 0)
				short += time.Millisecond
				granted = true
			}
		}
		if !granted {
			t.Fatal("nothing was granted")
		}
	}
	if short < long*2/3 {
		t.Errorf("new tasks got %v of service while paused ones got %v, want about the same", short, long)
	}
}

// Work that has been due for a long time does not start waiting again when it
// finally asks for a permit.
func TestWorkAgesFromWhenItCameDue(t *testing.T) {
	grantsUntil := func(overdue bool) int {
		c := New(Options{Limit: 1})
		late := Key{Principal: 10, Class: Background}
		r, err := c.Acquire(t.Context(), late)
		if err != nil {
			t.Fatal(err)
		}
		r.Finish(time.Second, 0) // it now ranks behind every player
		since := c.Grants()
		player := func(i int) Key { return Key{Principal: int64(100 + i%8), Class: Input} }
		running, err := c.Acquire(t.Context(), player(0))
		if err != nil {
			t.Fatal(err)
		}
		var waiting []*Request
		for i := range 8 {
			waiting = append(waiting, c.Enqueue(player(i)))
		}
		next := func() *Reservation {
			for i, q := range waiting {
				if len(q.ready) != 0 {
					r := <-q.ready
					waiting[i] = c.Enqueue(player(i))
					return r
				}
			}
			return nil
		}
		for range 50 {
			running.Finish(time.Millisecond, 0)
			running = next()
		}
		if !overdue {
			since = c.Grants()
		}
		_, q := c.acquireOrEnqueue(late, since)
		for n := 1; n < 100; n++ {
			running.Finish(time.Millisecond, 0)
			if len(q.ready) != 0 {
				return n
			}
			running = next()
		}
		return 100
	}
	if n := grantsUntil(true); n > 1 {
		t.Errorf("overdue work waited for %d grants, want the next one", n)
	}
	if n := grantsUntil(false); n < 2 {
		t.Errorf("new work went ahead of players after %d grants", n)
	}
}

// Starting another long task while long ones are paused finishes nothing
// sooner. It only leaves more transactions open for others to invalidate.
func TestLongTasksFinishBeforeMoreBegin(t *testing.T) {
	c := New(Options{Limit: 4, PrincipalLimit: 1})
	key := Key{Principal: 10, Class: Background}
	const tasks, quanta = 60, 20
	running, err := c.Acquire(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	var fresh []*Request
	for range tasks - 1 {
		fresh = append(fresh, c.Enqueue(key))
	}
	id, begun, finished, most := 0, 1, 0, 0
	used, paused := map[int]int{}, map[int]*Request{}
	for finished < tasks {
		if used[id]++; used[id] == quanta {
			running.Finish(Quantum, 0)
			finished++
		} else {
			paused[id] = running.preempt(Quantum, 0)
		}
		if finished > 10 { // it has learned by then
			most = max(most, len(paused))
		}
		running = nil
		for i, q := range paused {
			if len(q.ready) != 0 {
				running, id = <-q.ready, i
				delete(paused, i)
				break
			}
		}
		if running == nil && len(fresh) != 0 && len(fresh[0].ready) != 0 {
			running, id, fresh = <-fresh[0].ready, begun, fresh[1:]
			begun++
		}
		if running == nil && finished < tasks {
			t.Fatal("nothing was granted")
		}
	}
	if most > 2 {
		t.Errorf("%d long tasks were open at once on one slot, want at most 2", most)
	}
}
