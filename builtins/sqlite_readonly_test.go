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
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(context.Background(), "CREATE TABLE t(x INTEGER)"); err != nil {
		t.Fatal(err)
	}
	handle := sqliteTestNativeHandle(t, db, conn)
	store := dbstore.NewStore()
	tryQuery := func(sql string) bool {
		_, ran, _ := sqliteExecOrQuery(handle, sql, types.Value{}, false, metrics.Identity{}, store, true)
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
	// Classification leaves no authorizer behind: an ATTACH still runs.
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
	program := sqlitePreparation{tls: handle.rawTLS, db: handle.rawDB, track: true}
	if !program.open("SELECT * FROM shape") {
		t.Fatal("could not open SQL text")
	}
	defer program.close()
	stmt, rc, shareable := program.prepare(true)
	if rc != sqlite3.SQLITE_OK || !shareable || stmt == 0 {
		t.Fatalf("prepare returned rc=%v shareable=%v statement=%v", rc, shareable, stmt)
	}
	if _, err := db.ExecContext(ctx, "DROP VIEW shape; CREATE VIEW shape AS SELECT 2 AS x, 3 AS y"); err != nil {
		sqlite3.Xsqlite3_finalize(handle.rawTLS, stmt)
		t.Fatal(err)
	}
	rows, rc := sqliteQueryRows(handle.rawTLS, stmt, nil, handle.options, true)
	if got := types.NewList(rows).String(); rc != sqlite3.SQLITE_OK || got != `{{{"x", 2}, {"y", 3}}}` {
		t.Fatalf("query after schema change returned rc=%v rows=%s", rc, got)
	}
}
