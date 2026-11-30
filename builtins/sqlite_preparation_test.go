package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestSQLitePreparedBatches(t *testing.T) {
	ctx := sqliteWizardCtx()
	ctx.Store = dbstore.NewStore()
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
