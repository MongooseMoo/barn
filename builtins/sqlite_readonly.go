//go:build !tamago

package builtins

import (
	"reflect"
	"strings"
	"unsafe"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// An inline SQLite statement that SQLite itself reports as read-only, and that
// changes no connection state, runs without the irreversible-effect boundary:
// re-running it on a retried attempt has no effect, so it needs neither the
// exclusive commit gate nor the end of the attempt's retryability. It is made
// serializable with SQLite writers by validating the observed database
// epochs. Each epoch is sampled before SQLite runs. A writer publishes
// under the connection slot. See sqlite_databases.go.

var sqliteTLSType = reflect.TypeOf((*libc.TLS)(nil))

// sqliteDriverHandles returns the sqlite3* and the libc thread state of a
// modernc.org/sqlite connection. The driver exports neither, so they are read
// from its unexported fields once, while opening the connection.
func sqliteDriverHandles(driverConn any) (*libc.TLS, uintptr, bool) {
	v := reflect.ValueOf(driverConn)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return nil, 0, false
	}
	db := v.Elem().FieldByName("db")
	tls := v.Elem().FieldByName("tls")
	if !db.IsValid() || db.Kind() != reflect.Uintptr || !tls.IsValid() || tls.Type() != sqliteTLSType || tls.IsNil() {
		return nil, 0, false
	}
	return (*libc.TLS)(tls.UnsafePointer()), uintptr(db.Uint()), db.Uint() != 0
}

const (
	sqliteAuthExecuting uintptr = iota
	sqliteAuthObserve
	sqliteAuthSpeculate
	sqliteAuthChanged
	sqliteAuthAttach
	sqliteAuthExecutingAttach
)

func sqliteClassifyAuthorizer(tls *libc.TLS, mode uintptr, action int32, filename, detail, schema, _ uintptr) int32 {
	words := sqliteCWords(mode, 3)
	// SQLite reports the pragma name and its table argument separately.
	// table_info only reads metadata. Treat it as a read of that table
	// and still require stmt_readonly for the full prepared statement.
	if action == sqlite3.SQLITE_PRAGMA && filename != 0 && strings.EqualFold(libc.GoString(filename), "table_info") {
		action, filename = sqlite3.SQLITE_READ, detail
	}
	switch action {
	case sqlite3.SQLITE_CREATE_TABLE, sqlite3.SQLITE_CREATE_TEMP_TABLE, sqlite3.SQLITE_CREATE_VIEW, sqlite3.SQLITE_CREATE_TEMP_VIEW, sqlite3.SQLITE_CREATE_VTABLE,
		sqlite3.SQLITE_DROP_TABLE, sqlite3.SQLITE_DROP_TEMP_TABLE, sqlite3.SQLITE_DROP_VIEW, sqlite3.SQLITE_DROP_TEMP_VIEW, sqlite3.SQLITE_DROP_VTABLE, sqlite3.SQLITE_ALTER_TABLE:
		words[2] |= sqliteSchemaWrite
	}
	if words[2]&sqliteObserveSchemas != 0 {
		if v, ok := sqliteSchemaObservers.Load(mode); ok {
			v.(*sqliteDatabases).authorize(action, filename, detail, schema)
		}
	}
	// stmt_readonly misses these actions, which may change connection state.
	switch action {
	case sqlite3.SQLITE_FUNCTION:
		if detail != 0 && libc.GoString(detail) == sqliteAttachmentFunction &&
			sqliteCWords(mode, 1)[0] != sqliteAuthExecutingAttach {
			return sqlite3.SQLITE_DENY
		}
	case sqlite3.SQLITE_TRANSACTION, sqlite3.SQLITE_SAVEPOINT, sqlite3.SQLITE_ATTACH, sqlite3.SQLITE_DETACH, sqlite3.SQLITE_PRAGMA:
		state := &words[0]
		if action == sqlite3.SQLITE_ATTACH || action == sqlite3.SQLITE_DETACH {
			words[2] |= sqliteRefreshSchemas
		}
		switch *state {
		case sqliteAuthSpeculate:
			// Some PRAGMAs take effect during prepare itself.
			return sqlite3.SQLITE_DENY
		case sqliteAuthObserve:
			*state = sqliteAuthChanged
		}
		if action == sqlite3.SQLITE_ATTACH && *state != sqliteAuthExecuting && *state != sqliteAuthExecutingAttach {
			*state = sqliteAuthAttach
			if filename != 0 {
				// SQLite owns filename only for the duration of this callback.
				literal := sqliteCString(tls, libc.GoString(filename))
				if literal == 0 {
					return sqlite3.SQLITE_DENY
				}
				sqliteCWords(mode, 2)[1] = literal
			}
		}
	}
	return sqlite3.SQLITE_OK
}

// sqliteClassifyAuthorizerFn is sqliteClassifyAuthorizer as the C function
// pointer the transpiled SQLite calls (the driver passes its own callbacks the
// same way).
var sqliteClassifyAuthorizerFn = *(*uintptr)(unsafe.Pointer(&struct {
	f func(*libc.TLS, uintptr, int32, uintptr, uintptr, uintptr, uintptr) int32
}{sqliteClassifyAuthorizer}))

const sqliteNativeWord = unsafe.Sizeof(uintptr(0))

const sqliteStatementCacheLimit = 16

type sqliteCachedStatement struct {
	sql       string
	stmt      uintptr
	shareable bool
}

func (h *sqliteHandle) takeSQLiteStatement(sql string) sqliteCachedStatement {
	last := len(h.statements) - 1
	for i := last; i >= 0; i-- {
		if entry := h.statements[i]; entry.sql == sql {
			copy(h.statements[i:], h.statements[i+1:])
			h.statements[last] = sqliteCachedStatement{}
			h.statements = h.statements[:last]
			return entry
		}
	}
	return sqliteCachedStatement{}
}

func (h *sqliteHandle) keepSQLiteStatement(entry sqliteCachedStatement) {
	if len(h.statements) == sqliteStatementCacheLimit {
		sqlite3.Xsqlite3_finalize(h.rawTLS, h.statements[0].stmt)
		copy(h.statements, h.statements[1:])
		h.statements = h.statements[:sqliteStatementCacheLimit-1]
	}
	h.statements = append(h.statements, entry)
}

func (h *sqliteHandle) clearSQLiteStatements() {
	for _, entry := range h.statements {
		sqlite3.Xsqlite3_finalize(h.rawTLS, entry.stmt)
	}
	clear(h.statements)
	h.statements = h.statements[:0]
}

// sqlitePreparation borrows the handle's native authorizer workspace for one
// operation. The caller finishes each returned statement before closing it.
type sqlitePreparation struct {
	activity           *sqliteActivity
	handle             *sqliteHandle
	tls                *libc.TLS
	db                 uintptr
	memory             uintptr
	sqlText            string
	sqlNative          uintptr
	next, end          uintptr
	track              bool
	cache              bool
	cached             sqliteCachedStatement
	candidate          sqliteCachedStatement
	reused             bool
	retrySchema        bool
	err                string
	attachmentPaths    []*confinedSQLitePath
	attachmentRejected bool
}

func (p *sqlitePreparation) open(sqlText string) bool {
	h := p.handle
	if h.prepareWorkspace == 0 {
		// Keep this authorizer installed. Replacing it would expire cached
		// statements, and SQLite can call it during a step's reprepare.
		memory := sqlite3.Xsqlite3_malloc64(p.tls, uint64(5*sqliteNativeWord))
		if memory == 0 {
			return false
		}
		workspace := sqliteCWords(memory, 5)
		workspace[2], workspace[4] = sqliteAuthExecuting, 0
		if rc := sqlite3.Xsqlite3_set_authorizer(p.tls, p.db, sqliteClassifyAuthorizerFn, memory+2*sqliteNativeWord); rc != sqlite3.SQLITE_OK {
			sqlite3.Xsqlite3_free(p.tls, memory)
			return false
		}
		h.prepareWorkspace = memory
	}
	p.memory = h.prepareWorkspace
	p.sqlText = sqlText
	p.cache = p.cache && len(h.databases.attached) == 0
	if p.cache {
		p.cached = h.takeSQLiteStatement(sqlText)
		if p.cached.stmt != 0 {
			p.reused = true
			return true
		}
	}
	p.sqlNative = sqliteCString(p.tls, sqlText)
	if p.sqlNative == 0 {
		return false
	}
	p.next = p.sqlNative
	p.end = p.next + uintptr(len(sqlText))
	return true
}

func (p *sqlitePreparation) close() {
	sqliteCWords(p.memory, 4)[2] = sqliteAuthExecuting
	sqlite3.Xsqlite3_free(p.tls, p.sqlNative)
}

func (p *sqlitePreparation) more() bool {
	return p.cached.stmt != 0 || (p.next < p.end && sqliteCBytes(p.next, 1)[0] != 0)
}

func (p *sqlitePreparation) prepare(speculate bool) (stmt uintptr, rc int32, shareable bool) {
	if p.cached.stmt != 0 {
		p.candidate = p.cached
		p.cached = sqliteCachedStatement{}
		return p.candidate.stmt, sqlite3.SQLITE_OK, p.candidate.shareable
	}
	first := p.next == p.sqlNative
	out := sqliteCWords(p.memory, 4)
	p.err = ""
	out[0], out[1], out[2], out[3] = 0, 0, sqliteAuthObserve, 0
	if speculate {
		out[2] = sqliteAuthSpeculate
	}
	rc = sqlite3.Xsqlite3_prepare_v2(p.tls, p.db, p.next, -1, p.memory, p.memory+sqliteNativeWord)
	stmt = out[0]
	literal := out[3]
	if literal != 0 {
		defer sqlite3.Xsqlite3_free(p.tls, literal)
	}
	attach := out[2] == sqliteAuthAttach
	changesConnection := attach || out[2] == sqliteAuthChanged
	shareable = rc == sqlite3.SQLITE_OK && !changesConnection &&
		(stmt == 0 || sqlite3.Xsqlite3_stmt_readonly(p.tls, stmt) != 0)
	// Keep the same authorizer installed through step. Replacing it expires the
	// prepared statements. The exact SQL text already passed the explicit
	// classification. Execution may compile internal SQL for read-only virtual
	// tables, including Mongoose's pragma_data_version probe.
	out[2] = sqliteAuthExecuting
	if tail := out[1]; tail > p.next && tail <= p.end {
		p.next = tail
	} else {
		p.next = p.end
	}
	if changesConnection {
		// Other cached plans may depend on the previous connection settings.
		if rc != sqlite3.SQLITE_OK && rc != sqlite3.SQLITE_NOMEM {
			p.err = libc.GoString(sqlite3.Xsqlite3_errmsg(p.tls, p.db))
		}
		p.handle.clearSQLiteStatements()
	} else if p.cache && first && !p.more() && rc == sqlite3.SQLITE_OK && stmt != 0 && sqliteCWords(p.memory, 5)[4]&sqliteSchemaWrite == 0 {
		p.candidate = sqliteCachedStatement{sql: p.sqlText, stmt: stmt, shareable: shareable}
	}
	if rc == sqlite3.SQLITE_OK && attach {
		// Never step the original ATTACH. SQLite resolved its grammar but has
		// not evaluated its filename or opened any database at prepare time.
		sql := libc.GoString(sqlite3.Xsqlite3_sql(p.tls, stmt))
		sqlite3.Xsqlite3_finalize(p.tls, stmt)
		var filename string
		if literal != 0 {
			filename = libc.GoString(literal)
		}
		rewritten, ok := wrapSQLiteAttachment(sql, filename, literal != 0)
		if !ok {
			p.err = "SQLite attachment filename could not be confined"
			return 0, sqlite3.SQLITE_AUTH, false
		}
		text := sqliteCString(p.tls, rewritten)
		if text == 0 {
			return 0, sqlite3.SQLITE_NOMEM, false
		}
		defer sqlite3.Xsqlite3_free(p.tls, text)
		out[0] = 0
		out[2] = sqliteAuthExecutingAttach
		rc = sqlite3.Xsqlite3_prepare_v2(p.tls, p.db, text, -1, p.memory, 0)
		stmt = out[0]
	}
	return stmt, rc, shareable
}

func (p *sqlitePreparation) finish(stmt uintptr, reusable bool) int32 {
	if !reusable || stmt == 0 || stmt != p.candidate.stmt {
		return sqlite3.Xsqlite3_finalize(p.tls, stmt)
	}
	if rc := sqlite3.Xsqlite3_reset(p.tls, stmt); rc != sqlite3.SQLITE_OK {
		sqlite3.Xsqlite3_finalize(p.tls, stmt)
		return rc
	}
	if rc := sqlite3.Xsqlite3_clear_bindings(p.tls, stmt); rc != sqlite3.SQLITE_OK {
		sqlite3.Xsqlite3_finalize(p.tls, stmt)
		return rc
	}
	p.handle.keepSQLiteStatement(p.candidate)
	return sqlite3.SQLITE_OK
}

// sqliteCBytes and sqliteCWords view n bytes or words of SQLite-allocated
// memory at p.
func sqliteCBytes(p uintptr, n int) []byte {
	return unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), n)
}

func sqliteCWords(p uintptr, n int) []uintptr {
	return unsafe.Slice(*(**uintptr)(unsafe.Pointer(&p)), n)
}
