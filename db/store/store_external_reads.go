package store

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"weak"

	"github.com/MongooseMoo/barn/types"
)

// External reads let a task read state that lives outside the store (an
// SQLite database) without the exclusive commit gate, and still be
// serializable with the tasks that write that state.
//
// Readers sample each database before stepping SQLite. A writer advances
// the databases it may have modified before releasing the connection.
// Keep the first observation of each database through transaction renewal.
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
func (s *Store) BumpExternalWrites() { s.externalWrites.Add(1) }

// SQLiteDatabase lives as long as an open connection or a transaction
// observing it. Never key a dependency by a reusable SQLite handle number.
type SQLiteDatabase struct {
	version atomic.Uint64
	name    string
	file    os.FileInfo
	schema  *SQLiteDatabase
	owner   *SQLiteDatabase // a schema-only observation must also pin the file identity
}

// Schema is observed for name resolution across attached databases.
func (db *SQLiteDatabase) Schema() *SQLiteDatabase { return db.schema }

type sqliteRegistry struct {
	mu    sync.Mutex
	files []weak.Pointer[SQLiteDatabase]
	next  atomic.Uint64
}

// SQLiteDatabase returns the same clock for different names for an open
// file, including hard links. A nil file denotes a fresh private database.
func (s *Store) SQLiteDatabase(file os.FileInfo) *SQLiteDatabase {
	r := &s.sqlite
	if file != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		active := r.files[:0]
		var match *SQLiteDatabase
		for _, entry := range r.files {
			if db := entry.Value(); db != nil {
				active = append(active, entry)
				if os.SameFile(file, db.file) {
					match = db
				}
			}
		}
		clear(r.files[len(active):])
		r.files = active
		if match != nil {
			return match
		}
	}
	db := &SQLiteDatabase{file: file, name: fmt.Sprintf("database-%d", r.next.Add(1))}
	db.schema = &SQLiteDatabase{name: db.name + "-schema", owner: db}
	if file != nil {
		r.files = append(r.files, weak.Make(db))
	}
	return db
}

type SQLiteEpoch struct {
	db      *SQLiteDatabase
	version uint64
}

func (db *SQLiteDatabase) Snapshot() SQLiteEpoch {
	return SQLiteEpoch{db, db.version.Load()}
}

type externalEpochs struct {
	first SQLiteEpoch
	more  []SQLiteEpoch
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
func (s *Store) FinishSQLite(origin *ExternalWriter, shareable bool, a *SQLiteActivity, databases ...*SQLiteDatabase) {
	if a == nil || !s.ConflictCensusTracking() {
		if !shareable {
			s.BumpExternalWrites()
			for _, db := range databases {
				db.version.Add(1)
			}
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
	s.BumpExternalWrites()
	for _, db := range databases {
		version := db.version.Add(1)
		if origin != nil {
			w := origin.entry
			w.version = version
			w.sqliteKind = kind
			w.rowsChanged = a.RowsChanged
			c.contention.recordWriter(resource{kind: ConflictExternal, obj: types.ObjNothing, name: db.name}, w)
		}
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
	first := !tx.externalRead
	tx.externalRead = true
	if tx.RequireReadTracking() {
		return
	}
	epochs := &tx.ensureMeta().externalEpoch
	if first {
		epochs.first = epoch
	} else {
		if epochs.first.db == epoch.db {
			return
		}
		for _, prev := range epochs.more {
			if prev.db == epoch.db {
				return
			}
		}
		epochs.more = append(epochs.more, epoch)
	}
	if tx.diag != nil {
		name := epoch.name()
		lazySet(&tx.diag.externalHandle, name, handle)
		tx.resourceAccess(ConflictExternal, types.ObjNothing, name, false)
	}
}

func (e SQLiteEpoch) name() string {
	if e.db == nil {
		return ""
	}
	return e.db.name
}

func (tx *StoreTxn) validateExternalReadLocked(first *types.ErrorCode) {
	if !tx.externalRead {
		return
	}
	var epochs externalEpochs
	if tx.meta != nil {
		epochs = tx.meta.externalEpoch
	}
	tx.validateExternalEpoch(first, epochs.first)
	for _, epoch := range epochs.more {
		tx.validateExternalEpoch(first, epoch)
	}
}

func (tx *StoreTxn) validateExternalEpoch(first *types.ErrorCode, epoch SQLiteEpoch) {
	var live uint64
	if epoch.db == nil {
		live = tx.store.ExternalWrites()
	} else {
		live = epoch.db.version.Load()
	}
	if live != epoch.version {
		tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: ConflictExternal, ObjID: types.ObjNothing, Name: epoch.name(), Read: epoch.version, Live: live})
	}
}
