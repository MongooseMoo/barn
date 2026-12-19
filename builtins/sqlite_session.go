//go:build !tamago

package builtins

import "sync"

// sqliteSession is a session's sqlite_open() handle table.
type sqliteSession struct {
	openMu  sync.Mutex // serializes opens and coordinates with session shutdown
	mu      sync.Mutex
	nextID  int64
	handles map[int64]*sqliteHandle
	order   sqliteHandleOrder
}

func (s *sqliteSession) init() {
	s.nextID, s.handles = 1, make(map[int64]*sqliteHandle)
}

// close interrupts and closes every open handle, waiting for operations in
// flight, and resets the table.
func (s *sqliteSession) close() (errs []error) {
	s.openMu.Lock()
	s.mu.Lock()
	handles := s.handles
	s.handles = make(map[int64]*sqliteHandle)
	s.order.list = nil
	s.nextID = 1
	s.mu.Unlock()
	s.openMu.Unlock()
	for _, h := range handles {
		h.mu.Lock()
		if !h.closed {
			sqliteInterruptLocked(h)
		}
		h.closed = true
		h.cond.Broadcast()
		for h.activeOps > 0 {
			h.cond.Wait()
		}
		h.mu.Unlock()
		if err := closeSQLiteConnection(h); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}
