package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSQLiteAttachmentConfinement(t *testing.T) {
	t.Chdir(t.TempDir())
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
	if got := query("ATTACH ' ' AS invalid_query"); !strings.Contains(got, want) {
		t.Fatalf("invalid literal path = %s, want %q", got, want)
	}
	if got := execute("ATTACH ? AS invalid_execute", types.NewStr(" ")); !strings.Contains(got, want) {
		t.Fatalf("invalid bound path = %s, want %q", got, want)
	}
}
