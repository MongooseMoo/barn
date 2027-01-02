package builtins

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func newSQLiteFilesDir(t *testing.T) *Execution {
	t.Helper()
	t.Chdir(t.TempDir())
	// sqlite_open never creates files/ (Toast sqlite.cc:213-270).
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := sqliteWizardCtx()
	t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
	return ctx
}

// sqlite3_open takes "files/" plus the name as a plain file name: Toast does
// not ask for URI names, so nothing in it is a parameter.
func TestSqliteOpenTakesNamesLiterally(t *testing.T) {
	names := []string{" lead", "percent%41.db", "hash#x%3f.db"}
	if runtime.GOOS != "windows" { // where "?" and ":" cannot be in a file name, nor a space end it
		names = append(names, "  ", "dir?x=1", "file:y.db?mode=memory", "inject.db?_pragma=user_version=42", "v.db?vfs=none", "q%3f?#.db")
	}
	ctx := newSQLiteFilesDir(t)
	for _, name := range names {
		h := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(name)})))
		if got := sqliteRunText(t, ctx, h, "CREATE TABLE t(x); INSERT INTO t VALUES (7); SELECT x FROM t; PRAGMA user_version"); got != "{{7}, {0}}" {
			t.Errorf("queries on %q = %s, want {{7}, {0}}", name, got)
		}
		if st, err := os.Stat("files/" + name); err != nil || st.Size() == 0 {
			t.Errorf("database file %q: %v, %v", name, st, err)
		}
	}
	entries, err := os.ReadDir("files")
	if err != nil || len(entries) != len(names) {
		t.Errorf("files/ holds %v (%v), want one file for each of %q", entries, err, names)
	}
	if runtime.GOOS != "windows" {
		mem := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})))
		if got := sqliteExecText(t, ctx, mem, "ATTACH ? AS a", types.NewStr("dir?x=1")); got != "{}" {
			t.Errorf("ATTACH of a name with a question mark = %s", got)
		}
		if got := sqliteRunText(t, ctx, mem, "SELECT x FROM a.t"); got != "{{7}}" {
			t.Errorf("attached rows = %s, want {{7}}", got)
		}
	}
}

// Toast raises sqlite3_errmsg of the failed open, without the driver's
// "(14)" and repeated texts.
func TestSqliteOpenErrorTextIsErrmsg(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "missing", "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if got := sqliteOpenErrorText(db.Ping()); got != "unable to open database file" {
		t.Fatalf("open error = %q", got)
	}
}

// sqlite3_open does not read the file, so a file that is not a database opens
// and the first statement reports it.
func TestSqliteOpenOfFileThatIsNotADatabase(t *testing.T) {
	ctx := newSQLiteFilesDir(t)
	if err := os.WriteFile("files/note.txt", []byte("this file is a note, not a database, and it is longer than a header\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr("note.txt")})))
	for range 2 {
		if got := sqliteRunText(t, ctx, h, "SELECT * FROM sqlite_master"); got != `"file is not a database"` {
			t.Fatalf("query = %s", got)
		}
	}
	if got := sqliteExecText(t, ctx, h, "CREATE TABLE t(x)"); got != `"file is not a database"` {
		t.Fatalf("execute = %s", got)
	}
	sqliteMustResult(t, builtinSqliteClose(ctx, []types.Value{types.NewInt(h)}))
}

// Toast resolves a relative ATTACH name from the working directory. One that
// lies in files/ attaches that file.
func TestSqliteAttachResolvesNamesInFilesFromWorkingDirectory(t *testing.T) {
	ctx := newSQLiteFilesDir(t)
	a := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr("att.db")})))
	sqliteRunText(t, ctx, a, "CREATE TABLE t(x); INSERT INTO t VALUES (7)")
	for _, name := range []string{"files/att.db", "./files/att.db", "files//att.db"} {
		h := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})))
		if got := sqliteExecText(t, ctx, h, "ATTACH ? AS other", types.NewStr(name)); got != "{}" {
			t.Errorf("ATTACH %q = %s", name, got)
			continue
		}
		if got := sqliteRunText(t, ctx, h, "SELECT x FROM other.t"); got != "{{7}}" {
			t.Errorf("rows of %q = %s, want {{7}}", name, got)
		}
	}
	h := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})))
	for _, name := range []string{"../out.db", "files/../../out.db", "filesx/../../out.db"} {
		if got := sqliteExecText(t, ctx, h, "ATTACH ? AS other", types.NewStr(name)); got == "{}" {
			t.Errorf("ATTACH %q left files/", name)
		}
	}
	if _, err := os.Stat(filepath.Join("..", "out.db")); !os.IsNotExist(err) {
		t.Errorf("a file was created outside files/: %v", err)
	}
}

// bf_sqlite_close and bf_sqlite_interrupt name the handle they refuse
// (sqlite.cc:302, 643), and every builtin takes it as a C int.
func TestSqliteHandleArgumentMatchesToast(t *testing.T) {
	ctx := sqliteWizardCtx()
	defer sqliteCloseAllHandles(ctx)
	h := sqliteMustInt(t, sqliteMustResult(t, openSQLiteMemory(ctx)))
	for name, builtin := range map[string]BuiltinFunc{"sqlite_close": builtinSqliteClose, "sqlite_interrupt": builtinSqliteInterrupt} {
		for arg, want := range map[int64]string{
			5:              `{E_INVARG, "Invalid database handle", 5}`,
			-1:             `{E_INVARG, "Invalid database handle", -1}`,
			4294967296 + 5: `{E_INVARG, "Invalid database handle", 5}`,
		} {
			res := builtin(ctx, []types.Value{types.NewInt(arg)})
			if !res.IsError() || res.Val.String() != want {
				t.Errorf("%s(%d) = %+v, want %s", name, arg, res, want)
			}
		}
	}
	wide := types.NewInt(4294967296 + h)
	if got := sqliteRunText(t, ctx, wide.Int(), "SELECT 7"); got != "{{7}}" {
		t.Errorf("query on a wide handle = %s", got)
	}
	sqliteMustResult(t, builtinSqliteInfo(ctx, []types.Value{wide}))
	sqliteMustResult(t, builtinSqliteClose(ctx, []types.Value{wide}))
	if got := sqliteMustResult(t, builtinSqliteHandles(ctx, nil)).String(); got != "{}" {
		t.Errorf("handles after the close = %s", got)
	}
}

// bf_sqlite_close refuses a handle with threaded statements running or
// waiting (sqlite.cc:305) and otherwise closes at once: the task never
// suspends. sqlite_info counts those statements as locks.
func TestSqliteCloseRefusesWhileThreadedStatementsRun(t *testing.T) {
	ctx, taskValue := sqliteAsyncCtx()
	defer sqliteCloseAllHandles(ctx)
	id := sqliteMustResult(t, openSQLiteMemory(ctx))
	handle, _ := getSQLiteHandle(ctx, id)
	if !beginSQLiteOperation(handle) { // holds the statement below in its queue
		t.Fatal("could not occupy the SQLite operation slot")
	}
	release := sync.OnceFunc(func() { endSQLiteOperation(handle) })
	defer release()
	if got := builtinSqliteQuery(ctx, []types.Value{id, types.NewStr("SELECT 7")}).Flow; got != types.FlowSuspend {
		t.Fatalf("query flow = %v, want suspension", got)
	}
	other, otherTask := sqliteAsyncCtx()
	other.Session = ctx.Session
	locks := func() string {
		t.Helper()
		return sqliteMapGet(t, sqliteMustResult(t, builtinSqliteInfo(other, []types.Value{id})), "locks").String()
	}
	if got := locks(); got != "0" {
		t.Fatalf("locks before the query's slice committed = %s, want 0", got)
	}
	FlushPendingEffects(ctx)
	if got := locks(); got != "1" {
		t.Fatalf("locks = %s, want 1", got)
	}
	const want = `{E_PERM, "Handle can't be closed until all worker threads are finished", 0}`
	if res := builtinSqliteClose(other, []types.Value{id}); !res.IsError() || res.Val.String() != want {
		t.Fatalf("sqlite_close = %+v, want %s", res, want)
	}
	release()
	waitForSQLiteResume(t, taskValue)
	if got := taskValue.WakeValue.String(); got != "{{7}}" {
		t.Fatalf("query result after the refused close = %s", got)
	}
	if got := locks(); got != "0" {
		t.Fatalf("locks after the query = %s, want 0", got)
	}
	if got := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteClose(other, []types.Value{id}))); got != 0 {
		t.Fatalf("sqlite_close = %d, want 0", got)
	}
	if got := otherTask.GetState(); got != task.TaskRunning {
		t.Fatalf("closing task state = %v, want it still running", got)
	}
}

// bf_sqlite_last_insert_row_id reads the connection at once, without a thread.
func TestSqliteLastInsertRowIDDoesNotSuspend(t *testing.T) {
	ctx, taskValue := sqliteAsyncCtx()
	defer sqliteCloseAllHandles(ctx)
	id := sqliteMustResult(t, openSQLiteMemory(ctx))
	if got := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLastInsertRowID(ctx, []types.Value{id}))); got != 0 {
		t.Fatalf("last insert row id = %d, want 0", got)
	}
	if got := taskValue.GetState(); got != task.TaskRunning {
		t.Fatalf("task state = %v, want it still running", got)
	}
}
