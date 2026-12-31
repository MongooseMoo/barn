package admission

import (
	"testing"
	"time"
)

// TestBypassBoundedPeriodicTurnRotatesTiesAndPicksOldestRequest verifies that
// under sustained contention from low-service principals, heavy-service
// principals receive bounded periodic turns (one per pool width), rotate ties
// when their oldest eligible requests share the same due clock, and run their
// oldest eligible request while still paying full service.
func TestBypassBoundedPeriodicTurnRotatesTiesAndPicksOldestRequest(t *testing.T) {
	const (
		width       = 4
		heavyCount  = 3
		cheapCount  = 6
		totalGrants = 120
	)
	c := New(Options{Limit: width})

	// Fill one slot with a cheap principal first so the controller watermark
	// stays at zero while we charge the heavy principals' service debt.
	active := make([]*Reservation, 0, width)
	firstCheap, err := c.Acquire(t.Context(), Key{Principal: 1, Class: Input})
	if err != nil {
		t.Fatal(err)
	}
	active = append(active, firstCheap)

	// Give the heavy principals large service debt so ordinary weighted
	// selection always prefers the cheap principals.
	for i := range heavyCount {
		r, err := c.Acquire(t.Context(), Key{Principal: int64(100 + i), Class: Background})
		if err != nil {
			t.Fatal(err)
		}
		r.Finish(10*time.Second, 0)
	}

	// Fill the remaining slots with cheap principals so subsequent enqueues wait.
	for i := 1; i < width; i++ {
		r, err := c.Acquire(t.Context(), Key{Principal: int64(1 + i), Class: Input})
		if err != nil {
			t.Fatal(err)
		}
		active = append(active, r)
	}

	// Enqueue two requests per heavy principal at the exact same due clock
	// (tied across principals): an older ordinary background request and a
	// newer command request. The aged turn must pick the oldest eligible
	// request (the background one) and rotate ties across the 3 principals.
	tiedSince := c.Grants()
	type heavyReq struct {
		principal int64
		oldReq    *Request
		newReq    *Request
		oldSince  uint64
		ranOld    int
		ranNew    int
		maxBypass uint64
	}
	heavies := make([]*heavyReq, heavyCount)
	for i := range heavyCount {
		pid := int64(100 + i)
		_, oldQ := c.acquireOrEnqueue(Key{Principal: pid, Class: Background}, tiedSince)
		_, newQ := c.acquireOrEnqueue(Key{Principal: pid, Class: Background, Command: true}, tiedSince+1)
		heavies[i] = &heavyReq{principal: pid, oldReq: oldQ, newReq: newQ, oldSince: tiedSince}
	}

	// Keep cheap principals continuously queued.
	cheapReqs := make([]*Request, cheapCount)
	for i := range cheapCount {
		cheapReqs[i] = c.Enqueue(Key{Principal: int64(1 + i), Class: Input})
	}

	var firstWaveOrder []int64
	for step := range totalGrants {
		// Release one active reservation to trigger one dispatch.
		r := active[0]
		active = active[1:]
		r.Finish(time.Millisecond, 0)

		granted := false
		for _, h := range heavies {
			select {
			case hr := <-h.oldReq.Ready():
				bypass := c.Grants() - 1 - h.oldSince
				if bypass > h.maxBypass {
					h.maxBypass = bypass
				}
				h.ranOld++
				if len(firstWaveOrder) < heavyCount {
					firstWaveOrder = append(firstWaveOrder, h.principal)
				}
				active = append(active, hr)
				// Re-enqueue a fresh old request so the principal stays continuously eligible.
				h.oldSince = c.Grants()
				_, h.oldReq = c.acquireOrEnqueue(Key{Principal: h.principal, Class: Background}, h.oldSince)
				granted = true
			default:
			}
			if granted {
				break
			}
			select {
			case hr := <-h.newReq.Ready():
				h.ranNew++
				active = append(active, hr)
				_, h.newReq = c.acquireOrEnqueue(Key{Principal: h.principal, Class: Background, Command: true}, c.Grants())
				granted = true
			default:
			}
			if granted {
				break
			}
		}
		if !granted {
			for i, cq := range cheapReqs {
				select {
				case cr := <-cq.Ready():
					active = append(active, cr)
					cheapReqs[i] = c.Enqueue(Key{Principal: int64(1 + i), Class: Input})
					granted = true
				default:
				}
				if granted {
					break
				}
			}
		}
		if !granted {
			t.Fatalf("step %d: no eligible request granted", step)
		}
	}

	// Drain everything cleanly.
	for _, h := range heavies {
		if !h.oldReq.Cancel() {
			(<-h.oldReq.Ready()).Finish(0, 0)
		}
		if !h.newReq.Cancel() {
			(<-h.newReq.Ready()).Finish(0, 0)
		}
	}
	for _, cq := range cheapReqs {
		if !cq.Cancel() {
			(<-cq.Ready()).Finish(0, 0)
		}
	}
	for _, r := range active {
		r.Finish(0, 0)
	}

	// Every heavy principal must have run in the first wave (ties rotated).
	if len(firstWaveOrder) != heavyCount {
		t.Fatalf("firstWaveOrder = %v, want %d distinct heavy principals", firstWaveOrder, heavyCount)
	}
	seen := map[int64]bool{}
	for _, pid := range firstWaveOrder {
		if seen[pid] {
			t.Fatalf("firstWaveOrder = %v repeated principal %d instead of rotating ties", firstWaveOrder, pid)
		}
		seen[pid] = true
	}

	// Bound: with 1 aged turn per width grants across heavyCount principals
	// (each with 2 queued requests), max bypass is width*(2*heavyCount).
	const maxAllowedBypass = width * (heavyCount * 2)
	for _, h := range heavies {
		t.Logf("heavy principal %d: ranOld=%d ranNew=%d maxBypass=%d", h.principal, h.ranOld, h.ranNew, h.maxBypass)
		if h.ranOld < 5 {
			t.Errorf("principal %d ranOld=%d, expected repeated periodic turns", h.principal, h.ranOld)
		}
		if h.maxBypass > maxAllowedBypass {
			t.Errorf("principal %d maxBypass=%d exceeds bound %d", h.principal, h.maxBypass, maxAllowedBypass)
		}
		// Full service must remain charged (service debt preserved).
		if svc := c.PrincipalService(Key{Principal: h.principal, Class: Background}); svc < 10*time.Second {
			t.Errorf("principal %d service = %v, expected >= 10s (debt must be preserved)", h.principal, svc)
		}
	}
	if s := c.Snapshot(); s.Active != 0 || s.Queued != 0 || s.Preempted != 0 {
		t.Fatalf("leaked reservations: %+v", s)
	}
}

// Long queues must not take every periodic turn by keeping their original
// due times, even when new work has been bypassed for several pool widths.
func TestBypassOldBacklogsCannotMonopolizePeriodicTurns(t *testing.T) {
	const width = 2
	c := New(Options{Limit: width})
	cheap := Key{Principal: 1, Class: Input}
	holder, _ := c.Acquire(t.Context(), cheap)
	defer holder.Finish(0, 0)
	for _, id := range []int64{10, 20, 30} {
		r, _ := c.Acquire(t.Context(), Key{Principal: id, Class: Background})
		r.Finish(time.Second, 0)
	}
	running, _ := c.Acquire(t.Context(), cheap)
	var older []*Request
	for range 16 {
		for _, id := range []int64{10, 20} {
			_, q := c.acquireOrEnqueue(Key{Principal: id, Class: Background}, 0)
			older = append(older, q)
		}
	}
	delivery := c.Enqueue(Key{Principal: 30, Class: Background})
	next := c.Enqueue(cheap)
	for range 4 * width {
		running.Finish(time.Millisecond, 0)
		if len(delivery.ready) != 0 {
			return
		}
		if len(next.ready) != 0 {
			running = <-next.ready
			next = c.Enqueue(cheap)
			continue
		}
		for _, q := range older {
			if len(q.ready) != 0 {
				running = <-q.ready
				break
			}
		}
	}
	t.Fatalf("two older backlogs took every periodic turn: %+v", c.Snapshot())
}

// TestBypassSkipsCancelledAndGrantsNoForkCredit verifies that cancelling an
// aged request advances to the next oldest eligible request without wasting a
// turn, and that enqueueing many extra requests gives a principal no extra
// aged-turn credit.
func TestBypassSkipsCancelledAndGrantsNoForkCredit(t *testing.T) {
	const width = 2
	c := New(Options{Limit: width})

	// Hold a cheap principal active first so the watermark stays at 0 while
	// charging the heavy principals.
	active := make([]*Reservation, width)
	active[0], _ = c.Acquire(t.Context(), Key{Principal: 1, Class: Input})
	for _, pid := range []int64{10, 20, 30} {
		r, _ := c.Acquire(t.Context(), Key{Principal: pid, Class: Background})
		r.Finish(time.Second, 0)
	}
	active[1], _ = c.Acquire(t.Context(), Key{Principal: 2, Class: Input})

	dueBase := c.Grants()
	// Principal 10 is oldest, then 20, then 30 (which creates 20 extra forks).
	_, q10 := c.acquireOrEnqueue(Key{Principal: 10, Class: Background}, dueBase)
	_, q20 := c.acquireOrEnqueue(Key{Principal: 20, Class: Background}, dueBase+1)
	var q30s []*Request
	for range 20 {
		_, q := c.acquireOrEnqueue(Key{Principal: 30, Class: Background}, dueBase+2)
		q30s = append(q30s, q)
	}
	cheap := []*Request{
		c.Enqueue(Key{Principal: 1, Class: Input}),
		c.Enqueue(Key{Principal: 2, Class: Input}),
	}

	// Cancel principal 10 before the aged turn fires.
	if !q10.Cancel() {
		t.Fatal("failed to cancel q10")
	}

	// Advance enough cheap grants to reach the aged turn threshold.
	q20Ran := false
	q30RanBefore20 := false
	for range 12 {
		r := active[0]
		active = active[1:]
		r.Finish(time.Millisecond, 0)

		select {
		case gr := <-q20.Ready():
			q20Ran = true
			active = append(active, gr)
		default:
			for _, q30 := range q30s {
				select {
				case gr := <-q30.Ready():
					if !q20Ran {
						q30RanBefore20 = true
					}
					active = append(active, gr)
				default:
				}
			}
			for i, cq := range cheap {
				select {
				case gr := <-cq.Ready():
					active = append(active, gr)
					cheap[i] = c.Enqueue(Key{Principal: int64(1 + i), Class: Input})
				default:
				}
			}
		}
		if q20Ran {
			break
		}
	}

	for _, q := range q30s {
		if !q.Cancel() {
			(<-q.Ready()).Finish(0, 0)
		}
	}
	for _, cq := range cheap {
		if !cq.Cancel() {
			(<-cq.Ready()).Finish(0, 0)
		}
	}
	for _, r := range active {
		r.Finish(0, 0)
	}

	if !q20Ran {
		t.Fatal("principal 20 did not receive the aged turn after principal 10 was cancelled")
	}
	if q30RanBefore20 {
		t.Fatal("principal 30 with 20 forks overtook older principal 20")
	}
}

// TestBypassAgedOrderSkipsAlreadyQueuedPrincipal verifies that AgedOrder does
// not admit additional backlog tasks for a principal that already has a
// request (parked or preempted) in the controller queue, preventing open
// transactions from piling up under sustained contention.
func TestBypassAgedOrderSkipsAlreadyQueuedPrincipal(t *testing.T) {
	const width = 2
	c := New(Options{Limit: width})

	active := []*Reservation{}
	a1, _ := c.Acquire(t.Context(), Key{Principal: 1, Class: Input})
	active = append(active, a1)
	heavy := Key{Principal: 100, Class: Background}
	r, _ := c.Acquire(t.Context(), heavy)
	r.Finish(10*time.Second, 0)
	// Fill both slots with cheap principals, then enqueue heavy so it stays queued.
	a2, _ := c.Acquire(t.Context(), Key{Principal: 2, Class: Input})
	active = append(active, a2)
	qHeavy := c.Enqueue(heavy)
	defer func() {
		if !qHeavy.Cancel() {
			(<-qHeavy.Ready()).Finish(0, 0)
		}
		for _, a := range active {
			a.Finish(0, 0)
		}
	}()

	// Advance enough grants on cheap principals so heavy would qualify by age,
	// while keeping heavy queued (its last grant was before the cheap ones).
	qCheap := c.Enqueue(Key{Principal: 3, Class: Input})
	for range width {
		done := active[0]
		active = active[1:]
		done.Finish(time.Millisecond, 0)
		select {
		case gr := <-qCheap.Ready():
			active = append(active, gr)
			qCheap = c.Enqueue(Key{Principal: 3, Class: Input})
		case gr := <-qHeavy.Ready():
			// Re-preempt heavy so it stays queued in controller.queue.
			qHeavy = gr.preempt(Quantum, 0)
		}
	}
	if !qCheap.Cancel() {
		(<-qCheap.Ready()).Finish(0, 0)
	}

	keys := []Key{heavy, {Principal: 200, Class: Background}}
	dues := []uint64{0, 0}
	got := c.AgedOrder(keys, dues, 0)
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("AgedOrder = %v, want [1] (skipping already-queued principal 100)", got)
	}
}

// TestAgedTurnRunsAPlayersInputBeforeItsOldBackground verifies that a player
// whose own background work has run up the principal's service still gets its
// commands run on the principal's aged turns. Taking the oldest request there
// left #249 of the Mongoose dump, who owns two busy services, waiting over ten
// seconds for one command.
func TestAgedTurnRunsAPlayersInputBeforeItsOldBackground(t *testing.T) {
	const width = 4
	c := New(Options{Limit: width})
	cheap := func() *Reservation {
		t.Helper()
		r, err := c.Acquire(t.Context(), Key{Principal: 1, Class: Input})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	active := []*Reservation{cheap()}
	r, err := c.Acquire(t.Context(), Key{Principal: 249, Class: Background})
	if err != nil {
		t.Fatal(err)
	}
	r.Finish(10*time.Second, 0)
	for len(active) < width {
		active = append(active, cheap())
	}

	const backlog = 10
	for range backlog {
		c.Enqueue(Key{Principal: 249, Class: Background})
	}
	command := c.Enqueue(Key{Principal: 249, Class: Input})

	// Another player's cheap input keeps every slot contended.
	for grants := 1; grants <= 3*width; grants++ {
		next := c.Enqueue(Key{Principal: 1, Class: Input})
		active[0].Finish(time.Microsecond, 0)
		active = active[1:]
		select {
		case <-command.Ready():
			return
		case r := <-next.Ready():
			active = append(active, r)
		default:
			t.Fatalf("grant %d went to the player's old background work, not to its waiting command", grants)
		}
	}
	t.Fatalf("the command was not granted in %d grants", 3*width)
}

// TestPlayerWithBusyBackgroundGetsAsManyCommandTurns verifies that background
// work charged to a player costs that player's commands nothing against the
// other players, and costs the other players nothing extra either.
func TestPlayerWithBusyBackgroundGetsAsManyCommandTurns(t *testing.T) {
	const width, players, owners, steps = 4, 8, 12, 4000
	// Player 1 also has long background slices waiting at all times, and so
	// have other owners, which share the turns given to bypassed principals.
	keys := []Key{{Principal: 1, Class: Background}}
	for i := range players {
		keys = append(keys, Key{Principal: int64(1 + i), Class: Input})
	}
	for i := range owners {
		keys = append(keys, Key{Principal: int64(100 + i), Class: Background})
	}
	service := func(k Key) time.Duration {
		if k.Class == Background {
			return 100 * time.Millisecond
		}
		return time.Millisecond
	}
	turns := countTurns(width, steps, keys, service)
	t.Logf("turns: background %d, commands %v", turns[0], turns[1:1+players])
	if turns[0] == 0 {
		t.Fatal("player 1's background work never ran")
	}
	others := 0
	for _, n := range turns[2 : 1+players] {
		others += n
	}
	if mean := others / (players - 1); turns[1] < mean*3/4 || turns[1] > mean*5/4 {
		t.Fatalf("player 1 got %d command turns, the others %d on average", turns[1], mean)
	}
}

// When every player has a delivery waiting, the 3:1 class weights still
// apply. Give both classes identical costs so grants measure service.
func TestWeightedClassesWithCompetingPlayers(t *testing.T) {
	const players = 16
	var keys []Key
	for id := range int64(players) {
		keys = append(keys, Key{Principal: id, Class: Input}, Key{Principal: id, Class: Background})
	}
	for _, varied := range []bool{false, true} {
		turns := countTurns(players, players*400, keys, func(key Key) time.Duration {
			if varied && key.Principal%2 == 0 {
				return 2 * time.Millisecond
			}
			return time.Millisecond
		})
		t.Logf("turns per player (input, background): %v", turns)
		for i := range players {
			input, background := turns[2*i], turns[2*i+1]
			if input < 3*background-12 || input > 3*background+12 {
				t.Fatalf("player %d input %d, background %d, want 3:1. All turns %v", i, input, background, turns)
			}
		}
	}
}

func countTurns(width, steps int, keys []Key, service func(Key) time.Duration) []int {
	c := New(Options{Limit: width})
	type owned struct {
		r   *Reservation
		key int
	}
	waiting := make([]*Request, len(keys))
	var active []owned
	turns := make([]int, len(keys))
	for i, k := range keys {
		waiting[i] = c.Enqueue(k)
	}
	collect := func() {
		for i, q := range waiting {
			if q == nil {
				continue
			}
			select {
			case r := <-q.Ready():
				turns[i]++
				active = append(active, owned{r, i})
				waiting[i] = nil
			default:
			}
		}
	}
	collect()
	for range steps {
		done := active[0]
		active = active[1:]
		waiting[done.key] = c.Enqueue(keys[done.key])
		done.r.Finish(service(keys[done.key]), 0)
		collect()
	}
	return turns
}

// TestSuspendedCommandDoesNotWaitOutItsPlayersBackground verifies that the rest
// of a command that suspended takes turns against other players as the player's
// other commands do, whatever the background work that the player owns has used.
func TestSuspendedCommandDoesNotWaitOutItsPlayersBackground(t *testing.T) {
	c := New(Options{Limit: 2})
	acquire := func(key Key) *Reservation {
		t.Helper()
		r, err := c.Acquire(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// A player that has used nothing keeps the watermark at zero.
	idle := acquire(Key{Principal: 9, Class: Input})
	acquire(Key{Principal: 249, Class: Background}).Finish(10*time.Second, 0)
	acquire(Key{Principal: 1, Class: Input}).Finish(time.Millisecond, 0)
	busy := acquire(Key{Principal: 8, Class: Input})

	rest := Key{Principal: 249, Class: Background, Command: true}
	if order := c.Order([]Key{{Principal: 1, Class: Background, Command: true}, rest}); order[0] != 1 {
		t.Error("the backlog puts the command behind a player that has used more on commands")
	}
	other, command := c.Enqueue(Key{Principal: 1, Class: Input}), c.Enqueue(rest)
	busy.Finish(time.Microsecond, 0)
	select {
	case r := <-command.Ready():
		r.Finish(0, 0)
	case <-other.Ready():
		t.Fatal("the turn went to a player that has used more on commands")
	}
	idle.Finish(0, 0)
}

// The task that a suspended command waits for has the command's priority and can
// run for seconds. The player it is charged to still gets new commands started.
func TestInputDoesNotWaitOutItsPlayersSuspendedCommands(t *testing.T) {
	c := New(Options{Limit: 2})
	acquire := func(key Key) *Reservation {
		t.Helper()
		r, err := c.Acquire(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// A player that has used nothing keeps the watermark at zero.
	idle := acquire(Key{Principal: 9, Class: Input})
	acquire(Key{Principal: 249, Class: Background, Command: true}).Finish(10*time.Second, 0)
	acquire(Key{Principal: 1, Class: Input}).Finish(time.Millisecond, 0)
	busy := acquire(Key{Principal: 8, Class: Input})

	input := Key{Principal: 249, Class: Input}
	if order := c.Order([]Key{{Principal: 1, Class: Input}, input}); order[0] != 1 {
		t.Error("the backlog puts the input behind a player that has used more on input")
	}
	other, own := c.Enqueue(Key{Principal: 1, Class: Input}), c.Enqueue(input)
	busy.Finish(time.Microsecond, 0)
	select {
	case r := <-own.Ready():
		r.Finish(0, 0)
	case <-other.Ready():
		t.Fatal("the turn went to a player that has used more on input")
	}
	idle.Finish(0, 0)
}

// TestBackgroundRunsBesideSuspendedCommands verifies that a principal's other
// background work goes on while the rest of its commands always waits too.
func TestBackgroundRunsBesideSuspendedCommands(t *testing.T) {
	const steps = 2000
	c := New(Options{Limit: 2})
	keys := []Key{
		{Principal: 249, Class: Background},
		{Principal: 249, Class: Background, Command: true},
		{Principal: 1, Class: Input},
		{Principal: 2, Class: Input},
	}
	waiting := make([]*Request, len(keys))
	for i, key := range keys {
		waiting[i] = c.Enqueue(key)
	}
	turns := make([]int, len(keys))
	var active []*Reservation
	for range steps {
		for i, q := range waiting {
			select {
			case r := <-q.Ready():
				turns[i]++
				active = append(active, r)
				waiting[i] = c.Enqueue(keys[i])
			default:
			}
		}
		active[0].Finish(time.Millisecond, 0)
		active = active[1:]
	}
	t.Logf("turns: background %d, suspended commands %d, other players %d and %d", turns[0], turns[1], turns[2], turns[3])
	if turns[0] < steps/50 {
		t.Errorf("background work got %d of %d turns beside its player's suspended commands", turns[0], steps)
	}
}
