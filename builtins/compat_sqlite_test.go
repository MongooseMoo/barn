package builtins

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func resetSQLiteTestState(t *testing.T) { t.Helper() }

// TestSqliteOpenRefusesSandboxEscape confirms the sole sqlite path entry point
// (sqlite_open) rejects a traversal escape with E_INVARG, matching the fileio
// builtins (and Toast's file_resolve_path -> file_verify_path NULL -> E_INVARG,
// toaststunt/src/sqlite.cc:241-246).
func TestSqliteOpenRefusesSandboxEscape(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })

	ctx := sqliteWizardCtx()
	for _, escape := range []string{"../escape.db", "../../etc/escape.db"} {
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr(escape)})
		if !res.IsError() || res.Error != types.E_INVARG {
			t.Fatalf("sqlite_open(%q): want E_INVARG, got result=%v err=%v",
				escape, res.Val, res.Error)
		}
	}
}

func sqliteWizardCtx() *Execution {
	ctx := newTestExecution()
	ctx.Player = 3
	ctx.Programmer = 3
	setProgrammerWizard(ctx.Context, true)
	// A snapshot keeps the transactional path these tests had with no store:
	// a direct transaction would start threaded work at once instead of
	// deferring it to the commit (deferThreadedOperation).
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	return ctx
}

func sqliteMustResult(t *testing.T, result types.Result) types.Value {
	t.Helper()
	if result.IsError() {
		t.Fatalf("unexpected error %v", result.Error)
	}
	return result.Val
}

func sqliteMustInt(t *testing.T, value types.Value) int64 {
	t.Helper()
	if value.Type() != types.TYPE_INT {
		t.Fatalf("expected int, got %T", value)
	}
	return value.Int()
}

func sqliteMustList(t *testing.T, value types.Value) types.Value {
	t.Helper()
	if value.Type() != types.TYPE_LIST {
		t.Fatalf("expected list, got %T", value)
	}
	return value
}

func sqliteMustMap(t *testing.T, value types.Value) types.Value {
	t.Helper()
	if value.Type() != types.TYPE_MAP {
		t.Fatalf("expected map, got %T", value)
	}
	return value
}

func sqliteMustString(t *testing.T, value types.Value) string {
	t.Helper()
	if value.Type() != types.TYPE_STR {
		t.Fatalf("expected string, got %T", value)
	}
	return value.Str()
}

func sqliteMapGet(t *testing.T, m types.Value, key string) types.Value {
	t.Helper()
	value, ok := m.MapGet(types.NewStr(key))
	if !ok {
		t.Fatalf("missing key %q", key)
	}
	return value
}

func sqliteAsyncCtx() (*Execution, *task.State) {
	ctx := sqliteWizardCtx()
	taskValue := task.NewState(1, ctx.Programmer, 1000, 1)
	taskValue.SetState(task.TaskRunning)
	ctx.Task = taskValue
	ctx.CanSuspend = true
	wireTestTaskHost(ctx)
	return ctx, taskValue
}

func waitForSQLiteResume(t *testing.T, taskValue *task.State) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for taskValue.GetState() == task.TaskSuspended && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := taskValue.GetState(); got != task.TaskQueued {
		t.Fatalf("task state = %v, want queued after SQLite completion", got)
	}
}

func TestSqliteAsyncErrorAlwaysResumesTask(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })

	ctx, taskValue := sqliteAsyncCtx()
	handle := newSQLiteHandle(1, ":memory:", nil, nil)
	handle.closed = true

	result := sqliteExecOrQueryAsync(ctx, "sqlite_query", handle, "SELECT 1", types.Value{}, false)
	if result.Flow != types.FlowSuspend {
		t.Fatalf("result flow = %v, want suspend", result.Flow)
	}
	FlushPendingEffects(ctx)
	waitForSQLiteResume(t, taskValue)
	if taskValue.WakeValue.Type() != types.TYPE_ERR || taskValue.WakeValue.ErrCode() != types.E_INVARG {
		t.Fatalf("wake value = %v, want E_INVARG", taskValue.WakeValue)
	}
}

func TestSqliteCloseWaitsOffTaskGoroutine(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })

	ctx, taskValue := sqliteAsyncCtx()
	handle := newSQLiteHandle(1, ":memory:", nil, nil)
	handle.activeOps = 1
	ctx.Session.runtime.sqlite.mu.Lock()
	ctx.Session.runtime.sqlite.handles[handle.id] = handle
	ctx.Session.runtime.sqlite.mu.Unlock()

	returned := make(chan types.Result, 1)
	go func() {
		returned <- builtinSqliteClose(ctx, []types.Value{types.NewInt(handle.id)})
	}()
	select {
	case result := <-returned:
		if result.Flow != types.FlowSuspend {
			t.Fatalf("result flow = %v, want suspend", result.Flow)
		}
	case <-time.After(time.Second):
		t.Fatal("sqlite_close blocked the task goroutine")
	}

	if got := taskValue.GetState(); got != task.TaskSuspended {
		t.Fatalf("task state = %v, want suspended while close waits", got)
	}
	FlushPendingEffects(ctx)
	handle.mu.Lock()
	handle.activeOps = 0
	handle.cond.Broadcast()
	handle.mu.Unlock()
	waitForSQLiteResume(t, taskValue)
	if taskValue.WakeValue.Type() != types.TYPE_INT || taskValue.WakeValue.Int() != 0 {
		t.Fatalf("wake value = %v, want 0", taskValue.WakeValue)
	}
}

func TestSessionCloseWakesQueuedSQLiteOperation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := sqliteWizardCtx()
		handle := newSQLiteHandle(1, ":memory:", nil, nil)
		handle.activeOps = 1
		ctx.Session.runtime.sqlite.handles[1] = handle
		queued := make(chan bool, 1)
		go func() { queued <- beginSQLiteOperation(handle) }()
		synctest.Wait()

		closed := make(chan error, 1)
		go func() { closed <- ctx.Session.Close() }()
		synctest.Wait()
		select {
		case started := <-queued:
			if started {
				t.Error("queued operation started on a closed handle")
			}
		default:
			t.Error("queued operation did not wake when the handle closed")
		}
		endSQLiteOperation(handle)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}

func TestSqliteOpenPublishesInitializedHandle(t *testing.T) {
	ctx := sqliteWizardCtx()
	defer sqliteCloseAllHandles(ctx)
	opened := make(chan types.Result, 1)
	go func() {
		opened <- builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})
	}()
	var handle *sqliteHandle
	deadline := time.Now().Add(time.Second)
	for handle == nil && time.Now().Before(deadline) {
		handle, _ = getSQLiteHandle(ctx, types.NewInt(1))
		if handle == nil {
			runtime.Gosched()
		}
	}
	// Inspect before receiving the open result: the registry lookup must
	// itself synchronize all connection initialization.
	initialized := handle != nil && handle.db != nil && handle.conn != nil && handle.rawDB != 0
	if got := sqliteMustInt(t, sqliteMustResult(t, <-opened)); got != 1 {
		t.Fatalf("open returned handle %d, want 1", got)
	}
	if !initialized {
		t.Fatal("lookup did not return an initialized SQLite handle")
	}
}

func TestSqliteCloseDiscardPreservesHandle(t *testing.T) {
	ctx, taskValue := sqliteAsyncCtx()
	defer sqliteCloseAllHandles(ctx)
	id := sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")}))
	handle, code := getSQLiteHandle(ctx, id)
	if code != types.E_NONE {
		t.Fatal(code)
	}
	args := []types.Value{id}
	if got := builtinSqliteClose(ctx, args).Flow; got != types.FlowSuspend {
		t.Fatalf("close flow = %v, want suspension", got)
	}
	DiscardPendingEffects(ctx)
	if got, code := getSQLiteHandle(ctx, id); got != handle || code != types.E_NONE {
		t.Fatalf("discarded close lost handle %v, lookup = %v", id, code)
	}
	if err := handle.conn.PingContext(context.Background()); err != nil {
		t.Fatalf("discarded close broke the live connection: %v", err)
	}

	taskValue.SetState(task.TaskRunning)
	if got := builtinSqliteClose(ctx, args).Flow; got != types.FlowSuspend {
		t.Fatalf("retried close flow = %v, want suspension", got)
	}
	FlushPendingEffects(ctx)
	waitForSQLiteResume(t, taskValue)
	if _, code := getSQLiteHandle(ctx, id); code != types.E_INVARG {
		t.Fatalf("committed close lookup = %v, want E_INVARG", code)
	}
	if err := handle.conn.PingContext(context.Background()); !errors.Is(err, sql.ErrConnDone) {
		t.Fatalf("committed close ping = %v, want sql.ErrConnDone", err)
	}
}

func TestSqliteLimitWaitsForActiveOperation(t *testing.T) {
	ctx := sqliteWizardCtx()
	defer sqliteCloseAllHandles(ctx)
	id := sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")}))
	handle, code := getSQLiteHandle(ctx, id)
	if code != types.E_NONE {
		t.Fatal(code)
	}
	category := types.NewStr("LIMIT_LENGTH")
	get := []types.Value{id, category, types.NewInt(-1)}
	set := []types.Value{id, category, types.NewInt(3)}
	prior := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLimit(ctx, get)))
	synctest.Test(t, func(t *testing.T) {
		if !beginSQLiteOperation(handle) {
			t.Fatal("could not occupy the SQLite operation slot")
		}
		defer endSQLiteOperation(handle)
		var changed types.Result
		go func() { changed = builtinSqliteLimit(ctx, set) }()
		synctest.Wait()
		if got := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLimit(ctx, get))); got != prior {
			t.Errorf("active operation observed changed limit %d, want %d", got, prior)
		}
		endSQLiteOperation(handle)
		synctest.Wait()
		if got := sqliteMustInt(t, sqliteMustResult(t, changed)); got != prior {
			t.Errorf("limit setter returned prior %d, want %d", got, prior)
		}
	})
	if got := sqliteRunText(t, ctx, id.Int(), "SELECT 'abcdef'"); got != `"string or blob too big"` {
		t.Fatalf("query after lowering limit = %s", got)
	}
}

func TestSqliteLimitWaitStopsOnSliceCancellation(t *testing.T) {
	ctx := sqliteWizardCtx()
	defer sqliteCloseAllHandles(ctx)
	id := sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")}))
	handle, code := getSQLiteHandle(ctx, id)
	if code != types.E_NONE {
		t.Fatal(code)
	}
	category := types.NewStr("LIMIT_LENGTH")
	get := []types.Value{id, category, types.NewInt(-1)}
	set := []types.Value{id, category, types.NewInt(3)}
	prior := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLimit(ctx, get)))
	synctest.Test(t, func(t *testing.T) {
		if !beginSQLiteOperation(handle) {
			t.Fatal("could not occupy the SQLite operation slot")
		}
		defer endSQLiteOperation(handle)
		var cancel context.CancelFunc
		ctx.SliceContext, cancel = context.WithCancel(context.Background())
		defer cancel()
		done := make(chan types.Result, 1)
		go func() { done <- builtinSqliteLimit(ctx, set) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case result := <-done:
			if !result.IsError() || result.Error != types.E_INTRPT {
				t.Fatalf("cancelled limit setter = %+v, want E_INTRPT", result)
			}
		default:
			t.Fatal("cancelled limit setter still waits for the active operation")
		}
		if got := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLimit(ctx, get))); got != prior {
			t.Fatalf("cancelled limit setter changed limit to %d, want %d", got, prior)
		}
	})
}

func TestSqliteOpenInfoAndHandles(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })

	ctx := sqliteWizardCtx()
	handleValue := sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")}))
	handleID := sqliteMustInt(t, handleValue)

	info := sqliteMustMap(t, sqliteMustResult(t, builtinSqliteInfo(ctx, []types.Value{types.NewInt(handleID)})))
	if got := sqliteMustString(t, sqliteMapGet(t, info, "path")); got != ":memory:" {
		t.Fatalf("path = %q, want :memory:", got)
	}
	if got := sqliteMustInt(t, sqliteMapGet(t, info, "parse_types")); got != 1 {
		t.Fatalf("parse_types = %d, want 1", got)
	}
	if got := sqliteMustInt(t, sqliteMapGet(t, info, "parse_objects")); got != 1 {
		t.Fatalf("parse_objects = %d, want 1", got)
	}
	if got := sqliteMustInt(t, sqliteMapGet(t, info, "sanitize_strings")); got != 0 {
		t.Fatalf("sanitize_strings = %d, want 0", got)
	}
	if got := sqliteMustInt(t, sqliteMapGet(t, info, "locks")); got != 0 {
		t.Fatalf("locks = %d, want 0", got)
	}

	handles := sqliteMustList(t, sqliteMustResult(t, builtinSqliteHandles(ctx, nil)))
	if handles.Len() != 1 || sqliteMustInt(t, handles.Get(1)) != handleID {
		t.Fatalf("unexpected handles %v", handles)
	}
}

func TestSqliteExecuteAndQueryShapes(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })

	ctx := sqliteWizardCtx()
	handleID := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})))

	sqliteMustResult(t, builtinSqliteQuery(ctx, []types.Value{
		types.NewInt(handleID),
		types.NewStr("CREATE TABLE t(id INTEGER PRIMARY KEY, n INTEGER, x REAL, obj TEXT, label TEXT)"),
	}))
	inserted := sqliteMustList(t, sqliteMustResult(t, builtinSqliteExecute(ctx, []types.Value{
		types.NewInt(handleID),
		types.NewStr("INSERT INTO t(n, x, obj, label) VALUES (?, ?, ?, ?)"),
		types.NewList([]types.Value{types.NewInt(42), types.NewFloat(3.5), types.NewObj(0), types.NewStr("alpha")}),
	})))
	if inserted.Len() != 0 {
		t.Fatalf("insert result = %v, want {}", inserted)
	}

	lastID := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLastInsertRowID(ctx, []types.Value{types.NewInt(handleID)})))
	if lastID != 1 {
		t.Fatalf("last insert row id = %d, want 1", lastID)
	}

	rows := sqliteMustList(t, sqliteMustResult(t, builtinSqliteQuery(ctx, []types.Value{
		types.NewInt(handleID),
		types.NewStr("SELECT id, n, x, obj, label FROM t"),
	})))
	if rows.Len() != 1 {
		t.Fatalf("row count = %d, want 1", rows.Len())
	}
	row := sqliteMustList(t, rows.Get(1))
	if sqliteMustInt(t, row.Get(1)) != 1 || sqliteMustInt(t, row.Get(2)) != 42 {
		t.Fatalf("unexpected numeric columns %v", row)
	}
	if got := row.Get(3).Float(); got != 3.5 {
		t.Fatalf("float column = %v, want 3.5", got)
	}
	// Toast parses "#0" text into an object (sqlite.cc string_to_moo_type).
	if got := row.Get(4); got.Type() != types.TYPE_OBJ || got.ID() != 0 {
		t.Fatalf("obj column = %v, want #0", got)
	}
	if got := sqliteMustString(t, row.Get(5)); got != "alpha" {
		t.Fatalf("label column = %q, want alpha", got)
	}

	headers := sqliteMustList(t, sqliteMustResult(t, builtinSqliteQuery(ctx, []types.Value{
		types.NewInt(handleID),
		types.NewStr("SELECT n AS first, label FROM t"),
		types.NewInt(1),
	})))
	headerRow := sqliteMustList(t, headers.Get(1))
	firstPair := sqliteMustList(t, headerRow.Get(1))
	if sqliteMustString(t, firstPair.Get(1)) != "first" || sqliteMustInt(t, firstPair.Get(2)) != 42 {
		t.Fatalf("unexpected header row %v", headerRow)
	}
}

func TestSqliteLimitNameAndNumberParity(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })

	ctx := sqliteWizardCtx()
	handleID := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})))

	nameLimit := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLimit(ctx, []types.Value{
		types.NewInt(handleID),
		types.NewStr("LIMIT_COLUMN"),
		types.NewInt(-1),
	})))
	numberLimit := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLimit(ctx, []types.Value{
		types.NewInt(handleID),
		types.NewInt(2),
		types.NewInt(-1),
	})))
	if nameLimit != numberLimit || nameLimit <= 0 {
		t.Fatalf("limit mismatch: name=%d number=%d", nameLimit, numberLimit)
	}

	prev := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLimit(ctx, []types.Value{
		types.NewInt(handleID),
		types.NewInt(2),
		types.NewInt(nameLimit - 1),
	})))
	if prev != nameLimit {
		t.Fatalf("previous limit = %d, want %d", prev, nameLimit)
	}

	current := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteLimit(ctx, []types.Value{
		types.NewInt(handleID),
		types.NewStr("LIMIT_COLUMN"),
		types.NewInt(-1),
	})))
	if current != nameLimit-1 {
		t.Fatalf("current limit = %d, want %d", current, nameLimit-1)
	}
}

// sqliteCloseAllHandles releases every open database so Windows can delete the
// test's temporary files; sqlite_close itself completes off-task.
func sqliteCloseAllHandles(ctx *Execution) {
	_ = ctx.Session.Close()
}

// TestSqliteOpenWithoutFilesDirectoryFails pins Toast's bf_sqlite_open
// (toaststunt/src/sqlite.cc:213-270): it resolves the path under files/ and
// calls sqlite3_open, which cannot create a database in a missing directory.
// With files/ missing every open raises E_NONE "unable to open database
// file", and nothing creates files/ (only file_mkdir("") does,
// src/fileio.cc:1336).
func TestSqliteOpenWithoutFilesDirectoryFails(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })
	t.Chdir(t.TempDir())

	ctx := sqliteWizardCtx()
	t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
	for attempt := 1; attempt <= 2; attempt++ {
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr("sqlite/sound.sqlite"), types.NewInt(6)})
		if res.Flow != types.FlowException || res.Error != types.E_NONE {
			t.Fatalf("attempt %d: want raised E_NONE, got flow=%v err=%v val=%v", attempt, res.Flow, res.Error, res.Val)
		}
		if res.Val.Type() != types.TYPE_LIST || res.Val.Len() < 2 {
			t.Fatalf("attempt %d: raise payload = %v", attempt, res.Val)
		}
		if msg := res.Val.Get(2); msg.Type() != types.TYPE_STR || msg.Str() != "unable to open database file" {
			t.Fatalf("attempt %d: message = %v, want \"unable to open database file\"", attempt, res.Val)
		}
		if _, err := os.Stat("files"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("attempt %d: files/ exists after a failed sqlite_open (stat err %v)", attempt, err)
		}
	}
	if handles := sqliteMustList(t, sqliteMustResult(t, builtinSqliteHandles(ctx, nil))).Len(); handles != 0 {
		t.Fatalf("failed opens left %d handles", handles)
	}
}

// TestSqliteOpenFilePathReportedUnderFiles pins the MOO-visible path of a
// file-backed database to Toast's file_resolve_path output: file_subdir plus
// the caller's spelling with one leading "/" removed, forward slashes on every
// platform (toaststunt/src/fileio.cc:318-335, sqlite.cc:279,351). Mongoose's
// #3882::is_open compares sqlite_info()["path"] with "files/" + path, so a
// platform-native separator makes every wrapped query raise "not open".
func TestSqliteOpenFilePathReportedUnderFiles(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })
	t.Chdir(t.TempDir())
	// sqlite_open never creates files/ (Toast sqlite.cc:213-270).
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := sqliteWizardCtx()
	t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
	for spelled, want := range map[string]string{
		"probe.sqlite":        "files/probe.sqlite",
		"/slashed.sqlite":     "files/slashed.sqlite",
		"nested/dir.sqlite":   "files/nested/dir.sqlite",
		"/nested/dir2.sqlite": "files/nested/dir2.sqlite",
	} {
		if strings.Contains(spelled, "nested") {
			if err := os.MkdirAll("files/nested", 0o755); err != nil {
				t.Fatal(err)
			}
		}
		handleID := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(spelled)})))
		info := sqliteMustMap(t, sqliteMustResult(t, builtinSqliteInfo(ctx, []types.Value{types.NewInt(handleID)})))
		if got := sqliteMustString(t, sqliteMapGet(t, info, "path")); got != want {
			t.Fatalf("sqlite_open(%q): info path = %q, want %q", spelled, got, want)
		}
		if _, err := os.Stat(filepath.FromSlash(want)); err != nil {
			t.Fatalf("sqlite_open(%q): database file not at %q: %v", spelled, want, err)
		}
	}
}

// TestSqliteOpenSamePathTwiceRaisesWithExistingHandle pins Toast's
// database_already_open check (toaststunt/src/sqlite.cc:140-150, 249-256): a
// second open of the same resolved path raises E_INVARG carrying the message
// "Database already open with handle: N" and the existing handle as the value,
// allocates nothing, and ":memory:" databases never collide.
func TestSqliteOpenSamePathTwiceRaisesWithExistingHandle(t *testing.T) {
	resetSQLiteTestState(t)
	t.Cleanup(func() { resetSQLiteTestState(t) })
	t.Chdir(t.TempDir())
	// sqlite_open never creates files/ (Toast sqlite.cc:213-270).
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := sqliteWizardCtx()
	t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
	first := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr("dup.sqlite")})))
	before := sqliteMustList(t, sqliteMustResult(t, builtinSqliteHandles(ctx, nil))).Len()

	for _, respelled := range []string{"dup.sqlite", "/dup.sqlite"} {
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr(respelled)})
		if res.Flow != types.FlowException || res.Error != types.E_INVARG {
			t.Fatalf("sqlite_open(%q) second open: want raised E_INVARG, got flow=%v err=%v val=%v", respelled, res.Flow, res.Error, res.Val)
		}
		if res.Val.Type() != types.TYPE_LIST || res.Val.Len() != 3 {
			t.Fatalf("sqlite_open(%q): raise payload = %v, want {code, message, value}", respelled, res.Val)
		}
		wantMsg := fmt.Sprintf("Database already open with handle: %d", first)
		if got := res.Val.Get(2).Str(); got != wantMsg {
			t.Fatalf("sqlite_open(%q): message = %q, want %q", respelled, got, wantMsg)
		}
		if got := sqliteMustInt(t, res.Val.Get(3)); got != first {
			t.Fatalf("sqlite_open(%q): value = %d, want existing handle %d", respelled, got, first)
		}
	}
	if after := sqliteMustList(t, sqliteMustResult(t, builtinSqliteHandles(ctx, nil))).Len(); after != before {
		t.Fatalf("duplicate open allocated a handle: %d -> %d", before, after)
	}

	m1 := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})))
	m2 := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})))
	if m1 == m2 {
		t.Fatalf(":memory: opened twice returned the same handle %d", m1)
	}
}
