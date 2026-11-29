package builtins

import (
	"os"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// fileErrorParts returns {code, message, value} of a raised FileIO error.
func fileErrorParts(t *testing.T, result types.Result) (types.ErrorCode, string, types.Value) {
	t.Helper()
	if !result.IsError() {
		t.Fatalf("got value %v, want an error", result.Val)
	}
	if result.Val.Type() != types.TYPE_LIST || result.Val.Len() != 3 {
		t.Fatalf("error %s carries %v, want {code, message, value}", result.Error, result.Val)
	}
	parts := result.Val.Elements()
	return result.Error, parts[1].Str(), parts[2]
}

func TestFileRmdirRefusesRegularFileAndKeepsIt(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("files", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("files/r.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	ctx.IsWizard = true

	code, message, value := fileErrorParts(t, builtinFileRmdir(ctx, []types.Value{types.NewStr("r.txt")}))
	if code != types.E_FILE || message != "Not a directory" || value.String() != `"r.txt"` {
		t.Fatalf("file_rmdir(\"r.txt\") raised {%s, %q, %s}, want {E_FILE, \"Not a directory\", \"r.txt\"}", code, message, value)
	}
	if data, err := os.ReadFile("files/r.txt"); err != nil || string(data) != "x" {
		t.Fatalf("files/r.txt after file_rmdir: %q, %v; want it kept", data, err)
	}
}
