package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSqliteLimitUsesSignedCIntArguments(t *testing.T) {
	ctx := sqliteWizardCtx()
	defer sqliteCloseAllHandles(ctx)
	handle := sqliteMustResult(t, admitTestBuiltin("sqlite_open", ctx, []types.Value{types.NewStr(":memory:")}))
	limit := func(category types.Value, value int64) types.Result {
		return admitTestBuiltin("sqlite_limit", ctx, []types.Value{handle, category, types.NewInt(value)})
	}

	// These inputs reduce to ordinary category numbers and tiny values before
	// Toast calls sqlite3_limit. The two-column query checks the real handle.
	columns := types.NewStr("LIMIT_COLUMN")
	wrappedColumns := types.NewInt(1<<32 + 2)
	before := sqliteMustInt(t, sqliteMustResult(t, limit(columns, -1)))
	if got := sqliteMustInt(t, sqliteMustResult(t, limit(wrappedColumns, 1<<32+1))); got != before {
		t.Fatalf("wrapped limit returned %d, want original column limit %d", got, before)
	}
	if got := sqliteRunText(t, ctx, handle.Int(), "SELECT 1, 2"); got != `"too many columns in result set"` {
		t.Fatalf("query under wrapped limit returned %s", got)
	}
	if got := sqliteMustInt(t, sqliteMustResult(t, limit(columns, 1<<32-1))); got != 1 {
		t.Fatalf("wrapped negative query returned %d, want 1", got)
	}
	if got := sqliteMustInt(t, sqliteMustResult(t, limit(columns, -1))); got != 1 {
		t.Fatalf("query-only limit changed the setting to %d", got)
	}
	if got := limit(types.NewInt(1<<32-1), 1); got.Error != types.E_INVARG {
		t.Fatalf("wrapped negative category returned %+v, want E_INVARG", got)
	}
}
