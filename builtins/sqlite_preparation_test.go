package builtins

import (
	"fmt"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestSQLiteRetainsAndRebindsSingleStatements(t *testing.T) {
	ctx := sqliteWizardCtx()
	ctx.Store = dbstore.NewStore()
	ctx.StoreTxn = ctx.Store.DirectTxn()
	setProgrammerWizard(ctx.Context, true)
	id := sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")}))
	t.Cleanup(func() { builtinSqliteClose(ctx, []types.Value{id}) })
	handle, code := getSQLiteHandle(ctx, id)
	if code != types.E_NONE {
		t.Fatalf("get handle: %v", code)
	}
	query := func(sql string) string {
		t.Helper()
		return sqliteMustResult(t, builtinSqliteQuery(ctx, []types.Value{id, types.NewStr(sql)})).String()
	}
	const text = "SELECT ?, ?"
	for _, test := range []struct {
		params []types.Value
		want   string
	}{
		{[]types.Value{types.NewInt(7), types.NewStr("first")}, `{{7, "first"}}`},
		{[]types.Value{types.NewObj(3)}, `{{#3, "NULL"}}`},
		{[]types.Value{types.NewBool(true), types.NewInt(2147483648)}, `{{"NULL", -2147483648}}`},
	} {
		result := builtinSqliteExecute(ctx, []types.Value{id, types.NewStr(text), types.NewList(test.params)})
		if got := sqliteMustResult(t, result).String(); got != test.want {
			t.Fatalf("sqlite_execute(%v) = %s, want %s", test.params, got, test.want)
		}
	}
	if got := query(text); got != `{{"NULL", "NULL"}}` {
		t.Fatalf("query after execute = %s, want two NULLs", got)
	}
	stmt := sqlite3.Xsqlite3_next_stmt(handle.rawTLS, handle.rawDB, 0)
	if stmt == 0 || sqlite3.Xsqlite3_next_stmt(handle.rawTLS, handle.rawDB, stmt) != 0 {
		t.Fatal("expected exactly one retained native program for the shared SQL text")
	}
	for i := range 40 {
		query(fmt.Sprintf("SELECT %d", i))
	}
	retained := 0
	for stmt := sqlite3.Xsqlite3_next_stmt(handle.rawTLS, handle.rawDB, 0); stmt != 0; stmt = sqlite3.Xsqlite3_next_stmt(handle.rawTLS, handle.rawDB, stmt) {
		retained++
	}
	if retained < 2 || retained >= 40 {
		t.Fatalf("retained %d of 41 SQL statements, want a bounded cache", retained)
	}
	const limitSQL = "SELECT 'below the default sql length limit'"
	if got := query(limitSQL); got != `{{"below the default sql length limit"}}` {
		t.Fatalf("query before limit change returned %s", got)
	}
	sqliteMustResult(t, builtinSqliteLimit(ctx, []types.Value{id, types.NewInt(1), types.NewInt(12)}))
	if got := query(limitSQL); got != `"string or blob too big"` {
		t.Fatalf("query after limit change returned %s", got)
	}
}

func BenchmarkSQLiteTextConversion(b *testing.B) {
	for _, text := range []string{"ambient/room/cafe-crowd.ogg", "\t-123456", "  INF", "a\nsecond line"} {
		b.Run(text, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				sqliteStringToMOO(text, true, true)
			}
		})
	}
}

func TestSQLitePreparedBatches(t *testing.T) {
	ctx := sqliteWizardCtx()
	ctx.Store = dbstore.NewStore()
	ctx.StoreTxn = ctx.Store.DirectTxn()
	setProgrammerWizard(ctx.Context, true)
	handle := sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")}))
	t.Cleanup(func() { builtinSqliteClose(ctx, []types.Value{handle}) })
	query := func(sql string, headers bool) types.Value {
		t.Helper()
		return sqliteMustResult(t, builtinSqliteQuery(ctx, []types.Value{handle, types.NewStr(sql), types.NewBool(headers)}))
	}
	for _, tc := range []struct{ sql, want string }{
		{"CREATE TABLE t(x); INSERT INTO t VALUES (7); SELECT x FROM t; -- tail", "{{7}}"},
		{"; SELECT x AS first FROM t; SELECT NULL AS second;", "{{7}, {\"NULL\"}}"},
		{"", "{}"},
		{"-- only a comment", "{}"},
	} {
		if got := query(tc.sql, false).String(); got != tc.want {
			t.Errorf("query %q = %s, want %s", tc.sql, got, tc.want)
		}
	}
	if got := query("SELECT x AS first FROM t; SELECT 8 AS second;", true).String(); got != `{{{"first", 7}}, {{"second", 8}}}` {
		t.Errorf("query with headers = %s", got)
	}
	if got := query("SELECT 1; SELECT abs(-9223372036854775808); INSERT INTO t VALUES (8)", false); got.Type() != types.TYPE_STR || got.Str() != "integer overflow" {
		t.Errorf("query error = %v, want integer overflow", got)
	}
	params := types.NewSingletonList(types.NewInt(9))
	result := builtinSqliteExecute(ctx, []types.Value{handle, types.NewStr("SELECT ?; INSERT INTO t VALUES (10)"), params})
	if got := sqliteMustResult(t, result).String(); got != "{{9}}" {
		t.Errorf("sqlite_execute result = %s, want {{9}}", got)
	}
	if got := query("SELECT x FROM t", false).String(); got != "{{7}}" {
		t.Errorf("rows after failed query and sqlite_execute = %s, want {{7}}", got)
	}
}

func BenchmarkSQLitePreparation(b *testing.B) {
	ctx := sqliteWizardCtx()
	ctx.Store = dbstore.NewStore()
	ctx.StoreTxn = ctx.Store.DirectTxn()
	setProgrammerWizard(ctx.Context, true)
	opened := builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})
	if opened.IsError() || opened.Val.Type() != types.TYPE_INT {
		b.Fatalf("sqlite_open: %+v", opened)
	}
	handle := opened.Val
	b.Cleanup(func() { builtinSqliteClose(ctx, []types.Value{handle}) })
	ctx.Task = task.NewState(1, ctx.Programmer, 0, 0)
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	b.Cleanup(ctx.StoreTxn.Release)
	ctx.BeforeIrreversibleEffect = func(name string) bool {
		b.Fatalf("read-only %s crossed the irreversible boundary", name)
		return false
	}
	for _, tc := range []struct {
		name string
		call BuiltinFunc
		args []types.Value
		want string
	}{
		{"Query", builtinSqliteQuery, []types.Value{handle, types.NewStr("SELECT 7")}, "{{7}}"},
		{"SoundCatalogProbe", builtinSqliteQuery, []types.Value{handle, types.NewStr("SELECT total_changes(), (SELECT data_version FROM pragma_data_version), (SELECT schema_version FROM pragma_schema_version)")}, ""},
		{"Execute", builtinSqliteExecute, []types.Value{handle, types.NewStr("SELECT ?"), types.NewSingletonList(types.NewInt(7))}, "{{7}}"},
		{"LimitCategory", builtinSqliteLimit, []types.Value{handle, types.NewInt(0), types.NewInt(-1)}, "1000000000"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			result := tc.call(ctx, tc.args)
			if result.IsError() || (tc.want != "" && result.Val.String() != tc.want) || (tc.want == "" && result.Val.Type() != types.TYPE_LIST) {
				b.Fatalf("unexpected result: %+v", result)
			}
			b.ReportAllocs()
			for b.Loop() {
				tc.call(ctx, tc.args)
			}
		})
	}
}
