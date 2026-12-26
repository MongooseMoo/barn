package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// A command verb is the same task as the do_command that declined the line.
func TestCommandVerbContinuesDoCommand(t *testing.T) {
	store := newConflictTestStore(t)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard|dbstore.FlagProgrammer)
	anon := dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}
	line := dbstore.VerbArgs{This: "any", Prep: "any", That: "any"}
	flags := dbstore.VerbRead | dbstore.VerbExecute | dbstore.VerbDebug
	store.AddVerb(0, dbstore.NewVerb([]string{"do_command"}, 2, flags, anon, []string{
		`#0.v = {task_id()};`,
		`set_task_local(["line" -> argstr, "held" -> create(#2, 1)]);`,
		`return 0;`}))
	store.AddVerb(2, dbstore.NewVerb([]string{"go"}, 2, flags, line, []string{
		`local = task_local(); id = task_id(); suspend(0);`,
		`#0.v = {@#0.v, id, task_id(), local["line"], valid(local["held"]), task_local() == local};`}))
	store.AddVerb(2, dbstore.NewVerb([]string{"alone"}, 2, flags, line, []string{
		`#0.v = {@#0.v, task_id(), task_local()};`}))
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 4)
	_, stop := driveReadyTasks(rt)
	defer stop()
	worker := rt.NewCommandWorker()
	defer worker.Close()
	hook := func(text string) {
		t.Helper()
		if result, err := worker.RunDoCommand(0, nil, 2, text, nil); err != nil || result.Flow == types.FlowException || result.Val.Truthy() {
			t.Fatal(result, err)
		}
	}
	verb := func(text string) {
		t.Helper()
		cmd := command.ParseCommand(text)
		if err := worker.ExecuteVerbTaskSyncWithStart(2, command.FindVerb(store, 2, 2, cmd), cmd, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	seen := func(length int) []types.Value {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			value, _ := store.DirectTxn().PropertyValue(0, "v")
			if got := value.Elements(); len(got) == length {
				return got
			} else if time.Now().After(deadline) {
				t.Fatalf("#0.v = %v, want %d values", value, length)
			}
		}
	}

	for range 20 {
		hook("go now")
		if out := rt.Eval(2, []string{`run_gc(); return 1;`}); !out.Result.Val.Truthy() {
			t.Fatalf("run_gc: %+v", out)
		}
		verb("go now")
		got := seen(6)
		if got[1] != got[0] || got[2] != got[0] || got[3].Str() != "go now" ||
			!got[4].Truthy() || !got[5].Truthy() {
			t.Fatalf("do_command's task, then the verb's: %v", got)
		}
	}

	// The next line is a new task, also when the last one matched no verb.
	hook("nothing")
	first := seen(1)[0]
	hook("go now")
	if next := seen(1)[0]; next == first {
		t.Fatalf("two lines ran as task %v", next)
	}
	verb("alone")
	verb("alone")
	got := seen(5)
	if got[1] != got[0] || got[3] == got[0] || got[4].Len() != 0 {
		t.Fatalf("a verb with no do_command before it continued one: %v", got)
	}
}
