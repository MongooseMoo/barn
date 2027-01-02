//go:build !tamago

package builtins

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"github.com/MongooseMoo/barn/types"
	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

const sqliteAttachmentFunction = "barn_sqlite_attachment_path"

// The Go state is reachable only while stepping an attachment on a pinned
// connection. The connection operation slot serializes access to its state.
var sqliteAttachmentOperations sync.Map // sqlite3* -> *sqlitePreparation

// sqliteAttachmentPath resolves the filename value SQLite computed from the
// ATTACH expression, including bound parameters, before it can open the file.
func sqliteAttachmentPath(tls *libc.TLS, ctx uintptr, _ int32, argv uintptr) {
	// SQLite checks the limit after this function returns, so a path that
	// cannot be opened would hide it. main and temp do not count.
	db := sqlite3.Xsqlite3_context_db_handle(tls, ctx)
	limit := sqlite3.Xsqlite3_limit(tls, db, sqlite3.SQLITE_LIMIT_ATTACHED, -1)
	if (*(**sqlite3.Tsqlite3)(unsafe.Pointer(&db))).FnDb >= limit+2 {
		sqliteResultError(tls, ctx, fmt.Sprintf("too many attached databases - max %d", limit))
		return
	}
	arg := sqliteCWords(argv, 1)[0]
	if sqlite3.Xsqlite3_value_type(tls, arg) == sqlite3.SQLITE_NULL {
		sqlite3.Xsqlite3_result_null(tls, ctx)
		return
	}
	text := sqlite3.Xsqlite3_value_text(tls, arg)
	if text == 0 {
		sqlite3.Xsqlite3_result_error_nomem(tls, ctx)
		return
	}
	path := string(sqliteCBytes(text, int(sqlite3.Xsqlite3_value_bytes(tls, arg))))
	message := ""
	if path != "" && path != ":memory:" {
		operation, active := sqliteAttachmentOperations.Load(db)
		switch {
		case !active:
			message = "SQLite attachment has no active confinement check"
		default:
			prep := operation.(*sqlitePreparation)
			confined, ec := prepareConfinedSQLitePath(sqlitePathInFiles(path))
			switch {
			case ec != types.E_NONE:
				message = ec.String() + ": invalid SQLite attachment path"
			case confined.unopenable:
				confined.close()
				message = errSQLiteOpenDeferred.Error()
			default:
				prep.attachmentPaths = append(prep.attachmentPaths, confined)
				path = confined.openPath
			}
		}
	}
	if message != "" {
		sqliteResultError(tls, ctx, message)
		return
	}
	p := sqliteCString(tls, path)
	if p == 0 {
		sqlite3.Xsqlite3_result_error_nomem(tls, ctx)
		return
	}
	defer sqlite3.Xsqlite3_free(tls, p)
	sqlite3.Xsqlite3_result_text(tls, ctx, p, int32(len(path)), sqlite3.SQLITE_TRANSIENT)
}

// sqlitePathInFiles makes a path that SQLite would find under files/ relative
// to files/: an absolute one, such as PRAGMA database_list returns, or one
// relative to the working directory, such as "files/a.db". Any other path is
// unchanged, and is confined to files/ by the caller.
func sqlitePathInFiles(path string) string {
	root, err := filepath.Abs("files")
	if err == nil && filepath.IsAbs(path) {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		return path
	}
	target, err := filepath.Abs(path)
	if err != nil || !pathWithinRoot(root, target) {
		return path
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

func sqliteResultError(tls *libc.TLS, ctx uintptr, message string) {
	p := sqliteCString(tls, message)
	if p == 0 {
		sqlite3.Xsqlite3_result_error_nomem(tls, ctx)
		return
	}
	defer sqlite3.Xsqlite3_free(tls, p)
	sqlite3.Xsqlite3_result_error(tls, ctx, p, int32(len(message)))
}

func (p *sqlitePreparation) step(stmt uintptr) int32 {
	rc := p.stepStatement(stmt)
	flags := &sqliteCWords(p.memory, 5)[4]
	if *flags&sqliteRefreshSchemas != 0 {
		*flags &^= sqliteRefreshSchemas
		if !p.attachmentRejected && !p.refreshSchemas() {
			p.attachmentRejected = true
			p.err = "E_INVARG: cannot identify SQLite attachment"
			return sqlite3.SQLITE_AUTH
		}
	}
	return rc
}

func (p *sqlitePreparation) stepStatement(stmt uintptr) int32 {
	if sqliteCWords(p.memory, 4)[2] != sqliteAuthExecutingAttach {
		rc := sqlite3.Xsqlite3_step(p.tls, stmt)
		p.retrySchema = p.reused && p.candidate.shareable && rc == sqlite3.SQLITE_SCHEMA
		return rc
	}
	sqliteAttachmentOperations.Store(p.db, p)
	defer sqliteAttachmentOperations.Delete(p.db)
	rc := sqlite3.Xsqlite3_step(p.tls, stmt)
	if !p.verifyAttachmentPaths() {
		return sqlite3.SQLITE_AUTH
	}
	return rc
}

func (p *sqlitePreparation) verifyAttachmentPaths() bool {
	for _, path := range p.attachmentPaths {
		if err := path.verifyPostOpen(); err != nil {
			p.attachmentRejected = true
			p.err = "E_INVARG: invalid SQLite attachment path after open"
		}
		path.close()
	}
	p.attachmentPaths = nil
	return !p.attachmentRejected
}

var sqliteAttachmentPathFn = *(*uintptr)(unsafe.Pointer(&struct {
	f func(*libc.TLS, uintptr, int32, uintptr)
}{sqliteAttachmentPath}))

// wrapSQLiteAttachment rewrites only the filename operand of a statement
// already identified as ATTACH by SQLite's authorizer. SQLite still parses
// and evaluates both operands, and parameter positions are unchanged.
func wrapSQLiteAttachment(sql, literal string, hasLiteral bool) (string, bool) {
	i, end := sqliteAttachmentToken(sql, 0)
	for sql[i:end] == ";" {
		i, end = sqliteAttachmentToken(sql, end)
	}
	if strings.EqualFold(sql[i:end], "EXPLAIN") {
		i, end = sqliteAttachmentToken(sql, end)
		if strings.EqualFold(sql[i:end], "QUERY") {
			i, end = sqliteAttachmentToken(sql, end)
			if !strings.EqualFold(sql[i:end], "PLAN") {
				return "", false
			}
			i, end = sqliteAttachmentToken(sql, end)
		}
	}
	if !strings.EqualFold(sql[i:end], "ATTACH") {
		return "", false
	}
	start, end := sqliteAttachmentToken(sql, end)
	if strings.EqualFold(sql[start:end], "DATABASE") {
		start, end = sqliteAttachmentToken(sql, end)
	}
	depth := 0
	for i = start; i < end; i, end = sqliteAttachmentToken(sql, end) {
		token := sql[i:end]
		switch token {
		case "(":
			depth++
		case ")":
			depth--
		}
		if depth == 0 && i > start && len(token) == 2 && strings.EqualFold(token, "AS") {
			filename := sql[start:i]
			if hasLiteral {
				// The authorizer sees SQLite's decoded string, including a
				// bare identifier that ATTACH treats as a literal name.
				filename = "'" + strings.ReplaceAll(literal, "'", "''") + "'"
			}
			return sql[:start] + sqliteAttachmentFunction + "(" + filename + ") " + sql[i:], true
		}
	}
	return "", false
}

// sqliteAttachmentToken recognizes the lexical boundaries relevant to the
// top-level AS delimiter. SQLite has already validated the original grammar.
func sqliteAttachmentToken(sql string, i int) (start, end int) {
	for i < len(sql) {
		switch {
		case strings.ContainsRune(" \t\n\r\v\f", rune(sql[i])):
			i++
		case strings.HasPrefix(sql[i:], "--"):
			next := strings.IndexByte(sql[i:], '\n')
			if next < 0 {
				return len(sql), len(sql)
			}
			i += next + 1
		case strings.HasPrefix(sql[i:], "/*"):
			next := strings.Index(sql[i+2:], "*/")
			if next < 0 {
				return len(sql), len(sql)
			}
			i += next + 4
		case strings.HasPrefix(sql[i:], "\xef\xbb\xbf"):
			i += 3
		default:
			start = i
			i++
			switch ch := sql[start]; ch {
			case '\'', '"', '`', '[':
				if ch == '[' {
					ch = ']'
				}
				for i < len(sql) {
					i++
					if sql[i-1] == ch {
						if ch == ']' || i == len(sql) || sql[i] != ch {
							break
						}
						i++
					}
				}
			case '$', ':', '@', '#':
				for i < len(sql) {
					switch {
					case sqliteAttachmentIdentifier(sql[i]):
						i++
					case strings.HasPrefix(sql[i:], "::"):
						i += 2
					case sql[i] == '(':
						if next := strings.IndexByte(sql[i:], ')'); next >= 0 {
							i += next + 1
						}
						return start, i
					default:
						return start, i
					}
				}
			default:
				if sqliteAttachmentIdentifier(ch) {
					for i < len(sql) && sqliteAttachmentIdentifier(sql[i]) {
						i++
					}
				}
			}
			return start, i
		}
	}
	return i, i
}

func sqliteAttachmentIdentifier(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' ||
		ch >= '0' && ch <= '9' || ch == '_' || ch == '$' || ch >= 0x80
}
