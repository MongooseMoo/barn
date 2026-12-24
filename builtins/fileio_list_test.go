package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's file_list raises file_raise_errno(pathspec) when opendir fails
// (src/fileio.cc:1275-1276); a missing directory, files/ included, is ENOENT.
func TestFileListOfMissingSandboxDirectoryRaisesENOENT(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)

	result := builtinFileList(ctx, []types.Value{types.NewStr("."), types.NewFloat(1.5)})
	code, message, value := fileErrorParts(t, result)
	if code != types.E_FILE || message != "No such file or directory" || value.String() != `"."` {
		t.Fatalf("file_list on missing sandbox raised {%s, %q, %s}, want {E_FILE, \"No such file or directory\", \".\"}", code, message, value)
	}
}
