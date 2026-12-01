package commitgate

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waitQueued(t *testing.T, g *Gate, n int) {
	t.Helper()
	until := time.Now().Add(time.Second)
	for g.Queued() != n {
		if time.Now().After(until) {
			t.Fatalf("queued = %d, want %d", g.Queued(), n)
		}
		runtime.Gosched()
	}
}

// A tracked exclusive request records the labelled owner and the requests
// queued in front of it (an untracked exclusive one as unlabeled); a tracked
// shared request granted at once is not blocked, one queued behind the
// exclusive owner is; untracked requests record nothing.
func TestGrantRecordsAheadAndBlocked(t *testing.T) {
	var g Gate
	ctx := context.Background()
	holder, _ := g.AcquireTracked(ctx, Exclusive, "#9655:arm by #0:bf_exec exec()")
	acquire := func(mode Mode, tracked bool, label any) chan *Grant {
		n := g.Queued()
		ch := make(chan *Grant, 1)
		go func() {
			var r *Grant
			if tracked {
				r, _ = g.AcquireTracked(ctx, mode, label)
			} else {
				r, _ = g.Acquire(ctx, mode)
			}
			ch <- r
		}()
		waitQueued(t, &g, n+1)
		return ch
	}
	shared := acquire(Shared, true, nil)
	untrackedShared := acquire(Shared, false, nil)
	queuedWriter := acquire(Exclusive, true, "#2:say by retry budget spent")
	untrackedWriter := acquire(Exclusive, false, nil)
	last := acquire(Exclusive, true, "last")

	holder.Release()
	for _, ch := range []chan *Grant{shared, untrackedShared} {
		s := <-ch
		if want := s.tracked != nil; s.Blocked() != want {
			t.Errorf("shared request (tracked %v) queued behind the exclusive owner: blocked %v", want, s.Blocked())
		}
		s.Release()
	}
	w := <-queuedWriter
	if got := w.Ahead(); got.Holder != "#9655:arm by #0:bf_exec exec()" || got.Depth != 2 || got.Shared != 2 || len(got.Exclusive) != 0 {
		t.Errorf("queued writer ahead = %+v", got)
	}
	w.Release()
	u := <-untrackedWriter
	if got := u.Ahead(); got.Depth != 0 || got.Holder != nil || u.Blocked() {
		t.Errorf("untracked writer recorded ahead %+v blocked %v", got, u.Blocked())
	}
	u.Release()
	l := <-last
	defer l.Release()
	got := l.Ahead()
	if !got.HolderExclusive || got.Holder != "#9655:arm by #0:bf_exec exec()" || got.Depth != 4 ||
		got.Shared != 2 || len(got.Exclusive) != 2 || got.Exclusive[0] != "#2:say by retry budget spent" || got.Exclusive[1] != nil {
		t.Errorf("ahead = %+v", got)
	}
	if holder.Blocked() {
		t.Error("an exclusive grant taken on an idle gate is blocked")
	}
}

// An untracked exclusive owner after a tracked one is unlabeled to a tracked
// request, not named by the earlier owner's label.
func TestUntrackedOwnerIsUnlabeled(t *testing.T) {
	var g Gate
	ctx := context.Background()
	first, _ := g.AcquireTracked(ctx, Exclusive, "first")
	first.Release()
	owner, _ := g.Acquire(ctx, Exclusive)
	ch := make(chan *Grant, 1)
	go func() { r, _ := g.AcquireTracked(ctx, Exclusive, "next"); ch <- r }()
	waitQueued(t, &g, 1)
	owner.Release()
	r := <-ch
	defer r.Release()
	if a := r.Ahead(); !a.HolderExclusive || a.Holder != nil || !r.Blocked() {
		t.Errorf("ahead %+v blocked %v, want an unlabeled exclusive owner", a, r.Blocked())
	}
}

// Ahead looks at no more than maxAheadScan queued requests and names no more
// than MaxAheadLabels exclusive ones; the rest are counted.
func TestAheadIsBounded(t *testing.T) {
	var g Gate
	ctx := context.Background()
	holder, _ := g.AcquireTracked(ctx, Exclusive, "holder")
	queued := maxAheadScan + 5
	grants := make(chan *Grant, queued+1)
	for i := range queued {
		go func() { r, _ := g.AcquireTracked(ctx, Exclusive, i); grants <- r }()
		waitQueued(t, &g, i+1)
	}
	go func() { r, _ := g.AcquireTracked(ctx, Exclusive, "last"); grants <- r }()
	waitQueued(t, &g, queued+1)
	holder.Release()
	for range queued + 1 {
		r := <-grants
		if r.tracked.label == "last" {
			a := r.Ahead()
			if a.Depth != queued || len(a.Exclusive) != MaxAheadLabels || a.ExclusiveMore != maxAheadScan-MaxAheadLabels || a.Unscanned != 5 {
				t.Errorf("ahead depth %d labels %d more %d unscanned %d", a.Depth, len(a.Exclusive), a.ExclusiveMore, a.Unscanned)
			}
		}
		r.Release()
	}
}

func TestFIFOSharedCohortsCannotPassOlderExclusive(t *testing.T) {
	var g Gate
	holder, _ := g.Acquire(context.Background(), Exclusive)
	first := make(chan *Grant, 1)
	writer := make(chan *Grant, 1)
	last := make(chan *Grant, 1)
	go func() { r, _ := g.Acquire(context.Background(), Shared); first <- r }()
	waitQueued(t, &g, 1)
	go func() { r, _ := g.Acquire(context.Background(), Exclusive); writer <- r }()
	waitQueued(t, &g, 2)
	go func() { r, _ := g.Acquire(context.Background(), Shared); last <- r }()
	waitQueued(t, &g, 3)
	holder.Release()
	r := <-first
	select {
	case <-writer:
		t.Fatal("writer overlapped reader")
	default:
	}
	select {
	case <-last:
		t.Fatal("reader overtook writer")
	default:
	}
	r.Release()
	w := <-writer
	select {
	case <-last:
		t.Fatal("reader overlapped writer")
	default:
	}
	w.Release()
	(<-last).Release()
	if g.Queued() != 0 {
		t.Fatal("queue not drained")
	}
}

func TestCancellationDoesNotUnlockAnOwner(t *testing.T) {
	var g Gate
	ctx, cancel := context.WithCancel(context.Background())
	holder, _ := g.Acquire(ctx, Exclusive)
	cancel()
	waitCtx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { _, err := g.AcquireTracked(waitCtx, Shared, "cancelled waiter"); done <- err }()
	waitQueued(t, &g, 1)
	g.mu.Lock()
	backing := g.queue
	g.mu.Unlock()
	stop()
	if err := <-done; err != context.Canceled {
		t.Fatalf("cancel = %v", err)
	}
	if g.Queued() != 0 {
		t.Fatal("cancelled waiter retained")
	}
	if backing[0] != nil {
		t.Fatal("vacated queue slot retains the cancelled grant")
	}
	if !holder.Release() || holder.Release() {
		t.Fatal("release must consume ownership exactly once")
	}
	next, err := g.Acquire(context.Background(), Exclusive)
	if err != nil {
		t.Fatal(err)
	}
	next.Release()
}

func TestSharedCohortAndCancelledWriter(t *testing.T) {
	var g Gate
	first, _ := g.Acquire(context.Background(), Shared)
	ctx, cancel := context.WithCancel(context.Background())
	writer := make(chan error, 1)
	go func() { _, err := g.Acquire(ctx, Exclusive); writer <- err }()
	waitQueued(t, &g, 1)
	reader := make(chan *Grant, 1)
	go func() { r, _ := g.Acquire(context.Background(), Shared); reader <- r }()
	waitQueued(t, &g, 2)
	cancel()
	if err := <-writer; err != context.Canceled {
		t.Fatal(err)
	}
	// Removing the writer joins this reader to the existing shared cohort.
	second := <-reader
	if !first.Owns(&g, Shared) || !second.Owns(&g, Shared) {
		t.Fatal("shared cohort not active")
	}
	second.Release()
	first.Release()
}

func TestGrantCancellationRaceLeavesGateReusable(t *testing.T) {
	for i := 0; i < 100; i++ {
		var g Gate
		held, _ := g.Acquire(context.Background(), Exclusive)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r, err := g.Acquire(ctx, Shared)
			if err == nil {
				r.Release()
			}
		}()
		cancel()
		held.Release()
		<-done
		ctx2, stop := context.WithTimeout(context.Background(), time.Second)
		next, err := g.Acquire(ctx2, Exclusive)
		stop()
		if err != nil {
			t.Fatal(err)
		}
		next.Release()
	}
}

// An idle gate grants at once without queueing: shared requests join one
// cohort, an exclusive one waits for none of it once it is gone and moves the
// exclusive generation to odd while held and back to even on release, and
// each grant releases exactly once.
func TestIdleGateGrantsAtOnce(t *testing.T) {
	var g Gate
	ctx := context.Background()
	a, err := g.Acquire(ctx, Shared)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.AcquireTracked(ctx, Shared, "b")
	if err != nil {
		t.Fatal(err)
	}
	if g.Queued() != 0 || !a.Owns(&g, Shared) || !b.Owns(&g, Shared) || b.Blocked() {
		t.Fatal("shared requests on an idle gate not granted at once")
	}
	if !a.Release() || a.Release() || !b.Release() || b.Release() {
		t.Fatal("release must consume ownership exactly once")
	}
	gen := g.ExclusiveGeneration()
	w, err := g.AcquireTracked(ctx, Exclusive, "w")
	if err != nil {
		t.Fatal(err)
	}
	if !w.Owns(&g, Exclusive) || w.Blocked() || g.ExclusiveGeneration() != gen+1 || gen%2 != 0 {
		t.Fatal("exclusive request on an idle gate not granted at once")
	}
	if ahead := w.Ahead(); ahead.HolderExclusive || ahead.SharedOwners != 0 || ahead.Depth != 0 {
		t.Fatalf("ahead = %+v, want nothing", ahead)
	}
	// While w holds the gate a tracked exclusive request names it as holder.
	queued := make(chan *Grant, 1)
	go func() { r, _ := g.AcquireTracked(ctx, Exclusive, "x"); queued <- r }()
	waitQueued(t, &g, 1)
	if !w.Release() {
		t.Fatal("release failed")
	}
	x := <-queued
	if a := x.Ahead(); !x.Blocked() || a.Holder != "w" {
		t.Fatalf("queued request: blocked = %v, ahead = %+v", x.Blocked(), a)
	}
	x.Release()
	if g.ExclusiveGeneration() != gen+4 {
		t.Fatalf("generation = %d, want %d", g.ExclusiveGeneration(), gen+4)
	}
}

// A request granted at once whose context is cancelled before it returns
// gives the grant back, as a queued one does.
func TestImmediateGrantObservesLateCancellation(t *testing.T) {
	for _, mode := range []Mode{Shared, Exclusive} {
		var g Gate
		ctx := &cancelAfterEnqueue{Context: context.Background()}
		if r, err := g.Acquire(ctx, mode); err != context.Canceled || r != nil {
			t.Fatalf("mode %d: grant = %v, err = %v", mode, r, err)
		}
		if g.activeReaders() != 0 || g.hasWriter() || atomic.LoadUint64(&g.state)&gateSlowBit != 0 || g.ExclusiveGeneration()%2 != 0 {
			t.Fatalf("mode %d: cancelled grant still held (state=%#x)", mode, atomic.LoadUint64(&g.state))
		}
		next, err := g.Acquire(context.Background(), Exclusive)
		if err != nil {
			t.Fatal(err)
		}
		next.Release()
	}
}

// Hammer fast-path Shared/Exclusive, tracked acquisitions, cancellations, Owns,
// and ExclusiveGeneration concurrently under -race to exercise every fast/slow
// state transition.
func TestConcurrentFastAndSlowTransitions(t *testing.T) {
	var g Gate
	var activeReaders, activeWriters atomic.Int32
	var wg sync.WaitGroup
	for worker := range 16 {
		wg.Go(func() {
			for i := range 200 {
				var (
					r   *Grant
					err error
				)
				mode := Shared
				if (worker+i)%4 == 0 {
					mode = Exclusive
				}
				ctx := context.Background()
				var cancel context.CancelFunc
				if (worker+i)%7 == 0 {
					ctx, cancel = context.WithCancel(ctx)
					go func() {
						runtime.Gosched()
						cancel()
					}()
				}
				if (worker+i)%5 == 0 {
					r, err = g.AcquireTracked(ctx, mode, worker)
				} else {
					r, err = g.Acquire(ctx, mode)
				}
				if cancel != nil {
					cancel()
				}
				if err != nil {
					continue
				}
				if !r.Owns(&g, mode) {
					t.Errorf("worker %d: grant does not own gate in mode %d", worker, mode)
				}
				if mode == Exclusive {
					if g.ExclusiveGeneration()%2 != 1 {
						t.Errorf("worker %d: ExclusiveGeneration even while holding exclusive", worker)
					}
					if activeWriters.Add(1) != 1 || activeReaders.Load() != 0 {
						t.Errorf("worker %d: exclusive overlapped writers=%d readers=%d", worker, activeWriters.Load(), activeReaders.Load())
					}
					runtime.Gosched()
					activeWriters.Add(-1)
				} else {
					if activeWriters.Load() != 0 {
						t.Errorf("worker %d: shared overlapped active writer", worker)
					}
					activeReaders.Add(1)
					runtime.Gosched()
					activeReaders.Add(-1)
				}
				if !r.Release() || r.Release() {
					t.Errorf("worker %d: Release did not consume ownership once", worker)
				}
				if r.Owns(&g, mode) {
					t.Errorf("worker %d: grant still reports Owns after Release", worker)
				}
			}
		})
	}
	wg.Wait()
	if g.activeReaders() != 0 || g.hasWriter() || atomic.LoadUint64(&g.state)&gateSlowBit != 0 || g.Queued() != 0 || g.ExclusiveGeneration()%2 != 0 {
		t.Fatalf("gate leaked state after concurrent stress: state=%#x queued=%d", atomic.LoadUint64(&g.state), g.Queued())
	}
}

func TestGrantTicketIsStableAndUnique(t *testing.T) {
	var g Gate
	a, _ := g.Acquire(context.Background(), Shared)
	b, _ := g.Acquire(context.Background(), Shared)
	ta, tb := a.Ticket(), b.Ticket()
	if ta == 0 || tb == 0 || ta == tb || a.Ticket() != ta || b.Ticket() != tb {
		t.Fatalf("tickets = (%d, %d), want stable distinct nonzero values", ta, tb)
	}
	a.Release()
	b.Release()
}

func TestFullReaderCountQueuesUntilRelease(t *testing.T) {
	g := Gate{state: gateReaderMask}
	result := make(chan *Grant, 1)
	go func() {
		r, _ := g.AcquireTracked(context.Background(), Shared, nil)
		result <- r
	}()
	for g.Queued() == 0 {
		select {
		case <-result:
			t.Fatal("shared grant overflowed the packed reader count")
		default:
			runtime.Gosched()
		}
	}
	holder := &Grant{gate: &g, mode: Shared}
	holder.Release()
	r := <-result
	if !r.Blocked() || g.ExclusiveGeneration() != 0 || g.activeReaders() != int(gateReaderMask/gateReaderUnit) {
		t.Fatalf("unexpected state after granting queued reader: %#x", g.state)
	}
	r.Release()
}
