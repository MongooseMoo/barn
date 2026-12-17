package builtins

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
	sqlite3 "modernc.org/sqlite/lib"
)

// SQLite, not the statement text, decides which inline statements may skip the
// irreversible-effect boundary. The Mongoose say path's cache-version probe
// (#6128:lookup_cache_version) must be shareable; anything that writes, or that
// changes connection state a retried attempt would change again, must not.
func TestSQLiteStatementShareable(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(context.Background(), "CREATE TABLE t(x INTEGER)"); err != nil {
		t.Fatal(err)
	}
	handle := sqliteTestNativeHandle(t, db, conn)
	store := dbstore.NewStore()
	tryQuery := func(sql string) bool {
		_, ran, _ := sqliteExecOrQuery(handle, sql, types.Value{}, false, metrics.Identity{}, store, true, nil)
		return ran
	}
	cacheSize := func() int {
		t.Helper()
		var n int
		if err := conn.QueryRowContext(context.Background(), "PRAGMA cache_size").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	initialCacheSize := cacheSize()
	for _, tc := range []struct {
		name, sql string
		want      bool
	}{
		{"select", "SELECT x FROM t", true},
		{"mongoose_cache_version", "SELECT total_changes(), (SELECT data_version FROM pragma_data_version), (SELECT schema_version FROM pragma_schema_version)", true},
		{"select_cte", "WITH v(x) AS (SELECT 7) SELECT x FROM v", true},
		{"two_selects", "SELECT 1; SELECT 2", true},
		{"insert", "INSERT INTO t VALUES (1)", false},
		{"with_insert", "WITH v(x) AS (SELECT 7) INSERT INTO t SELECT x FROM v", false},
		{"select_then_insert", "SELECT 1; INSERT INTO t VALUES (1)", false},
		{"pragma_write", "PRAGMA user_version = 17", false},
		{"pragma_setting", "PRAGMA cache_size = 100", false},
		{"pragma_read", "PRAGMA user_version", false},
		{"mongoose_schema_read", "PRAGMA table_info(t)", true},
		{"qualified_schema_read", "PrAgMa main.TABLE_INFO(t)", true},
		{"schema_then_setting", "PRAGMA table_info(t); PRAGMA cache_size = 100", false},
		{"begin", "BEGIN", false},
		{"commit", "COMMIT", false},
		{"savepoint", "SAVEPOINT s", false},
		{"attach", "ATTACH DATABASE ':memory:' AS other", false},
		{"detach", "DETACH DATABASE other", false},
		{"create_if_not_exists", "CREATE TABLE IF NOT EXISTS t(x INTEGER)", false},
		{"syntax_error", "SELEC 1", false},
		{"missing_table", "SELECT * FROM missing", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tryQuery(tc.sql); got != tc.want {
				t.Fatalf("optimistic query ran for %q = %v, want %v", tc.sql, got, tc.want)
			}
		})
	}
	if got := cacheSize(); got != initialCacheSize {
		t.Fatalf("a declined prepare changed cache_size from %d to %d", initialCacheSize, got)
	}
	const insert = "INSERT INTO t VALUES (41)"
	priorEpoch := store.ExternalWrites()
	if result, ran, _ := sqliteExecOrQuery(handle, insert, types.None, false, metrics.Identity{}, store, false, nil); !ran || !result.IsNormal() {
		t.Fatalf("initial write = %+v, ran: %v", result, ran)
	}
	if tryQuery(insert) || store.ExternalWrites() != priorEpoch+1 {
		t.Fatal("cached write ran speculatively or advanced the external epoch twice")
	}
	var inserted int
	if err := conn.QueryRowContext(context.Background(), "SELECT count(*) FROM t").Scan(&inserted); err != nil || inserted != 1 {
		t.Fatalf("count after speculative retry = %d (%v), want one row", inserted, err)
	}

	// Inside an open transaction a read can see rows a later ROLLBACK removes.
	if _, err := conn.ExecContext(context.Background(), "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if tryQuery("SELECT x FROM t") {
		t.Fatal("a SELECT inside an open transaction was classified shareable")
	}
	if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	store.SetConflictCensusTracking(true)
	if tryQuery(insert) || !tryQuery("SELECT x FROM t") {
		t.Fatal("speculative execution changed")
	}
	for _, sql := range []string{"UPDATE t SET x=x WHERE 0", insert, "SELECT 1; INSERT INTO t VALUES(2)", "BEGIN", "ROLLBACK"} {
		if result, ran, _ := sqliteExecOrQuery(handle, sql, types.None, false, metrics.Identity{}, store, false, nil); !ran || !result.IsNormal() {
			t.Fatalf("%s: %+v", sql, result)
		}
	}
	want := dbstore.SQLiteCounts{ReadOnly: 3, WriteCapable: 2, Mixed: 1, EpochAdvances: 5, WithRowChanges: 2}
	if got := store.ConflictCensus().Contention.SQLite; got != want {
		t.Fatalf("SQLite counts %+v want %+v", got, want)
	}
	// Idle authorizer state lets the driver run this direct test setup call.
	if _, err := conn.ExecContext(context.Background(), "ATTACH DATABASE ':memory:' AS other"); err != nil {
		t.Fatalf("ATTACH after classification: %v", err)
	}
}

func sqliteTestNativeHandle(t *testing.T, db *sql.DB, conn *sql.Conn) *sqliteHandle {
	t.Helper()
	handle := newSQLiteHandle(1, "", db, conn)
	if err := conn.Raw(func(driverConn any) error {
		tls, db, ok := sqliteDriverHandles(driverConn)
		if !ok {
			return errSQLiteDriverUnreachable
		}
		handle.rawTLS, handle.rawDB = tls, db
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeSQLiteConnection(handle) })
	return handle
}

func TestSQLitePreparedQueryRecompilesAfterSchemaChange(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "schema.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE VIEW shape AS SELECT 1 AS x"); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	handle := sqliteTestNativeHandle(t, db, conn)
	const query = "SELECT * FROM shape"
	first, shareable, _ := sqliteRunSQL(handle, query, types.None, true, true, true, nil)
	if !shareable || first.Val.String() != `{{{"x", 1}}}` {
		t.Fatalf("query before schema change = %+v, shareable: %v", first, shareable)
	}
	stmt := sqlite3.Xsqlite3_next_stmt(handle.rawTLS, handle.rawDB, 0)
	if stmt == 0 {
		t.Fatal("query did not retain a native statement")
	}
	if _, err := db.ExecContext(ctx, "DROP VIEW shape; CREATE VIEW shape AS SELECT 2 AS x, 3 AS y"); err != nil {
		t.Fatal(err)
	}
	updated, shareable, _ := sqliteRunSQL(handle, query, types.None, true, true, true, nil)
	if !shareable || updated.Val.String() != `{{{"x", 2}, {"y", 3}}}` {
		t.Fatalf("query after schema change = %+v, shareable: %v", updated, shareable)
	}
	if current := sqlite3.Xsqlite3_next_stmt(handle.rawTLS, handle.rawDB, 0); current != stmt {
		t.Fatal("SQLite did not reuse the original native statement")
	}
	if sqlite3.Xsqlite3_stmt_status(handle.rawTLS, stmt, sqlite3.SQLITE_STMTSTATUS_REPREPARE, 0) == 0 {
		t.Fatal("cached statement did not recompile in SQLite")
	}
}
