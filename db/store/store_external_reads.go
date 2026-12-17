package store

import "github.com/MongooseMoo/barn/types"

// External reads let a task read state that lives outside the store (an
// SQLite database) without the exclusive commit gate, and still be
// serializable with the tasks that write that state.
//
// Every write advances the global epoch. Only proven private :memory:
// writes skip the file epoch. File-backed readers cannot observe those
// private writes, even via ATTACH. All other readers use the global epoch.
// Keep both first observations when a transaction reads both kinds.
// A transaction commits only if no relevant write finished between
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
func (s *Store) BumpExternalWrites() { s.advanceExternal(false) }

func (s *Store) advanceExternal(private bool) (global, files uint64) {
	global = s.externalWrites.Add(1)
	if !private {
		files = s.fileWrites.Add(1)
	}
	return
}

// SQLiteEpoch is sampled while holding the connection's operation slot.
type SQLiteEpoch struct {
	version uint64
	scope   int
}

const (
	globalScope = iota
	fileScope
)

var externalNames = [...]string{"", "files"}

type externalEpochs struct {
	version [2]uint64
	seen    [2]bool
}

func (s *Store) SQLiteEpoch(fileBacked bool) SQLiteEpoch {
	if fileBacked {
		return SQLiteEpoch{s.fileWrites.Load(), fileScope}
	}
	return SQLiteEpoch{s.ExternalWrites(), globalScope}
}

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
func (s *Store) FinishSQLite(origin *ExternalWriter, shareable, private bool, a *SQLiteActivity) {
	if a == nil || !s.ConflictCensusTracking() {
		if !shareable {
			s.advanceExternal(private)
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
	version, files := s.advanceExternal(private)
	if origin == nil {
		return
	}
	w := origin.entry
	w.version = version
	w.sqliteKind = kind
	w.rowsChanged = a.RowsChanged
	r := resource{kind: ConflictExternal, obj: types.ObjNothing}
	c.contention.recordWriter(r, w)
	if !private {
		r.name = externalNames[fileScope]
		w.version = files
		c.contention.recordWriter(r, w)
	}
}

// NoteExternalRead records that tx read external state at epoch. The first
// read's epoch is kept: if a later read saw a different epoch the transaction
// already spans an external write and fails validation.
func (tx *StoreTxn) NoteExternalRead(epoch uint64) {
	tx.NoteSQLiteRead(SQLiteEpoch{version: epoch}, 0)
}

func (tx *StoreTxn) NoteSQLiteRead(epoch SQLiteEpoch, handle int64) {
	if tx == nil || tx.store == nil || tx.live() || tx.gateExempt {
		return
	}
	tx.externalRead = true
	if tx.RequireReadTracking() {
		return
	}
	epochs := &tx.ensureMeta().externalEpoch
	i := epoch.scope
	if epochs.seen[i] {
		return
	}
	epochs.seen[i], epochs.version[i] = true, epoch.version
	if tx.diag != nil {
		tx.diag.externalHandle[i] = handle
		tx.resourceAccess(ConflictExternal, types.ObjNothing, externalNames[i], false)
	}
}

// validateExternalReadLocked checks both first observations. A mixed reader
// can have seen a file before its first memory read or vice versa.
func (tx *StoreTxn) validateExternalReadLocked(first *types.ErrorCode) {
	if !tx.externalRead {
		return
	}
	var epochs externalEpochs
	if tx.meta != nil {
		epochs = tx.meta.externalEpoch
	}
	if epochs == (externalEpochs{}) {
		epochs.seen[globalScope] = true
	}
	for i, seen := range epochs.seen {
		if !seen {
			continue
		}
		if live := tx.store.SQLiteEpoch(i == fileScope).version; live != epochs.version[i] {
			tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: ConflictExternal, ObjID: types.ObjNothing, Name: externalNames[i], Read: epochs.version[i], Live: live})
		}
	}
}
