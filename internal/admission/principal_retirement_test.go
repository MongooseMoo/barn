package admission

import (
	"fmt"
	"testing"
	"time"
)

func TestPrincipalRetirementReleasesHistoricalIdentities(t *testing.T) {
	c := New(Options{Limit: 1})
	for i := int64(1); i <= 100; i++ {
		r := <-c.Enqueue(Key{Principal: i}).Ready()
		r.Finish(time.Millisecond, 0)
	}
	last := Key{Principal: 100}
	if len(c.principals) != 1 || c.principals[last.identity()] != c.recentPrincipal {
		t.Fatalf("retained %d principals, want only the most recent", len(c.principals))
	}
	lastGrant := <-c.Enqueue(last).Ready()
	lastGrant.Finish(9*time.Millisecond, 0)
	if estimate := c.recentPrincipal.estimate[Input]; estimate != 2*time.Millisecond {
		t.Fatalf("returning principal lost its service estimate: %v", estimate)
	}
}

func TestPrincipalRetirementKeepsOutstandingServiceDebt(t *testing.T) {
	c := New(Options{Limit: 2})
	a := Key{Principal: 1}
	b := Key{Principal: 2}
	first := <-c.Enqueue(a).Ready()
	held := <-c.Enqueue(b).Ready()
	first.Finish(6*time.Millisecond, 0)

	if got := c.Order([]Key{a, b}); got[0] != 1 {
		t.Fatalf("returning principal escaped its service debt: order %v", got)
	}
	returning := <-c.Enqueue(a).Ready()
	if got := c.principals[a.identity()].settled; got != float64(6*time.Millisecond) {
		t.Fatalf("returning principal started at %v ns, want 6000000 ns", got)
	}
	returning.Finish(0, 0)
	held.Finish(6*time.Millisecond, 0)
	if len(c.principals) != 1 || c.principals[b.identity()] != c.recentPrincipal {
		t.Fatalf("retained %d principals after the watermark covered their debt, want only the most recent", len(c.principals))
	}
}

func TestPrincipalRetirementOnCancel(t *testing.T) {
	c := New(Options{Limit: 1})
	held := <-c.Enqueue(Key{Principal: 1}).Ready()
	waiter := Key{Principal: 2}
	q := c.Enqueue(waiter)
	if !q.Cancel() {
		t.Fatal("could not cancel queued request")
	}
	if c.principals[waiter.identity()] != nil {
		t.Fatal("cancelled request retained a principal with no debt")
	}
	held.Finish(time.Millisecond, 0)
}

func TestPrincipalRetirementReclaimsDebtInWatermarkOrder(t *testing.T) {
	c := New(Options{Limit: 2})
	held := <-c.Enqueue(Key{Principal: 1}).Ready()
	for i, ms := range []int{8, 2, 6, 4} {
		r := <-c.Enqueue(Key{Principal: int64(i + 2)}).Ready()
		r.Finish(time.Duration(ms)*time.Millisecond, 0)
	}
	returning := <-c.Enqueue(Key{Principal: 2}).Ready()
	waiting := c.Enqueue(Key{Principal: 4})
	if !waiting.Cancel() {
		t.Fatal("could not cancel queued return")
	}
	returning.Finish(0, 0)
	held.Finish(5*time.Millisecond, 0)
	for _, id := range []int64{2, 3, 4, 5} {
		_, retained := c.principals[Key{Principal: id}.identity()]
		wantRetained := id == 2 || id == 4
		if retained != wantRetained {
			t.Fatalf("principal %d retained = %t, want %t", id, retained, wantRetained)
		}
	}
	r := <-c.Enqueue(Key{Principal: 6}).Ready()
	r.Finish(3*time.Millisecond, 0)
	if len(c.principals) != 1 || c.principals[r.key.identity()] != c.recentPrincipal {
		t.Fatalf("retained %d principals after all debt was covered, want only the most recent", len(c.principals))
	}
}

func BenchmarkPrincipalSettlement(b *testing.B) {
	for _, history := range []int{0, 1000, 10000} {
		b.Run(fmt.Sprintf("history=%d", history), func(b *testing.B) {
			c := New(Options{Limit: 1})
			for i := 1; i <= history; i++ {
				r := <-c.Enqueue(Key{Principal: int64(i)}).Ready()
				r.Finish(time.Millisecond, 0)
			}
			key := Key{Principal: 0}
			b.ReportAllocs()
			for b.Loop() {
				r := <-c.Enqueue(key).Ready()
				r.Finish(time.Millisecond, 0)
			}
		})
	}
}
