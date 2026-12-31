package store

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// retrySlot is the unit of lookup. Map entries share their property's
// bucket and WAIF fields share their identity's bucket. A nil part covers
// the entire bucket, including future entries.
type retrySlot struct {
	kind ConflictKind
	slot propertyWriteKey
}

type retryKey struct {
	retrySlot
	part *types.Value
}

// databaseReads stands for every state outside the store: a writer reaches its
// effect boundary before the databases its statement writes are known.
var databaseReads = retryKey{retrySlot: retrySlot{ConflictExternal, propertyWriteKey{objID: types.ObjNothing}}}

func retryProperty(slot propertyWriteKey) retryKey {
	return retryKey{retrySlot: retrySlot{ConflictProperty, slot}}
}

func (k retryKey) overlaps(other retryKey) bool {
	if k.retrySlot != other.retrySlot {
		return false
	}
	if k.part == nil || other.part == nil {
		return true
	}
	if k.kind == ConflictWaif {
		return k.part.Identical(*other.part)
	}
	return types.MapKeysEqual(*k.part, *other.part)
}

// RetryGuard gives an expensive retry priority over writers of the
// resources it just lost. It is a scheduling hint, never a validation exemption.
// Already publishing writers, direct effects and unpredicted dependencies can
// still win. The runtime retains the final exclusive attempt for progress.
type RetryGuard struct {
	table       *retryKeyTable
	keys        []retryKey
	start, id   int64
	ready, done chan struct{}
}

// Only contended retries register. Install the entire set or none of it:
// two retries that discovered keys in opposite orders cannot deadlock.
type retryKeyTable struct {
	active  atomic.Int64
	mu      sync.Mutex
	held    map[retrySlot][]*RetryGuard
	waiting []*RetryGuard
}

// ReserveConflicts keeps the union of observed hot keys across a slice's
// attempts. Otherwise losing A, then B, can discard protection for A. The
// guard owns a snapshot of the prediction until the attempt releases it.
func (tx *StoreTxn) ReserveConflicts(ctx context.Context, start, id int64) (*RetryGuard, error) {
	if tx == nil || tx.meta == nil || tx.commitControl == nil {
		return nil, nil
	}
	control := tx.commitControl
	eligible := false
	for _, c := range tx.meta.conflicts {
		if c.Missing {
			continue
		}
		kind := c.Kind
		switch kind {
		case ConflictMapKey:
			kind = ConflictProperty
		case ConflictProperty, ConflictWaif, ConflictRelationship, ConflictScalar, ConflictExternal:
		default:
			continue
		}
		eligible = true
		k := retryKey{retrySlot{kind, propertyWriteKey{c.ObjID, c.Name}}, c.retryPart}
		if kind == ConflictExternal {
			k = databaseReads
		}
		if slices.ContainsFunc(control.predicted, func(prev retryKey) bool { return prev.overlaps(k) && (prev.part == nil || k.part != nil) }) {
			continue
		}
		if k.part == nil {
			control.predicted = slices.DeleteFunc(control.predicted, k.overlaps)
		} else {
			// The failed attempt can release or reuse its map read slice.
			value := *k.part
			k.part = &value
		}
		control.predicted = append(control.predicted, k)
	}
	if !eligible {
		return nil, nil
	}
	return tx.store.retryKeys.reserveIdle(ctx, slices.Clone(control.predicted), start, id, control.Foreground, control.Idle)
}

func (k retryKey) conflictsWith(g *RetryGuard) bool {
	return slices.ContainsFunc(g.keys, k.overlaps)
}

func (q *retryKeyTable) busy(keys []retryKey, earlier []*RetryGuard) bool {
	for _, k := range keys {
		if k.kind == ConflictExternal {
			continue // Readers do not clash. Only a write waits (WaitForDatabaseRetries).
		}
		if slices.ContainsFunc(q.held[k.retrySlot], k.conflictsWith) || slices.ContainsFunc(earlier, k.conflictsWith) {
			return true
		}
	}
	return false
}

func (q *retryKeyTable) reserve(ctx context.Context, keys []retryKey, start, id int64, try bool) (*RetryGuard, error) {
	return q.reserveIdle(ctx, keys, start, id, try, nil)
}

// reserveIdle is reserve that reports its wait, if it has to wait, to idle.
func (q *retryKeyTable) reserveIdle(ctx context.Context, keys []retryKey, start, id int64, try bool, idle func() func()) (*RetryGuard, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g := &RetryGuard{q, keys, start, id, make(chan struct{}), make(chan struct{})}
	q.mu.Lock()
	// Never park an input behind a long-running background task. Do not
	// jump an existing queue either. A busy command can retry normally.
	if try && q.busy(keys, q.waiting) {
		q.mu.Unlock()
		return nil, nil
	}
	if q.held == nil {
		q.held = make(map[retrySlot][]*RetryGuard)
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
	if idle != nil {
		select {
		case <-g.ready:
		default:
			defer idle()()
		}
	}
	select {
	case <-g.ready:
		isolationprobe.Note("reserved-retry")
		return g, nil
	case <-ctx.Done():
		q.mu.Lock()
		for i, w := range q.waiting {
			if w == g {
				q.waiting = slices.Delete(q.waiting, i, i+1)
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
	keep := q.waiting[:0]
	for _, g := range q.waiting {
		if q.busy(g.keys, keep) {
			keep = append(keep, g)
			continue
		}
		for _, k := range g.keys {
			if !slices.Contains(q.held[k.retrySlot], g) {
				q.held[k.retrySlot] = append(q.held[k.retrySlot], g)
			}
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
		owners := slices.DeleteFunc(q.held[k.retrySlot], func(owner *RetryGuard) bool { return owner == g })
		if len(owners) == 0 {
			delete(q.held, k.retrySlot)
		} else {
			q.held[k.retrySlot] = owners
		}
	}
	q.active.Add(-1)
	close(g.done)
	q.grantLocked()
	q.mu.Unlock()
}

func (tx *StoreTxn) waitForRetryKeys() error {
	if tx.gateExempt || tx.commitControl == nil || len(tx.propertyWrites) == 0 && len(tx.waifs) == 0 && tx.staged == nil {
		return nil
	}
	own := tx.commitControl.Retry
	if own == nil && tx.commitControl.Foreground {
		return nil // An ordinary command never queues behind a retry.
	}
	q := &tx.store.retryKeys
	if q.active.Load() == 0 {
		return nil
	}
	q.mu.Lock()
	var owners []*RetryGuard
	observe := func(k retryKey) {
		for _, g := range q.held[k.retrySlot] {
			if g != own && k.conflictsWith(g) && !slices.Contains(owners, g) {
				owners = append(owners, g)
			}
		}
	}
	for key := range tx.propertyWrites {
		k := retryProperty(key)
		if st := tx.mapKeys[propertyReadKey(key)]; st != nil && !st.hasDelta && len(st.written) > 0 {
			for i := range st.written {
				k.part = &st.written[i]
				observe(k)
			}
		} else {
			observe(k)
		}
	}
	if tx.staged != nil {
		for id := range tx.staged.scalarWrites {
			observe(retryKey{retrySlot: retrySlot{ConflictScalar, propertyWriteKey{objID: id}}})
		}
		for id := range tx.staged.relationshipWrites {
			observe(retryKey{retrySlot: retrySlot{ConflictRelationship, propertyWriteKey{objID: id}}})
		}
	}
	for id, image := range tx.waifs {
		if image.staged == nil {
			continue
		}
		k := retryKey{retrySlot: retrySlot{ConflictWaif, propertyWriteKey{types.ObjNothing, id.String()}}}
		if image.whole || len(image.fields) == 0 {
			observe(k)
			continue
		}
		for name, written := range image.fields {
			if written {
				v := types.NewStr(name)
				k.part = &v
				observe(k)
			}
		}
	}
	q.mu.Unlock()
	return tx.waitForRetries(owners)
}

// WaitForDatabaseRetries lets the tasks that reserved their database reads
// finish before tx's slice writes a database. Call it before the slice
// publishes, when it can still be abandoned.
func (tx *StoreTxn) WaitForDatabaseRetries() error {
	if tx.gateExempt || tx.commitControl == nil || tx.commitControl.Foreground {
		return nil // An ordinary command never queues behind a retry.
	}
	q := &tx.store.retryKeys
	if q.active.Load() == 0 {
		return nil
	}
	q.mu.Lock()
	owners := slices.Clone(q.held[databaseReads.retrySlot])
	q.mu.Unlock()
	return tx.waitForRetries(slices.DeleteFunc(owners, func(g *RetryGuard) bool { return g == tx.commitControl.Retry }))
}

func (tx *StoreTxn) waitForRetries(owners []*RetryGuard) error {
	if len(owners) == 0 {
		return nil
	}
	// Never wait while holding a different reservation. Two attempts can
	// discover one another's keys in opposite orders. Give up our hint
	// before waiting on this finite set, then validate normally. New
	// arrivals cannot extend the wait.
	tx.commitControl.Retry.Release()
	ctx := tx.commitContextOrBackground()
	if idle := tx.commitControl.Idle; idle != nil {
		defer idle()()
	}
	for _, blocked := range owners {
		select {
		case <-blocked.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
