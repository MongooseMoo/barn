package builtins

import (
	"strings"
	"unsafe"

	"github.com/MongooseMoo/barn/types"
	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

const sqliteAttachmentFunction = "barn_sqlite_attachment_path"

// sqliteAttachmentPath resolves the filename value SQLite computed from the
// ATTACH expression, including bound parameters, before it can open the file.
func sqliteAttachmentPath(tls *libc.TLS, ctx uintptr, _ int32, argv uintptr) {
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
		confined, ec := prepareConfinedSQLitePath(path)
		switch {
		case ec != types.E_NONE:
			message = ec.String() + ": invalid SQLite attachment path"
		case confined.unopenable:
			message = errSQLiteOpenDeferred.Error()
		default:
			path = confined.openPath
		}
		confined.close()
	}
	if message != "" {
		p := sqliteCString(tls, message)
		if p == 0 {
			sqlite3.Xsqlite3_result_error_nomem(tls, ctx)
			return
		}
		defer sqlite3.Xsqlite3_free(tls, p)
		sqlite3.Xsqlite3_result_error(tls, ctx, p, int32(len(message)))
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
	for i, end = start, end; i < end; i, end = sqliteAttachmentToken(sql, end) {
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
