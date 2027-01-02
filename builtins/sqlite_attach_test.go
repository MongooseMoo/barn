package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/MongooseMoo/barn/types"
	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestSQLiteAttachmentConfinement(t *testing.T) {
	t.Chdir(t.TempDir())
	// sqlite_open never creates files/ (Toast sqlite.cc:213-270).
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := sqliteWizardCtx()
	defer sqliteCloseAllHandles(ctx)
	handle := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})))
	query := func(sql string) string { return sqliteRunText(t, ctx, handle, sql) }
	execute := func(sql string, params ...types.Value) string {
		return sqliteExecText(t, ctx, handle, sql, params...)
	}

	if got := query(";; ATTACH DATABASE ('query' || '.db') AS from_query; CREATE TABLE from_query.proof(x);"); got != "{}" {
		t.Fatalf("query attachment and schema write = %s", got)
	}
	if got := execute("ATTACH DATABASE ?2 AS ?1", types.NewStr("from_execute"), types.NewStr("execute.db")); got != "{}" {
		t.Fatalf("bound attachment = %s", got)
	}
	if got := query("CREATE TABLE from_execute.proof(x)"); got != "{}" {
		t.Fatalf("write to bound attachment = %s", got)
	}
	for _, name := range []string{"query.db", "execute.db"} {
		if _, err := os.Stat(filepath.Join("files", name)); err != nil {
			t.Fatalf("stat attached database inside files: %v", err)
		}
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("attached database in working directory: stat error = %v", err)
		}
	}
	if got := query("ATTACH ':memory:' AS memory_a"); got != "{}" {
		t.Fatalf("literal memory attachment = %s", got)
	}
	if got := execute("ATTACH ? AS memory_b", types.NewStr(":memory:")); got != "{}" {
		t.Fatalf("bound memory attachment = %s", got)
	}
	if got := query("ATTACH '' AS temporary_db"); got != "{}" {
		t.Fatalf("temporary attachment = %s", got)
	}

	const want = "invalid SQLite attachment path"
	if got := query("ATTACH '..' AS invalid_query"); !strings.Contains(got, want) {
		t.Fatalf("invalid literal path = %s, want %q", got, want)
	}
	if got := execute("ATTACH ? AS invalid_execute", types.NewStr("..")); !strings.Contains(got, want) {
		t.Fatalf("invalid bound path = %s, want %q", got, want)
	}
}

// The schema expression runs after the filename. Closing the confinement
// descriptor simulates a post-open validation failure with a regular in-root
// database and without changing the filesystem.
func sqliteCloseAttachmentRoot(tls *libc.TLS, ctx uintptr, _ int32, _ uintptr) {
	if op, ok := sqliteAttachmentOperations.Load(sqlite3.Xsqlite3_context_db_handle(tls, ctx)); ok {
		paths := op.(*sqlitePreparation).attachmentPaths
		if len(paths) == 1 {
			_ = paths[0].root.Close()
		}
	}
	const schema = "attached"
	p := sqliteCString(tls, schema)
	if p == 0 {
		sqlite3.Xsqlite3_result_error_nomem(tls, ctx)
		return
	}
	defer sqlite3.Xsqlite3_free(tls, p)
	sqlite3.Xsqlite3_result_text(tls, ctx, p, int32(len(schema)), sqlite3.SQLITE_TRANSIENT)
}

var sqliteCloseAttachmentRootFn = *(*uintptr)(unsafe.Pointer(&struct {
	f func(*libc.TLS, uintptr, int32, uintptr)
}{sqliteCloseAttachmentRoot}))

func TestSQLiteAttachmentPostOpenRejectionClosesHandle(t *testing.T) {
	t.Chdir(t.TempDir())
	// sqlite_open never creates files/ (Toast sqlite.cc:213-270).
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := sqliteWizardCtx()
	defer sqliteCloseAllHandles(ctx)
	id := sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")}))
	handle, ec := getSQLiteHandle(ctx, id)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	tls, db := handle.rawTLS, handle.rawDB
	name := sqliteCString(tls, "close_attachment_root")
	rc := sqlite3.Xsqlite3_create_function_v2(tls, db, name, 0, sqlite3.SQLITE_UTF8, 0, sqliteCloseAttachmentRootFn, 0, 0, 0)
	sqlite3.Xsqlite3_free(tls, name)
	if rc != sqlite3.SQLITE_OK {
		t.Fatalf("registering validation failure helper: %d", rc)
	}

	const want = "invalid SQLite attachment path after open"
	if got := sqliteRunText(t, ctx, id.Int(), "ATTACH 'test.db' AS close_attachment_root()"); !strings.Contains(got, want) {
		t.Fatalf("post-open validation result = %s, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join("files", "test.db")); err != nil {
		t.Fatalf("stat the database SQLite opened before rejection: %v", err)
	}
	if _, ec := getSQLiteHandle(ctx, id); ec != types.E_INVARG {
		t.Fatalf("lookup rejected handle = %s, want E_INVARG", ec)
	}
	if err := handle.conn.Raw(func(any) error { return nil }); err == nil {
		t.Fatal("rejected connection is still open")
	}
}

// PRAGMA database_list gives absolute paths, and ToastStunt attaches them.
func TestSQLiteAttachesPathFromDatabaseList(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := sqliteWizardCtx()
	defer sqliteCloseAllHandles(ctx)
	open := func(name string) int64 {
		return sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(name)})))
	}
	a, b := open("a.db"), open("b.db")
	sqliteRunText(t, ctx, a, "CREATE TABLE own (v); INSERT INTO own VALUES (7)")
	rows := sqliteMustResult(t, builtinSqliteQuery(ctx, []types.Value{types.NewInt(a), types.NewStr("PRAGMA database_list")}))
	path := rows.Elements()[0].Elements()[2]
	if got := sqliteExecText(t, ctx, b, "ATTACH ? AS other", path); got != "{}" {
		t.Fatalf("ATTACH %s = %s", path, got)
	}
	if got := sqliteRunText(t, ctx, b, "SELECT v FROM other.own"); got != "{{7}}" {
		t.Errorf("attached rows = %s, want {{7}}", got)
	}
	outside := filepath.Join(t.TempDir(), "outside.db")
	if got := sqliteExecText(t, ctx, b, "ATTACH ? AS outside", types.NewStr(outside)); got == "{}" {
		t.Errorf("ATTACH outside files/ succeeded")
	}
	if _, err := os.Stat(outside); err == nil {
		t.Errorf("ATTACH created a file outside files/")
	}
}
