package admission

import (
	"testing"
	"time"
)

// A command's slices around a yin() keep one permit: a request that waits gets
// the next one only when the command has ended.
func TestCarriedPermitIsNotGrantedToAWaiter(t *testing.T) {
	c := New(Options{Limit: 1})
	command := Key{Principal: 2, Class: Background, Command: true}
	scope := c.TryEnter(command)
	waiter := c.Enqueue(Key{Principal: 3, Class: Background})
	scope.Start()
	scope.AllowCarry()
	scope.Carry()
	scope.Finish() // the slice's own deferred Finish
	if stats := c.Snapshot(); stats.Active != 1 || stats.Queued != 1 || stats.Service == 0 {
		t.Fatalf("after a carried slice: %+v, want its service charged, its permit kept and the waiter queued", stats)
	}
	if !scope.TakeCarried() || !scope.For(command) {
		t.Fatal("the dispatcher did not get the carried permit")
	}
	service := c.Snapshot().Service
	scope.Finish() // the command does not go on
	select {
	case r := <-waiter.Ready():
		r.Finish(time.Millisecond, 0)
	default:
		t.Fatal("the waiter did not get the returned permit")
	}
	if stats := c.Snapshot(); stats.Active != 0 || stats.Service != service+time.Millisecond {
		t.Fatalf("at the end: %+v, want nothing active and no charge for the unused permit", stats)
	}
}

// Nobody settles a permit carried by a slice the dispatcher did not start.
func TestCarryWithoutADispatcherFinishes(t *testing.T) {
	c := New(Options{Limit: 1})
	scope := c.TryEnter(Key{Principal: 2, Class: Background, Command: true})
	scope.Start()
	scope.Carry()
	if stats := c.Snapshot(); stats.Active != 0 || scope.TakeCarried() {
		t.Fatalf("%+v, want the permit returned", stats)
	}
}

// Carrying a permit does not start a new quantum: a waiter gets its turn once
// the command has run for one, however many slices it took.
func TestCarriedSlicesShareOneQuantum(t *testing.T) {
	c := New(Options{Limit: 1})
	scope := c.TryEnter(Key{Principal: 2, Class: Background, Command: true})
	waiter := c.Enqueue(Key{Principal: 3, Class: Input})
	granted := make(chan time.Time, 1)
	go func() {
		r := <-waiter.Ready()
		granted <- time.Now()
		r.Finish(time.Microsecond, 0)
	}()
	begun := time.Now()
	for time.Since(begun) < 4*Quantum && len(granted) == 0 {
		scope.Start()
		for slice := time.Now(); time.Since(slice) < Quantum/2; {
			scope.Yield(nil)
		}
		scope.AllowCarry()
		scope.Carry()
		if !scope.TakeCarried() {
			t.Fatal("the slice did not carry its permit")
		}
	}
	scope.Finish()
	if waited := (<-granted).Sub(begun); waited > 2*Quantum {
		t.Errorf("a request waited %v beside carried slices of %v each, want about %v", waited, Quantum/2, Quantum)
	}
}
