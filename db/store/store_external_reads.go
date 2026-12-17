package store

import "github.com/MongooseMoo/barn/types"

// External reads let a task read state that lives outside the store (an
// SQLite database) without the exclusive commit gate, and still be
// serializable with the tasks that write that state.
//
// The store keeps one external write epoch. Whoever changes external state
// moves it after the change is made (BumpExternalWrites). A reader loads the
// epoch before it reads (ExternalWrites) and records it on its transaction
// (NoteExternalRead). Validation fails the transaction if the epoch has moved
// since, so a transaction commits only if no external write finished between
// its external read and its validation; it is then serialized at its commit,
// where every store read is also validated. That holds even for a transaction
// with no store writes, which is otherwise serialized at its snapshot: its
// external read was made after the snapshot, so it is validated and committed
// like a writer instead (HasWrites reports it).
//
// Because the epoch moves only after a write is made, a reader that loaded the
// epoch before the write finished fails validation whether or not it saw the
// write, and a reader that loaded it after saw the finished write. An inline
// writer publishes its prefix before entering SQLite. A reader of its row
// validates against at least that prefix. Later MOO assignments in the
// writer's continuation belong to a separate transaction.
//
// A transaction whose attempt holds the gate exclusively records nothing:
// nothing else commits before it, and an external write landing then (one with
// no store transaction around it) is ordered after it. Validating against such
// a write would turn a commit that cannot lose into a task error.

// ExternalWrites returns the current external write epoch. Load it before
// reading the external state.
func (s *Store) ExternalWrites() uint64 { return s.externalWrites.Load() }

// BumpExternalWrites moves the external write epoch. Call it after an
// external write has been made.
func (s *Store) BumpExternalWrites() { s.externalWrites.Add(1) }

// ExternalWriter contains detached diagnostic evidence only. An asynchronous
// SQLite worker must never follow a caller's transaction or VM frame.
type ExternalWriter struct{ entry writerEntry }

func (tx *StoreTxn) CaptureExternalWriter(handle int64) *ExternalWriter {
	if tx == nil || tx.diag == nil {
		return nil
	}
	site := ConflictSite{Obj: types.ObjNothing}
	if tx.diag.siteFn != nil {
		site, _ = tx.diag.siteFn()
	}
	entry := tx.diagnosticWriter(0, site)
	entry.handle = handle
	return &ExternalWriter{entry: entry}
}

// SQLiteActivity describes statements stepped by one call, without SQL text.
// A change to total_changes is connection-local and may later roll back.
type SQLiteActivity struct{ Read, Write, RowsChanged bool }

type SQLiteCounts struct {
	ReadOnly, WriteCapable, Mixed, Unclassified uint64
	EpochAdvances, WithRowChanges               uint64
}

// FinishSQLite preserves the original shareability decision. Even read-only
// operations can be non-shareable, for example in an open transaction.
func (s *Store) FinishSQLite(origin *ExternalWriter, shareable bool, a *SQLiteActivity) {
	if a == nil || !s.ConflictCensusTracking() {
		if !shareable {
			s.BumpExternalWrites()
		}
		return
	}
	c := &s.conflicts
	c.mu.Lock()
	defer c.mu.Unlock()
	counts := &c.contention.totals.SQLite
	var kind string
	switch {
	case a.Read && a.Write:
		counts.Mixed++
		kind = "mixed"
	case a.Write:
		counts.WriteCapable++
		kind = "write-capable"
	case a.Read:
		counts.ReadOnly++
		kind = "read-only"
	default:
		counts.Unclassified++
		kind = "unclassified"
	}
	if a.RowsChanged {
		counts.WithRowChanges++
	}
	if shareable {
		return
	}
	counts.EpochAdvances++
	version := s.externalWrites.Add(1)
	if origin == nil {
		return
	}
	w := origin.entry
	w.version = version
	w.sqliteKind = kind
	w.rowsChanged = a.RowsChanged
	c.contention.recordWriter(resource{kind: ConflictExternal, obj: types.ObjNothing}, w)
}

// NoteExternalRead records that tx read external state at epoch. The first
// read's epoch is kept: if a later read saw a different epoch the transaction
// already spans an external write and fails validation.
func (tx *StoreTxn) NoteExternalRead(epoch uint64) {
	tx.NoteExternalHandleRead(epoch, 0)
}

func (tx *StoreTxn) NoteExternalHandleRead(epoch uint64, handle int64) {
	if tx == nil || tx.store == nil || tx.live() || tx.gateExempt || tx.externalRead {
		return
	}
	tx.externalRead = true
	if tx.RequireReadTracking() {
		return
	}
	tx.ensureMeta().externalEpoch = epoch
	if tx.diag != nil {
		tx.diag.externalHandle = handle
		tx.resourceAccess(ConflictExternal, types.ObjNothing, "", false)
	}
}

// validateExternalReadLocked fails the transaction when an external write
// finished after its external read.
func (tx *StoreTxn) validateExternalReadLocked(first *types.ErrorCode) {
	if !tx.externalRead {
		return
	}
	epoch := uint64(0)
	if tx.meta != nil {
		epoch = tx.meta.externalEpoch
	}
	if live := tx.store.externalWrites.Load(); live != epoch {
		tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: ConflictExternal, ObjID: types.ObjNothing, Read: epoch, Live: live})
	}
}
