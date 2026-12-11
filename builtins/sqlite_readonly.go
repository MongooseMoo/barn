package builtins

import (
	"reflect"
	"unsafe"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// An inline SQLite statement that SQLite itself reports as read-only, and that
// changes no connection state, runs without the irreversible-effect boundary:
// re-running it on a retried attempt has no effect, so it needs neither the
// exclusive commit gate nor the end of the attempt's retryability. It is made
// serializable with SQLite writers by the store's external write epoch
// (db/store/store_external_reads.go): the reader records the epoch before it
// runs, and every statement that is not read-only moves the epoch after it
// runs, while still holding the handle.
//
// The epoch is one counter for every handle, not one per database file:
// ATTACH, and two spellings of one path, let different handles reach the same
// file. Writes made by processes outside Barn move no epoch and are out of
// scope, as they are for the exclusive gate.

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
	sqliteAuthUntracked
	sqliteAuthAttach
	sqliteAuthExecutingAttach
)

func sqliteClassifyAuthorizer(tls *libc.TLS, mode uintptr, action int32, filename, detail, _, _ uintptr) int32 {
	// stmt_readonly misses these actions, which may change connection state.
	switch action {
	case sqlite3.SQLITE_FUNCTION:
		if detail != 0 && libc.GoString(detail) == sqliteAttachmentFunction &&
			sqliteCWords(mode, 1)[0] != sqliteAuthExecutingAttach {
			return sqlite3.SQLITE_DENY
		}
	case sqlite3.SQLITE_TRANSACTION, sqlite3.SQLITE_SAVEPOINT, sqlite3.SQLITE_ATTACH, sqlite3.SQLITE_DETACH, sqlite3.SQLITE_PRAGMA:
		state := &sqliteCWords(mode, 1)[0]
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

// sqlitePreparation owns the SQL text, prepare outputs, and authorizer state
// for one operation. The caller owns each returned statement until finalize.
type sqlitePreparation struct {
	tls                *libc.TLS
	db                 uintptr
	memory             uintptr
	next, end          uintptr
	track              bool
	err                string
	attachmentPaths    []*confinedSQLitePath
	attachmentRejected bool
}

func (p *sqlitePreparation) open(sqlText string) bool {
	// All addresses passed to SQLite refer to nonmoving native memory.
	p.memory = sqlite3.Xsqlite3_malloc64(p.tls, uint64(4*sqliteNativeWord)+uint64(len(sqlText))+1)
	if p.memory == 0 {
		return false
	}
	p.next = p.memory + 4*sqliteNativeWord
	p.end = p.next + uintptr(len(sqlText))
	text := sqliteCBytes(p.next, len(sqlText)+1)
	copy(text, sqlText)
	text[len(sqlText)] = 0
	sqliteCWords(p.memory, 3)[2] = sqliteAuthExecuting
	sqlite3.Xsqlite3_set_authorizer(p.tls, p.db, sqliteClassifyAuthorizerFn, p.memory+2*sqliteNativeWord)
	return true
}

func (p *sqlitePreparation) close() {
	sqlite3.Xsqlite3_set_authorizer(p.tls, p.db, 0, 0)
	sqlite3.Xsqlite3_free(p.tls, p.memory)
}

func (p *sqlitePreparation) more() bool {
	return p.next < p.end && sqliteCBytes(p.next, 1)[0] != 0
}

func (p *sqlitePreparation) prepare(speculate bool) (stmt uintptr, rc int32, shareable bool) {
	out := sqliteCWords(p.memory, 4)
	p.err = ""
	out[0], out[1], out[2], out[3] = 0, 0, sqliteAuthUntracked, 0
	if p.track {
		out[2] = sqliteAuthObserve
	}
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
	shareable = rc == sqlite3.SQLITE_OK && !attach && out[2] != sqliteAuthChanged &&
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

// sqliteCBytes and sqliteCWords view n bytes or words of SQLite-allocated
// memory at p.
func sqliteCBytes(p uintptr, n int) []byte {
	return unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), n)
}

func sqliteCWords(p uintptr, n int) []uintptr {
	return unsafe.Slice(*(**uintptr)(unsafe.Pointer(&p)), n)
}
