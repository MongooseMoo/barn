package admission

import (
	"context"
	"testing"
)

type immediateGrantContext struct {
	context.Context
	t           *testing.T
	afterGrant  func()
	errorChecks int
}

func (c *immediateGrantContext) Done() <-chan struct{} {
	c.t.Fatal("uncontended acquisition requested a cancellation channel")
	return nil
}

func (c *immediateGrantContext) Err() error {
	c.errorChecks++
	if c.errorChecks == 2 && c.afterGrant != nil {
		c.afterGrant()
	}
	return c.Context.Err()
}

func TestUncontendedGrantDoesNotRequestCancellationChannel(t *testing.T) {
	c := New(Options{Limit: 1})
	ctx := &immediateGrantContext{Context: context.Background(), t: t}
	scope, err := c.Enter(ctx, Key{Principal: 1})
	if err != nil {
		t.Fatal(err)
	}
	scope.Finish()
	if got := c.Snapshot(); got.Active != 0 || got.Queued != 0 {
		t.Fatalf("finished direct grant remained in admission: %+v", got)
	}
}

func TestUncontendedGrantRefundsCancellationBeforeHandoff(t *testing.T) {
	c := New(Options{Limit: 1})
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &immediateGrantContext{Context: base, t: t}
	ctx.afterGrant = func() {
		if s := c.Snapshot(); s.Active != 1 || s.Queued != 0 {
			t.Fatalf("cancellation did not race the direct grant: %+v", s)
		}
		cancel()
	}
	if r, err := c.Acquire(ctx, Key{Principal: 1, Class: Background}); r != nil || err != context.Canceled {
		t.Fatalf("canceled acquisition = %v, %v", r, err)
	}
	if got := c.Snapshot(); got.Active != 0 || got.Queued != 0 || got.Service != 0 || c.background != 0 {
		t.Fatalf("canceled grant was not fully refunded: %+v; background %d", got, c.background)
	}
}

func BenchmarkEnterUncontended(b *testing.B) {
	c := New(Options{Limit: 1})
	key := Key{Principal: 1, Class: Input}
	b.ReportAllocs()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		scope, err := c.Enter(ctx, key)
		if err != nil {
			b.Fatal(err)
		}
		scope.Start()
		scope.Finish()
		cancel()
	}
}
