package server

import (
	"context"
	"sync"
)

const maxPendingTransportInputs = 16

// transportInputBuffer applies backpressure only to this connection's reader.
// The decoder may hold one additional input while waiting. Forced input never
// waits on this budget, so a running task cannot block its own dispatcher.
type transportInputBuffer struct {
	mu           sync.Mutex
	count, bytes int
	waiting      bool
	pausing      bool // the reader is to stop, so acquire admits nothing
	changed      chan struct{}
}

func newTransportInputBuffer() *transportInputBuffer {
	return &transportInputBuffer{changed: make(chan struct{}, 1)}
}

func (b *transportInputBuffer) acquire(ctx, connection context.Context, size int) bool {
	// Each buffer has one transport reader. Keep the observed wait state
	// until that reader is admitted or the connection closes.
	waited := false
	defer func() {
		if waited {
			b.mu.Lock()
			b.waiting = false
			b.mu.Unlock()
		}
	}()
	for {
		if ctx.Err() != nil || connection.Err() != nil {
			return false
		}
		b.mu.Lock()
		if b.pausing {
			b.mu.Unlock()
			return false
		}
		// An already-decoded oversized transport message may enter alone. This
		// budget must not introduce a new protocol framing/line-size policy.
		if b.count < maxPendingTransportInputs && (b.bytes == 0 || size <= maxLineBytes-b.bytes) {
			b.count++
			b.bytes += size
			b.mu.Unlock()
			return true
		}
		b.waiting = true
		waited = true
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-connection.Done():
			return false
		case <-b.changed:
		}
	}
}

func (b *transportInputBuffer) suspended() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.waiting
}

func (b *transportInputBuffer) setPausing(pausing bool) {
	b.mu.Lock()
	b.pausing = pausing
	b.mu.Unlock()
	b.wake()
}

// reserve takes room for an input that another process had admitted.
func (b *transportInputBuffer) reserve(size int) {
	b.mu.Lock()
	b.count++
	b.bytes += size
	b.mu.Unlock()
}

func (b *transportInputBuffer) release(size int) {
	b.mu.Lock()
	b.count--
	b.bytes -= size
	b.mu.Unlock()
	b.wake()
}

func (b *transportInputBuffer) wake() {
	select {
	case b.changed <- struct{}{}:
	default:
	}
}
