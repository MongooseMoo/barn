package store

import (
	"context"
	"sync"
	"sync/atomic"
)

// RetryGuard gives an expensive retry priority over ordinary writers of the
// properties it just lost. It is a scheduling hint, never a validation exemption.
// Already publishing writers, direct effects and unpredicted dependencies can
// still win. The runtime retains the final exclusive attempt for progress.
type RetryGuard struct {
	table       *retryKeyTable
	keys        []propertyWriteKey
	start, id   int64
	ready, done chan struct{}
}

// Only contended retries register. Install the entire set or none of it:
// two retries that discovered keys in opposite orders cannot deadlock.
type retryKeyTable struct {
	active  atomic.Int64
	mu      sync.Mutex
	held    map[propertyWriteKey]*RetryGuard
	waiting []*RetryGuard
}

// ReserveConflicts uses the last failed validation, even without diagnostics.
func (tx *StoreTxn) ReserveConflicts(ctx context.Context, start, id int64) (*RetryGuard, error) {
	if tx == nil || tx.meta == nil {
		return nil, nil
	}
	var keys []propertyWriteKey
	for _, c := range tx.meta.conflicts {
		if c.Kind == ConflictProperty && !c.Missing {
			keys = append(keys, propertyWriteKey{c.ObjID, c.Name})
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	return tx.store.retryKeys.reserve(ctx, keys, start, id)
}

func (q *retryKeyTable) reserve(ctx context.Context, keys []propertyWriteKey, start, id int64) (*RetryGuard, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g := &RetryGuard{q, keys, start, id, make(chan struct{}), make(chan struct{})}
	q.mu.Lock()
	if q.held == nil {
		q.held = make(map[propertyWriteKey]*RetryGuard)
	}
	i := len(q.waiting)
	q.waiting = append(q.waiting, g)
	for i > 0 {
		prev := q.waiting[i-1]
		if prev.start < start || (prev.start == start && prev.id <= id) {
			break
		}
		q.waiting[i] = prev
		i--
	}
	q.waiting[i] = g
	q.grantLocked()
	q.mu.Unlock()
	select {
	case <-g.ready:
		return g, nil
	case <-ctx.Done():
		q.mu.Lock()
		for i, w := range q.waiting {
			if w == g {
				q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
				q.grantLocked()
				q.mu.Unlock()
				return nil, ctx.Err()
			}
		}
		q.mu.Unlock()
		g.Release()
		return nil, ctx.Err()
	}
}

func (q *retryKeyTable) grantLocked() {
	var earlier map[propertyWriteKey]bool
	keep := q.waiting[:0]
	for _, g := range q.waiting {
		busy := false
		for _, k := range g.keys {
			if q.held[k] != nil || earlier[k] {
				busy = true
				break
			}
		}
		if busy {
			if earlier == nil {
				earlier = make(map[propertyWriteKey]bool)
			}
			for _, k := range g.keys {
				earlier[k] = true
			}
			keep = append(keep, g)
			continue
		}
		for _, k := range g.keys {
			q.held[k] = g
		}
		q.active.Add(1)
		close(g.ready)
	}
	clear(q.waiting[len(keep):])
	q.waiting = keep
}

// Release wakes queued attempts and any publishers waiting on this owner.
func (g *RetryGuard) Release() {
	if g == nil || g.table == nil {
		return
	}
	q := g.table
	q.mu.Lock()
	g.table = nil
	for _, k := range g.keys {
		delete(q.held, k)
	}
	q.active.Add(-1)
	close(g.done)
	q.grantLocked()
	q.mu.Unlock()
}

func (tx *StoreTxn) waitForRetryKeys() error {
	if tx.gateExempt || tx.commitControl == nil || tx.commitControl.Foreground || tx.commitControl.Retry != nil || len(tx.propertyWrites) == 0 {
		return nil
	}
	q := &tx.store.retryKeys
	if q.active.Load() == 0 {
		return nil
	}
	q.mu.Lock()
	var blocked *RetryGuard
	for key := range tx.propertyWrites {
		if blocked = q.held[key]; blocked != nil {
			break
		}
	}
	q.mu.Unlock()
	// Wait for just this owner. A continuous stream of reservations must not
	// starve a publisher. Validation still runs after every wait.
	if blocked != nil {
		ctx := tx.commitContextOrBackground()
		select {
		case <-blocked.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
