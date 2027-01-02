package format

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// E_FILE, E_EXEC and E_INTRPT became keywords in versions 8, 9 and 10. An
// older verb may use them as variables, which Toast renames as it loads
// (parser.y parse_program); the verb could not compile before.
func TestOldVerbsKeepVariablesThatBecameKeywords(t *testing.T) {
	source := []string{
		`E_FILE = {"E_FILE", 1};`,
		`e_exec = 2; E_EXEC_ = 3;`,
		`this.E_FILE = this:E_INTRPT(E_INTRPT, E_TYPE);`,
		`$E_FILE = $E_EXEC(E_FILE[1..2]);`,
	}
	want := []string{
		`E_FILE_ = {"E_FILE", 1};`,
		`e_exec__ = 2; E_EXEC_ = 3;`,
		`this.("E_FILE") = this:("E_INTRPT")(E_INTRPT_, E_TYPE);`,
		`#0.("E_FILE") = #0:("E_EXEC")(E_FILE_[1..2]);`,
	}
	for version, expect := range map[int][]string{4: want, 5: want, 17: source} {
		object := store.NewObjectBuilder(1)
		object.AppendVerb(store.NewVerb([]string{"demo"}, 0, store.VerbExecute, store.VerbArgs{}, source))
		queued := &QueuedTask{Code: source}
		database := &Database{Version: version, Objects: map[types.ObjID]*store.ObjectBuilder{1: object}, QueuedTasks: []*QueuedTask{queued}}
		c := compiler.New(map[string]int{"call_function": 0})
		database.LowerUnknownBuiltinCalls(c)
		got, _ := object.VerbCodeByIndex(0)
		if !slices.Equal(got, expect) || !slices.Equal(queued.Code, expect) {
			t.Errorf("version %d: verb %q, fork %q, want %q", version, got, queued.Code, expect)
		}
		if _, errors := c.CompileMOO(got); version < 8 && len(errors) != 0 {
			t.Errorf("version %d: renamed verb does not compile: %v", version, errors)
		}
	}
}
