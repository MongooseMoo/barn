package builtins

import (
	"fmt"
	"os"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// file_handles() walks Toast's unordered_map file_table (src/fileio.cc:77),
// so it lists handles in that table's order, as sqlite_handles() does.
func TestFileHandlesListsToastMapOrder(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	t.Cleanup(func() { _ = ctx.Session.Close() })
	open := func(n int) {
		t.Helper()
		res := builtinFileOpen(ctx, []types.Value{types.NewStr(fmt.Sprintf("f%d", n)), types.NewStr("w-tn")})
		if !res.IsNormal() {
			t.Fatalf("file_open %d = %+v", n, res)
		}
	}
	want := func(list string) {
		t.Helper()
		if got := builtinFileHandles(ctx, nil).Val.String(); got != list {
			t.Fatalf("file_handles() = %s, want %s", got, list)
		}
	}
	open(1)
	open(2)
	want("{2, 1}")
	open(3)
	builtinFileClose(ctx, []types.Value{types.NewInt(2)})
	open(4)
	want("{4, 3, 1}")
	// A failed open takes and frees a number without leaving it in the list.
	if res := builtinFileOpen(ctx, []types.Value{types.NewStr("no/such"), types.NewStr("r-tn")}); !res.IsError() {
		t.Fatalf("file_open of a missing file = %+v", res)
	}
	want("{4, 3, 1}")
}

// file_handle_new compares the table's size_t size with the int option
// (src/fileio.cc:129), so a negative file_io_max_files never refuses.
func TestFileOpenMaxFilesOption(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		limit    int64
		refusals int
	}{{0, 3}, {2, 1}, {-1, 0}, {-2147483648, 0}} {
		ctx := newServerOptionExecution(t, "file_io_max_files", types.NewInt(tc.limit))
		t.Cleanup(func() { _ = ctx.Session.Close() })
		refusals := 0
		for i := range 3 {
			res := builtinFileOpen(ctx, []types.Value{types.NewStr(fmt.Sprintf("f%d", i)), types.NewStr("w-tn")})
			if res.IsError() {
				if code, message, _ := fileErrorParts(t, res); code != types.E_QUOTA || message != "Too many files open" {
					t.Fatalf("limit %d: file_open raised {%s, %q}", tc.limit, code, message)
				}
				refusals++
			}
		}
		if refusals != tc.refusals {
			t.Errorf("limit %d refused %d of 3 opens, want %d", tc.limit, refusals, tc.refusals)
		}
	}
}
