package admission

import (
	"context"
	"testing"
	"time"
)

// While a permit's owner waits for another task, only work that somebody waits for
// may use the permit. The owner goes on without asking for it again.
func TestIdlePermitServesAwaitedWorkOnly(t *testing.T) {
	c := New(Options{Limit: 1})
	owner, err := c.Enter(context.Background(), Key{Principal: 10, Class: Background})
	if err != nil {
		t.Fatal(err)
	}
	owner.Start()
	background := c.Enqueue(Key{Principal: 20, Class: Background})
	visitor := c.Enqueue(Key{Group: Anonymous, Class: Background, Command: true})
	granted := func(q *Request) *Reservation {
		select {
		case r := <-q.Ready():
			return r
		default:
			return nil
		}
	}
	if granted(visitor) != nil {
		t.Fatal("a busy permit was given away")
	}
	busy := owner.Idle()
	if granted(background) != nil {
		t.Fatal("background work used the idle permit")
	}
	first := granted(visitor)
	if first == nil {
		t.Fatal("awaited work did not get the idle permit")
	}
	input := c.Enqueue(Key{Principal: 30, Class: Input})
	if granted(input) != nil {
		t.Fatal("one idle permit served two tasks")
	}
	first.Finish(time.Millisecond, 0)
	second := granted(input)
	if second == nil {
		t.Fatal("the idle permit was not used again")
	}
	busy()
	third := c.Enqueue(Key{Principal: 40, Class: Input})
	second.Finish(time.Millisecond, 0)
	if granted(third) != nil || granted(background) != nil {
		t.Fatal("work started on a permit whose owner went on")
	}
	owner.Finish()
	for range 2 { // in the order the queue gives, one at a time
		x, y := granted(third), granted(background)
		if (x == nil) == (y == nil) {
			t.Fatal("the finished owner's permit was not passed on to one task")
		}
		if x == nil {
			x = y
		}
		x.Finish(time.Millisecond, 0)
	}
	if s := c.Snapshot(); s.Active != 0 || s.Queued != 0 {
		t.Fatalf("after = %+v", s)
	}
}

// A pause holds new work back from idle permits as from free ones.
func TestPauseHoldsIdlePermits(t *testing.T) {
	c := New(Options{Limit: 1})
	owner, err := c.Enter(context.Background(), Key{Principal: 10, Class: Input})
	if err != nil {
		t.Fatal(err)
	}
	owner.Start()
	paused := make(chan func(), 1)
	go func() {
		resume, err := c.Pause(context.Background())
		if err != nil {
			t.Error(err)
		}
		paused <- resume
	}()
	for held := false; !held; time.Sleep(time.Millisecond) {
		c.mu.Lock()
		held = c.inputHeld == 1
		c.mu.Unlock()
	}
	busy := owner.Idle()
	visitor := c.Enqueue(Key{Group: Anonymous, Class: Input})
	select {
	case <-visitor.Ready():
		t.Fatal("the pause let new work in")
	default:
	}
	busy()
	owner.Finish()
	(<-paused)()
	(<-visitor.Ready()).Finish(time.Millisecond, 0)
}
