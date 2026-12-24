package engine

import (
	"os"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// An inline SQLite statement that SQLite reports as read-only skips the
// irreversible-effect boundary: no exclusive commit gate, and the attempt stays
// retryable. It is serialized by the store's external write epoch instead
// (db/store/store_external_reads.go), so the tests below also check that a
// reader cannot commit across an SQLite writer.

// sqliteReadOnlyFixture is a runtime with an open in-memory SQLite handle in
// #0.h holding table t(x), and test builtins the task programs call.
type sqliteReadOnlyFixture struct {
	rt    *Runtime
	store *dbstore.Store
}

func newSQLiteReadOnlyFixture(t *testing.T, extra ...builtins.Descriptor) *sqliteReadOnlyFixture {
	t.Helper()
	store := newBoundaryTestStore(t)
	if ec := store.DirectTxn().DefineProperty(0, "h", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	var probe builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		flag := func(b bool) types.Value {
			if b {
				return types.NewInt(1)
			}
			return types.NewInt(0)
		}
		return types.Ok(types.NewList([]types.Value{flag(ctx.StoreTxn.IsCommitGateExempt()), flag(ctx.IrreversibleSideEffect)}))
	}
	descriptors := append([]builtins.Descriptor{testBuiltinSlot("gate_probe", 0, 0, []int64{}, &probe)}, extra...)
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 4, descriptors...)
	t.Cleanup(rt.Stop)
	f := &sqliteReadOnlyFixture{rt: rt, store: store}
	setup := f.task(t, 96000, `
#0.h = sqlite_open(":memory:");
sqlite_query(#0.h, "CREATE TABLE t(x INTEGER)");
return 1;
`)
	runSQLiteTaskToCompletion(t, rt, setup)
	if setup.Result.Flow != types.FlowReturn {
		t.Fatalf("setup: %+v", setup.Result)
	}
	t.Cleanup(func() { rt.EvalCommandOutput(0, "return sqlite_close(#0.h);") })
	return f
}

func (f *sqliteReadOnlyFixture) task(t *testing.T, id int64, source string) *Task {
	t.Helper()
	ticks, seconds := foregroundTaskLimits(nil)
	tk := NewTaskFull(id, 0, compileTestProgram(t, f.rt.registry, source), ticks, seconds)
	makeTestWizard(tk.Context, f.rt.store)
	return tk
}

// signalBuiltin is a test builtin whose first call closes reached and then
// waits (bounded) for proceed; later calls return at once.
func signalBuiltin(name string, reached, proceed chan struct{}) builtins.Descriptor {
	calls := 0
	var fn builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
		calls++
		if calls == 1 {
			close(reached)
			if proceed != nil {
				select {
				case <-proceed:
				case <-time.After(5 * time.Second):
				}
			}
		}
		return types.Ok(types.NewInt(int64(calls)))
	}
	return testBuiltinSlot(name, 0, 0, []int64{}, &fn)
}

func awaitSignal(t *testing.T, ch chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestSQLiteSpatialIndexAndSoundCatalog(t *testing.T) {
	const spatial = `sqlite_execute(#0.h, "INSERT INTO space VALUES (?, ?, ?)", {1, 2, 3});`
	const attach = `sqlite_execute(#0.h, "ATTACH ? AS catalog", {"sound.sqlite"});`
	const attachedWrite = `sqlite_query(#0.h, "INSERT INTO catalog.sounds VALUES (42)");`
	const memoryRead = `sqlite_query(#0.h, "SELECT count(*) FROM space");`
	const logInsert = `sqlite_query(logger, "INSERT INTO log VALUES (1)");`
	for _, tc := range []struct {
		name, setup, before, after, write, want string
	}{
		{"private_index", "", "", "", spatial, "{1, {{0}}}"},
		{"logger", "", "", "", logInsert, "{1, {{0}}}"},
		{"catalog_schema_read", "", "", "", `sqlite_query(#0.write_value,"PRAGMA table_info(sounds)",1);`, "{1, {{0}}}"},
		{"schema_read_beside_attachment", attach, "", "", `sqlite_query(#0.h,"PRAGMA table_info(space)",1);`, "{1, {{0}}}"},
		{"schema_read_and_write", attach, "", "", `sqlite_query(#0.h,"PRAGMA catalog.table_info(sounds); INSERT INTO catalog.sounds VALUES (7)");`, "{2, {{1}}}"},
		{"logger_prune", "", "", "", `sqlite_query(logger, "DELETE FROM log WHERE x < 0");`, "{1, {{0}}}"},
		{"independent_memory", "", memoryRead, "", `sqlite_query(other,"INSERT INTO t VALUES (2)");`, "{1, {{0}}}"},
		{"mixed_logger", "", `sqlite_query(logger, "SELECT count(*) FROM log");`, "", logInsert, "{2, {{0}}}"},
		{"unrelated_attached", attach, "", "", spatial, "{1, {{0}}}"},
		{"unrelated_transaction", attach, "", "", `sqlite_query(#0.h, "BEGIN");` + spatial + `sqlite_query(#0.h, "COMMIT");`, "{1, {{0}}}"},
		{"unrelated_attached_read", `sqlite_query(#0.h, "ATTACH 'log.sqlite' AS logs");`, memoryRead, "", logInsert, "{1, {{0}}}"},
		{"related_attached_read", `sqlite_query(#0.h, "ATTACH 'log.sqlite' AS logs");`, `sqlite_query(#0.h,"SELECT * FROM logs.log");`, "", logInsert, "{2, {{0}}}"},
		{"schema_shadows_unqualified_table", `sqlite_query(#0.h, "ATTACH 'log.sqlite' AS logs");`, `sqlite_query(#0.h,"SELECT x FROM log");`, "", `sqlite_query(#0.h,"CREATE TABLE log(x INTEGER)");`, "{2, {{0}}}"},
		{"mixed_attached_batch", `sqlite_query(#0.h, "ATTACH 'log.sqlite' AS logs");`, `sqlite_query(#0.h,"SELECT * FROM space; SELECT x FROM logs.log");`, "", logInsert, "{2, {{0}}}"},
		{"detached_name_reused", attach + `sqlite_query(#0.h, "DETACH catalog; ATTACH 'log.sqlite' AS catalog");`, "", "", `sqlite_query(#0.h, "INSERT INTO catalog.log VALUES (1)");`, "{1, {{0}}}"},
		{"file_alias", "", "", "", `reopened=sqlite_open("./sound.sqlite"); sqlite_query(reopened,"INSERT INTO sounds VALUES (42)");sqlite_close(reopened);`, "{2, {{1}}}"},
		{"attached_transaction", attach, "", "", `sqlite_query(#0.h, "BEGIN");` + attachedWrite + `sqlite_query(#0.h, "COMMIT");`, "{2, {{1}}}"},
		{"mixed_file_first", "", "", memoryRead, spatial, "{2, {{0}}}"},
		{"mixed_memory_first", "", memoryRead, "", spatial, "{2, {{0}}}"},
		{"attached_alias", attach, "", "", attachedWrite, "{2, {{1}}}"},
		{"attach_batch", "", "", "", `sqlite_query(#0.h, "ATTACH 'sound.sqlite' AS catalog; INSERT INTO catalog.sounds VALUES (42)");`, "{2, {{1}}}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			// sqlite_open never creates files/ (Toast sqlite.cc:213-270).
			if err := os.Mkdir("files", 0o755); err != nil {
				t.Fatal(err)
			}
			read, done := make(chan struct{}), make(chan struct{})
			f := newSQLiteReadOnlyFixture(t, signalBuiltin("pause_catalog", read, done))
			for _, name := range []string{"logger", "other"} {
				if ec := f.store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			setup := f.task(t, 96100, `set_thread_mode(0);
#0.write_value=sqlite_open("sound.sqlite");
#0.logger=sqlite_open("log.sqlite");
#0.other=sqlite_open(":memory:");
sqlite_query(#0.logger, "CREATE TABLE log(x INTEGER)");
sqlite_query(#0.other, "CREATE TABLE t(x INTEGER)");
sqlite_query(#0.write_value, "CREATE TABLE sounds(id INTEGER)");
sqlite_query(#0.h, "CREATE VIRTUAL TABLE space USING rtree(id, min_x, max_x)");
`+tc.setup+`return 1;`)
			runSQLiteTaskToCompletion(t, f.rt, setup)
			if setup.Result.Flow != types.FlowReturn {
				t.Fatal(setup.Result)
			}
			t.Cleanup(func() {
				f.rt.EvalCommandOutput(0, "sqlite_close(#0.logger); sqlite_close(#0.other); return sqlite_close(#0.write_value);")
			})
			reader := f.task(t, 96101, `set_thread_mode(0);logger=#0.logger;`+tc.before+`
sqlite_execute(#0.write_value, "SELECT total_changes(), (SELECT data_version FROM pragma_data_version), (SELECT schema_version FROM pragma_schema_version)", {});
rows=sqlite_query(#0.write_value,"SELECT count(*) FROM sounds");
`+tc.after+`n=pause_catalog(); #0.read_value=n; return {n, rows};`)
			writer := f.task(t, 96102, `set_thread_mode(0);logger=#0.logger;other=#0.other;`+tc.write+`return sqlite_query(#0.h,"SELECT count(*) FROM space");`)
			go func() {
				defer close(done)
				select {
				case <-read:
				case <-time.After(5 * time.Second):
					return
				}
				runSQLiteTaskToCompletion(t, f.rt, writer)
			}()
			runSQLiteTaskToCompletion(t, f.rt, reader)
			<-done
			if writer.Result.Flow != types.FlowReturn || (tc.write == spatial && writer.Result.Val.String() != "{{1}}") {
				t.Fatal(writer.Result)
			}
			if reader.Result.Flow != types.FlowReturn || reader.Result.Val.String() != tc.want {
				t.Fatalf("reader %s, want %s", reader.Result.Val.String(), tc.want)
			}
		})
	}
}

func TestInlineReadOnlySQLiteTakesNoGate(t *testing.T) {
	f := newSQLiteReadOnlyFixture(t)
	escalations := f.store.CommitEscalations()
	reader := f.task(t, 96001, `
set_thread_mode(0);
rows = sqlite_query(#0.h, "SELECT total_changes(), (SELECT data_version FROM pragma_data_version), (SELECT schema_version FROM pragma_schema_version)");
probe = gate_probe();
#0.write_value = 1;
return {length(rows), probe};
`)
	runSQLiteTaskToCompletion(t, f.rt, reader)
	if got := reader.Result.Val.String(); reader.Result.Flow != types.FlowReturn || got != "{1, {0, 0}}" {
		t.Fatalf("result = %+v (%s), want {1, {0, 0}}: no gate, attempt still retryable", reader.Result, got)
	}
	if got := f.store.CommitEscalations() - escalations; got != 0 {
		t.Fatalf("exclusive gate acquisitions = %d, want 0 for a read-only statement", got)
	}
	assertCommitGateReleased(t, f.store)
}

func TestInlineWritingSQLiteResumesWithoutGate(t *testing.T) {
	for _, tc := range []struct{ name, statement string }{
		{"insert", `sqlite_execute(#0.h, "INSERT INTO t VALUES (?)", {1})`},
		{"with_insert", `sqlite_query(#0.h, "WITH v(x) AS (SELECT 7) INSERT INTO t SELECT x FROM v")`},
		{"pragma_write", `sqlite_query(#0.h, "PRAGMA user_version = 3")`},
		{"pragma_setting", `sqlite_query(#0.h, "PRAGMA cache_size = 100")`},
		{"begin", `sqlite_query(#0.h, "BEGIN"); sqlite_query(#0.h, "COMMIT")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSQLiteReadOnlyFixture(t)
			escalations := f.store.CommitEscalations()
			epoch := f.store.ExternalWrites()
			writer := f.task(t, 96002, "set_thread_mode(0);\n"+tc.statement+";\nreturn gate_probe();\n")
			runSQLiteTaskToCompletion(t, f.rt, writer)
			if got := writer.Result.Val.String(); writer.Result.Flow != types.FlowReturn || got != "{0, 0}" {
				t.Fatalf("result = %+v (%s), want {0, 0}: retryable suffix without a gate", writer.Result, got)
			}
			if got := f.store.CommitEscalations() - escalations; got != 0 {
				t.Fatalf("exclusive gate acquisitions = %d, want 0", got)
			}
			if f.store.ExternalWrites() == epoch {
				t.Fatal("a writing statement did not move the external write epoch")
			}
			assertCommitGateReleased(t, f.store)
		})
	}
}

// The anomaly the gate used to rule out: reader R reads SQLite, writer W then
// inserts a row and commits a store write after reading what R is about to
// write. If R committed on its first attempt, R would precede W in SQLite (it
// did not see the row) and follow W in the store (W did not see R's write): a
// cycle. R must lose validation and re-run, seeing the row.
func TestReadOnlySQLiteLosesToWriterCommittedBetween(t *testing.T) {
	readerRead, writerDone := make(chan struct{}), make(chan struct{})
	attempts := 0
	var attemptNo builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
		attempts++
		return types.Ok(types.NewInt(int64(attempts)))
	}
	f := newSQLiteReadOnlyFixture(t, signalBuiltin("wait_for_writer", readerRead, writerDone), testBuiltinSlot("attempt_no", 0, 0, []int64{}, &attemptNo))
	reader := f.task(t, 96011, `
set_thread_mode(0);
n = attempt_no();
rows = sqlite_query(#0.h, "SELECT count(*) FROM t");
wait_for_writer();
#0.read_value = n;
return {n, rows};
`)
	writer := f.task(t, 96012, `
set_thread_mode(0);
v = #0.read_value;
sqlite_execute(#0.h, "INSERT INTO t VALUES (?)", {1});
#0.write_value = v + 100;
return v;
`)
	go func() {
		defer close(writerDone)
		select {
		case <-readerRead:
		case <-time.After(5 * time.Second):
			return
		}
		runSQLiteTaskToCompletion(t, f.rt, writer)
	}()
	retries := f.store.CommitRetries()
	runSQLiteTaskToCompletion(t, f.rt, reader)
	<-writerDone
	if got := writer.Result.Val.String(); writer.Result.Flow != types.FlowReturn || got != "0" {
		t.Fatalf("writer result = %+v (%s), want 0 (it read #0.read_value before the reader committed)", writer.Result, got)
	}
	if got := reader.Result.Val.String(); reader.Result.Flow != types.FlowReturn || got != "{2, {{1}}}" {
		t.Fatalf("reader result = %+v (%s), want {2, {{1}}}: the first attempt must lose to the writer and the re-run see its row", reader.Result, got)
	}
	if got := f.store.CommitRetries() - retries; got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
	assertCommitGateReleased(t, f.store)
}

// A reader that sees the INSERT must see the writer's prefix. A write in
// the paused suffix is private until that suffix commits.
func TestReadOnlySQLiteDuringWriterSuffixSeesPrefix(t *testing.T) {
	writerHolding, readerDone := make(chan struct{}), make(chan struct{})
	f := newSQLiteReadOnlyFixture(t, signalBuiltin("hold_after_insert", writerHolding, readerDone))
	writer := f.task(t, 96021, `
set_thread_mode(0);
#0.read_value = 6;
sqlite_execute(#0.h, "INSERT INTO t VALUES (?)", {1});
#0.write_value = 5;
hold_after_insert();
return 1;
`)
	reader := f.task(t, 96022, `
set_thread_mode(0);
v = {#0.read_value, #0.write_value};
rows = sqlite_query(#0.h, "SELECT count(*) FROM t");
return {v, rows};
`)
	writerFinished := make(chan struct{})
	go func() {
		defer close(writerFinished)
		runSQLiteTaskToCompletion(t, f.rt, writer)
	}()
	awaitSignal(t, writerHolding, "the writer to reach its suffix")
	retries := f.store.CommitRetries()
	runSQLiteTaskToCompletion(t, f.rt, reader)
	close(readerDone)
	<-writerFinished
	if got := reader.Result.Val.String(); reader.Result.Flow != types.FlowReturn || got != "{{6, 0}, {{1}}}" {
		t.Fatalf("reader result = %+v (%s), want the prefix and SQL row without the private suffix", reader.Result, got)
	}
	if got := f.store.CommitRetries() - retries; got != 0 {
		t.Fatalf("commit retries = %d, want 0", got)
	}
	if value, ec := f.store.DirectTxn().PropertyValue(0, "write_value"); ec != types.E_NONE || value.Int() != 5 {
		t.Fatalf("committed suffix = %v, %v", value, ec)
	}
	assertCommitGateReleased(t, f.store)
}

func TestInlineSQLiteRetriesOnlySuffix(t *testing.T) {
	var calls int
	var collide builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
		calls++
		if calls == 1 {
			if ec := ctx.Store.DirectTxn().SetPropertyValue(0, "read_value", types.NewInt(9)); ec != types.E_NONE {
				return types.Err(ec)
			}
		}
		return types.Ok(types.NewInt(int64(calls)))
	}
	f := newSQLiteReadOnlyFixture(t, testBuiltinSlot("collide_in_suffix", 0, 0, nil, &collide))
	writer := f.task(t, 96041, `
set_thread_mode(0);
#0.write_value = #0.write_value + 1;
x = 100;
v = {x, sqlite_query(#0.h, "INSERT INTO t VALUES (17) RETURNING x"), x + 1};
r = #0.read_value;
n = collide_in_suffix();
#0.write_value = #0.write_value + r;
return {v, n, #0.write_value, sqlite_query(#0.h, "SELECT x FROM t")};
`)
	retries := f.store.CommitRetries()
	runSQLiteTaskToCompletion(t, f.rt, writer)
	if got := writer.Result.Val.String(); writer.Result.Flow != types.FlowReturn || got != "{{100, {{17}}, 101}, 2, 10, {{17}}}" {
		t.Fatalf("expected one INSERT and retried suffix with intact stack, got %+v (%s)", writer.Result, got)
	}
	if got := f.store.CommitRetries() - retries; got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
}

// Two read-only statements in concurrent tasks do not exclude each other: both
// read before either commits, and both commit without a retry or the gate.
func TestConcurrentReadOnlySQLiteTasksBothCommit(t *testing.T) {
	firstRead, secondRead := make(chan struct{}), make(chan struct{})
	f := newSQLiteReadOnlyFixture(t, signalBuiltin("first_read", firstRead, secondRead), signalBuiltin("second_read", secondRead, firstRead))
	first := f.task(t, 96031, `
set_thread_mode(0);
rows = sqlite_query(#0.h, "SELECT count(*) FROM t");
first_read();
#0.write_value = 1;
return rows;
`)
	second := f.task(t, 96032, `
set_thread_mode(0);
rows = sqlite_query(#0.h, "SELECT count(*) FROM t");
second_read();
#0.read_value = 1;
return rows;
`)
	escalations, retries := f.store.CommitEscalations(), f.store.CommitRetries()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runSQLiteTaskToCompletion(t, f.rt, first)
	}()
	runSQLiteTaskToCompletion(t, f.rt, second)
	<-done
	for _, tk := range []*Task{first, second} {
		if got := tk.Result.Val.String(); tk.Result.Flow != types.FlowReturn || got != "{{0}}" {
			t.Fatalf("task %d result = %+v (%s), want {{0}}", tk.ID, tk.Result, got)
		}
	}
	if got := f.store.CommitRetries() - retries; got != 0 {
		t.Fatalf("commit retries = %d, want 0", got)
	}
	if got := f.store.CommitEscalations() - escalations; got != 0 {
		t.Fatalf("exclusive gate acquisitions = %d, want 0", got)
	}
}
