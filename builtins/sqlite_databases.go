//go:build !tamago

package builtins

import (
	"os"
	"slices"
	"sync"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

type sqliteDB = dbstore.SQLiteDatabase

// All fields are owned by the connection operation slot. The ordinary
// one-database path needs just one pointer and a version load.
type sqliteDatabases struct {
	main     *sqliteDB
	state    *sqliteDB // connection controls, independent of data in attached files
	attached map[string]*sqliteDB
	store    *dbstore.Store
	pending  []*sqliteDB // written in a transaction that has not committed yet
	access   sqliteAccess
}

type sqliteReads struct {
	first dbstore.SQLiteEpoch
	more  []dbstore.SQLiteEpoch
}

func (r sqliteReads) record(tx *dbstore.StoreTxn, handle int64) {
	tx.NoteSQLiteRead(r.first, handle)
	for _, e := range r.more {
		tx.NoteSQLiteRead(e, handle)
	}
}

type sqliteAccess struct {
	before        map[*sqliteDB]dbstore.SQLiteEpoch
	reads, writes []*sqliteDB
	readAll       bool
	tables        []string
}

func addDatabase(set []*sqliteDB, db *sqliteDB) []*sqliteDB {
	if !slices.Contains(set, db) {
		return append(set, db)
	}
	return set
}

func (d *sqliteDatabases) begin(s *dbstore.Store) sqliteReads {
	if d.main == nil {
		d.main = s.SQLiteDatabase(nil)
	}
	d.store = s
	r := sqliteReads{first: d.main.Snapshot()}
	if len(d.attached) != 0 {
		d.access.before = map[*sqliteDB]dbstore.SQLiteEpoch{d.main: r.first, d.state: d.state.Snapshot()}
		for _, db := range d.attached {
			if _, ok := d.access.before[db]; !ok {
				d.access.before[db] = db.Snapshot()
			}
		}
		// Adding a table in an earlier schema can shadow an unqualified
		// name even if this read got all its rows from another file.
		for db := range d.access.before {
			if db != d.state && db.Schema() != nil {
				d.access.before[db.Schema()] = db.Schema().Snapshot()
			}
		}
	}
	return r
}

// For count(*) SQLite may report a table with an empty column and no
// schema name. Resolve all matching schemas outside the authorizer callback.
// Keep ambiguous observations if lookup fails or a publication overlapped.
func (h *sqliteHandle) resolveTable(table string) {
	d := &h.databases
	a := &d.access
	name := sqliteCString(h.rawTLS, table)
	if name == 0 {
		a.readAll = true
		return
	}
	defer sqlite3.Xsqlite3_free(h.rawTLS, name)
	found := false
	for i := int32(0); ; i++ {
		schema := sqlite3.Xsqlite3_db_name(h.rawTLS, h.rawDB, i)
		if schema == 0 {
			break
		}
		rc := sqlite3.Xsqlite3_table_column_metadata(h.rawTLS, h.rawDB, schema, name, 0, 0, 0, 0, 0, 0)
		if rc == sqlite3.SQLITE_ERROR {
			continue
		}
		if rc != sqlite3.SQLITE_OK {
			a.readAll = true
			return
		}
		db := d.main
		if i > 1 {
			db = d.attached[libc.GoString(schema)]
		}
		if db == nil {
			a.readAll = true
			return
		}
		a.reads = addDatabase(a.reads, db)
		found = true
	}
	if !found {
		a.readAll = true
	}
	for db, version := range a.before {
		if db.Snapshot() != version {
			a.readAll = true
		}
	}
}

func (h *sqliteHandle) observed() sqliteReads {
	a := &h.databases.access
	for _, name := range a.tables {
		h.resolveTable(name)
	}
	var r sqliteReads
	if a.readAll || len(a.reads) == 0 {
		for db := range a.before {
			a.reads = addDatabase(a.reads, db)
		}
	}
	a.reads = addDatabase(a.reads, h.databases.state)
	for db := range a.before {
		if schema := db.Schema(); schema != nil && db != h.databases.state && !slices.Contains(a.reads, db) {
			a.reads = addDatabase(a.reads, schema)
		}
	}
	r.first = a.before[a.reads[0]]
	for _, db := range a.reads[1:] {
		r.more = append(r.more, a.before[db])
	}
	return r
}

// Preserve the union across batch statements and separate calls. A later
// COMMIT can make an earlier write visible through a different connection.
func (h *sqliteHandle) finishSQL(s *dbstore.Store, writer *dbstore.ExternalWriter, shareable bool, activity *sqliteActivity, r sqliteReads) sqliteReads {
	d := &h.databases
	a := &d.access
	ddl := h.prepareWorkspace != 0 && sqliteCWords(h.prepareWorkspace, 5)[4]&sqliteSchemaWrite != 0
	if shareable {
		if a.before != nil {
			r = h.observed()
		}
		s.FinishSQLite(writer, true, activity)
	} else if !ddl && a.before == nil && len(d.attached) == 0 && len(d.pending) == 0 && len(a.writes) == 0 {
		s.FinishSQLite(writer, false, activity, d.main)
	} else {
		if a.before == nil || len(d.attached) == 0 {
			a.writes = addDatabase(a.writes, d.main)
		}
		if len(a.writes) == 0 {
			d.allWrites()
		}
		if ddl {
			for _, db := range a.writes {
				if db != d.state && db.Schema() != nil {
					a.writes = addDatabase(a.writes, db.Schema())
				}
			}
		}
		for _, db := range d.pending {
			a.writes = addDatabase(a.writes, db)
		}
		d.pending = nil
		if sqlite3.Xsqlite3_get_autocommit(h.rawTLS, h.rawDB) == 0 {
			d.pending = a.writes
		}
		s.FinishSQLite(writer, false, activity, a.writes...)
	}
	return r
}

func (d *sqliteDatabases) allWrites() {
	d.access.writes = addDatabase(d.access.writes, d.main)
	for _, db := range d.attached {
		d.access.writes = addDatabase(d.access.writes, db)
	}
}

// Keep Go pointers out of SQLite's native authorizer workspace. The map
// is used only for connections with multiple schemas and is cleared on
// close. The authorizer can also run during a schema reprepare in step.
var sqliteSchemaObservers sync.Map // authorizer argument -> *sqliteDatabases

const (
	sqliteObserveSchemas uintptr = 1 << iota
	sqliteRefreshSchemas
	sqliteSchemaWrite
)

func (d *sqliteDatabases) authorize(action int32, arg, detail, schema uintptr) {
	a := &d.access
	switch action {
	case sqlite3.SQLITE_FUNCTION:
		if detail != 0 {
			switch libc.GoString(detail) {
			case "changes", "total_changes", "last_insert_rowid":
				a.readAll = true
			}
		}
		return
	case sqlite3.SQLITE_TRANSACTION, sqlite3.SQLITE_SAVEPOINT, sqlite3.SQLITE_ATTACH, sqlite3.SQLITE_DETACH:
		// Transaction boundaries additionally publish pending writes in finishSQL.
		a.writes = addDatabase(a.writes, d.state)
		return
	case sqlite3.SQLITE_ALTER_TABLE:
		schema = arg
	case sqlite3.SQLITE_READ, sqlite3.SQLITE_INSERT, sqlite3.SQLITE_UPDATE, sqlite3.SQLITE_DELETE, sqlite3.SQLITE_PRAGMA:
	default:
		return
	}
	var db *sqliteDB
	if schema != 0 {
		name := libc.GoString(schema)
		if name == "main" {
			db = d.main
		} else {
			db = d.attached[name]
		}
	}
	if action == sqlite3.SQLITE_READ {
		if schema == 0 && arg != 0 {
			a.tables = append(a.tables, libc.GoString(arg))
		} else if db == nil {
			a.readAll = true
		} else {
			a.reads = addDatabase(a.reads, db)
		}
	} else if db == nil {
		d.allWrites()
	} else {
		a.writes = addDatabase(a.writes, db)
	}
}

// Read SQLite's resolved schema names after ATTACH or DETACH, including
// parameterized and computed filenames. Never infer a filename from SQL.
func (p *sqlitePreparation) refreshSchemas() bool {
	d := &p.handle.databases
	if d.store == nil {
		return true
	}
	var attached map[string]*sqliteDB
	for i := int32(2); ; i++ {
		schema := sqlite3.Xsqlite3_db_name(p.tls, p.db, i)
		if schema == 0 {
			break
		}
		name := libc.GoString(schema)
		db := d.attached[name]
		if db == nil {
			var file os.FileInfo
			if ptr := sqlite3.Xsqlite3_db_filename(p.tls, p.db, schema); ptr != 0 && libc.GoString(ptr) != "" {
				var err error
				file, err = os.Stat(libc.GoString(ptr))
				if err != nil {
					return false
				}
			}
			db = d.store.SQLiteDatabase(file)
		}
		if attached == nil {
			attached = make(map[string]*sqliteDB)
		}
		attached[name] = db
	}
	d.attached = attached
	mode := p.memory + 2*sqliteNativeWord
	flags := &sqliteCWords(p.memory, 5)[4]
	if len(attached) > 0 {
		if d.state == nil {
			d.state = d.store.SQLiteDatabase(nil)
		}
		sqliteSchemaObservers.Store(mode, d)
		*flags |= sqliteObserveSchemas
		p.cache = false
	} else {
		sqliteSchemaObservers.Delete(mode)
		*flags &^= sqliteObserveSchemas
	}
	return true
}
