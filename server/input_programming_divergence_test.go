package server

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

// TestProgramCommandReplies pins the lines Toast's start_programming and
// end_programming (tasks.cc) send for each outcome of .program.
func TestProgramCommandReplies(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer)
	target := addTestObject(t, store, 3, 0)
	other := addTestObject(t, store, 4, 0)
	store.AddVerb(target, dbstore.NewVerb([]string{"prog*me", "second"}, 2, dbstore.VerbRead, dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, nil))
	store.AddVerb(target, dbstore.NewVerb([]string{"locked"}, 4, dbstore.VerbRead, dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, nil))
	for name, value := range map[string]types.Value{"target": types.NewObj(target), "number": types.NewInt(3)} {
		if errCode := store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(value, 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
			t.Fatalf("DefineProperty(%s) = %v", name, errCode)
		}
	}
	for _, id := range []types.ObjID{target, other} {
		if errCode := store.DirectTxn().MoveObject(id, player, 0); errCode != types.E_NONE {
			t.Fatal(errCode)
		}
	}
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	processor := NewInputProcessor(store, runtime)
	cm := NewConnectionManager(0)
	processor.SetConnectionManager(cm)
	transport := newRecordingTransport("program replies")
	conn := cm.NewConnectionFromTransport(transport)
	t.Cleanup(conn.cancel)
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatal(err)
	}

	seen := 0
	replies := func() []string {
		lines := transport.writtenLines()[seen:]
		seen += len(lines)
		return lines
	}
	start := func(args ...string) []string {
		processor.executeBeforeDoCommandIntrinsic(conn, player, types.ObjNothing, &command.ParsedCommand{Verb: ".program", Args: args})
		return replies()
	}
	const started = `Now programming test:prog*me second.  Use "." to end.`
	for _, test := range []struct {
		args []string
		want string
	}{
		{nil, "Usage:  .program object:verb"},
		{[]string{"#3:progme", "extra"}, "Usage:  .program object:verb"},
		{[]string{"#3"}, "You must specify a verb; use the format object:verb."},
		{[]string{"#3:"}, "You must specify a verb; use the format object:verb."},
		{[]string{":progme"}, `"" is not a valid object.`},
		{[]string{"#99:progme"}, `I don't see "#99" here.`},
		{[]string{"nobody:progme"}, `I don't see "nobody" here.`},
		{[]string{"test:progme"}, `I don't know which "test" you mean.`},
		{[]string{"$number:progme"}, `"$number" is not a valid object.`},
		{[]string{"$none:progme"}, `"$none" is not a valid object.`},
		{[]string{"#3:absent"}, "That object does not have that verb definition."},
		{[]string{"#3:locked"}, "Permission denied."},
	} {
		if got := start(test.args...); !slices.Equal(got, []string{test.want}) || conn.programming != nil {
			t.Errorf(".program %q replied %q, want %q", test.args, got, test.want)
		}
	}

	finish := func(source ...string) []string {
		for _, line := range append(source, ".") {
			processor.processProgrammingInput(conn, line, nil)
		}
		return replies()
	}
	for _, test := range []struct {
		source, want []string
	}{
		{nil, []string{"0 error(s).", "Verb programmed."}},
		{[]string{"return 4;"}, []string{"0 error(s).", "Verb programmed."}},
		{[]string{"break;"}, []string{"Line 1:  No enclosing loop for `break' statement", "1 error(s).", "Verb not programmed."}},
	} {
		if got := start("$target:progme"); !slices.Equal(got, []string{started}) {
			t.Fatalf("start replied %q, want %q", got, started)
		}
		if got := finish(test.source...); !slices.Equal(got, test.want) {
			t.Errorf("program %q replied %q, want %q", test.source, got, test.want)
		}
	}

	start("#3:progme")
	if err := store.DeleteVerb(target, "progme"); err != types.E_NONE {
		t.Fatal(err)
	}
	if got := finish(); !slices.Equal(got, []string{"That verb appears to have disappeared ..."}) {
		t.Errorf("deleted verb replied %q", got)
	}
	store.AddVerb(target, dbstore.NewVerb([]string{"again"}, 2, dbstore.VerbRead, dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, nil))
	start("#3:again")
	if err := store.Recycle(target); err != nil {
		t.Fatal(err)
	}
	if got := finish(); !slices.Equal(got, []string{"That object appears to have disappeared ..."}) {
		t.Errorf("recycled object replied %q", got)
	}
}
