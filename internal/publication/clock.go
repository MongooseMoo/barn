// Package publication assigns scalar snapshot timestamps at completion.
// An installer can be descheduled without reserving a place ahead of
// unrelated commits. All of its images share one Record.
package publication

import "sync/atomic"

// Clock has a usable zero value. A snapshot needs just one pointer load.
type Clock struct {
	head atomic.Pointer[Record]
}

// Record is private to an installer until it wins the head CAS. Its
// timestamp is immutable from then on. No record retains its predecessor.
type Record struct {
	clock  *Clock
	ts     uint64
	sealed atomic.Bool
}

func (c *Clock) Load() uint64 {
	if r := c.head.Load(); r != nil {
		return r.ts
	}
	return 0
}

func (c *Clock) Prepare() *Record { return &Record{clock: c} }

// Visible is safe during installation. Before displacing a record every
// successor seals it. Loading the head first closes the handoff race.
func (r *Record) Visible() bool {
	return r.clock.head.Load() == r || r.sealed.Load()
}

// Publish makes all prepared images visible at ts. A losing installer
// may restamp its still private images and try again.
func (r *Record) Publish(ts uint64) bool {
	c := r.clock
	prev := c.head.Load()
	if prev == nil {
		if ts != 1 {
			return false
		}
	} else {
		if prev.ts+1 != ts {
			return false
		}
		prev.sealed.Store(true)
	}
	r.ts = ts
	return c.head.CompareAndSwap(prev, r)
}

// Store advances the clock while concurrent publishers are excluded.
func (c *Clock) Store(ts uint64) {
	if prev := c.head.Load(); prev != nil {
		prev.sealed.Store(true)
	}
	c.head.Store(&Record{clock: c, ts: ts})
}
