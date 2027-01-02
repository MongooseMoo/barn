package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// Toast refuses sqlite_open once sqlite_max_handles connections are open
// (sqlite.cc next_handle, bf_sqlite_open): E_QUOTA, "Too many database
// connections open.", 0. The limit is $server_options.sqlite_max_handles read
// at call time, default SQLITE_MAX_HANDLES 20 (include/sqlite.h). The count is
// a size_t compared with the int option, so a negative option never refuses.
// Found by the nightly Toast differential (run 50583178031, F03768): a loop of
// sqlite_open(":memory:") raised E_QUOTA on Toast after 20 handles and ran to
// the tick limit on Barn.

func newSQLiteMaxHandlesExecution(t *testing.T, value types.Value) *Execution {
	t.Helper()
	return newServerOptionExecution(t, "sqlite_max_handles", value)
}

// newServerOptionExecution returns a wizard execution whose $server_options
// has the named property, unless value is None.
func newServerOptionExecution(t *testing.T, name string, value types.Value) *Execution {
	t.Helper()
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetProperty("server_options", dbstore.NewProperty(types.NewObj(1), 0, dbstore.PropRead, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatal(err)
	}
	options := dbstore.NewObjectBuilder(1)
	if !value.IsNone() {
		options.SetProperty(name, dbstore.NewProperty(value, 0, dbstore.PropRead, false, true))
	}
	if err := store.Add(options.Build()); err != nil {
		t.Fatal(err)
	}
	ctx := sqliteWizardCtx()
	ctx.Store = store
	ctx.StoreTxn = store.DirectTxn()
	setProgrammerWizard(ctx.Context, true)
	return ctx
}

func openSQLiteMemory(ctx *Execution) types.Result {
	return builtinSqliteOpen(ctx, []types.Value{types.NewStr(":memory:")})
}

func assertSQLiteQuota(t *testing.T, res types.Result) {
	t.Helper()
	want := types.NewList([]types.Value{
		types.NewErr(types.E_QUOTA),
		types.NewStr("Too many database connections open."),
		types.NewInt(0),
	})
	if res.Flow != types.FlowException || res.Error != types.E_QUOTA || !res.Val.Equal(want) {
		t.Fatalf("sqlite_open = flow %v error %v value %v, want raise %s", res.Flow, res.Error, res.Val, want.String())
	}
}

func TestSqliteOpenRefusesPastDefaultMaxHandles(t *testing.T) {
	ctx := newSQLiteMaxHandlesExecution(t, types.None)
	for i := 1; i <= 20; i++ {
		if got := sqliteMustInt(t, sqliteMustResult(t, openSQLiteMemory(ctx))); got != int64(i) {
			t.Fatalf("open %d returned handle %d", i, got)
		}
	}
	assertSQLiteQuota(t, openSQLiteMemory(ctx))
	if res := builtinSqliteClose(ctx, []types.Value{types.NewInt(20)}); !res.IsNormal() {
		t.Fatalf("sqlite_close(20) = flow %v error %v", res.Flow, res.Error)
	}
	if got := sqliteMustInt(t, sqliteMustResult(t, openSQLiteMemory(ctx))); got != 21 {
		t.Fatalf("open after a close returned handle %d, want 21", got)
	}
}

func TestSqliteOpenMaxHandlesOption(t *testing.T) {
	ctx := newSQLiteMaxHandlesExecution(t, types.NewInt(2))
	sqliteMustResult(t, openSQLiteMemory(ctx))
	sqliteMustResult(t, openSQLiteMemory(ctx))
	assertSQLiteQuota(t, openSQLiteMemory(ctx))

	unlimited := newSQLiteMaxHandlesExecution(t, types.NewInt(-1))
	for i := 0; i < 25; i++ {
		sqliteMustResult(t, openSQLiteMemory(unlimited))
	}
}
