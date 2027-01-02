package engine

import (
	"errors"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// launchRaceWorld has #2:probe, which reports the version of its code and the
// name it sees. change replaces both in one commit.
func launchRaceWorld(t *testing.T) (rt *Runtime, store *dbstore.Store, seen *[]string, change func()) {
	t.Helper()
	store = dbstore.NewStore()
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	store.AddVerb(2, dbstore.NewVerb([]string{"probe"}, 2,
		dbstore.VerbRead|dbstore.VerbWrite|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
		[]string{`probe_saw("old code, " + #2.name);`}))
	seen = new([]string)
	var saw builtins.BuiltinFunc
	rt = newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("probe_saw", 1, 1, []int64{2}, &saw))
	saw = func(_ *builtins.Execution, args []types.Value) types.Result {
		*seen = append(*seen, args[0].Str())
		return types.Ok(types.NewInt(0))
	}
	change = func() {
		t.Helper()
		tx := store.BeginSnapshot(0)
		defer tx.Release()
		if ec := tx.SetVerbCode(2, "probe", []string{`probe_saw("new code, " + #2.name);`}); ec != types.E_NONE {
			t.Fatal(ec)
		}
		if ec := tx.SetObjectName(2, "new name"); ec != types.E_NONE {
			t.Fatal(ec)
		}
		if ec := tx.Commit(); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	return rt, store, seen, change
}

func wantOneRun(t *testing.T, seen []string) {
	t.Helper()
	if len(seen) != 1 || seen[0] != "new code, new name" {
		t.Fatalf("runs saw %q, want one run of the new code with the new name", seen)
	}
}

func TestCommandRunsTheVerbItsTransactionSees(t *testing.T) {
	rt, store, seen, change := launchRaceWorld(t)
	cmd := command.ParseCommand("probe")
	match := command.FindVerb(store, 2, 2, cmd)
	change()
	if err := rt.ExecuteVerbTaskSync(2, match, cmd, ""); err != nil {
		t.Fatal(err)
	}
	wantOneRun(t, *seen)
}

func TestServerHookRunsTheVerbItsTransactionSees(t *testing.T) {
	rt, _, seen, change := launchRaceWorld(t)
	if _, err := rt.runServerVerbTask(2, "probe", nil, 2, "", func(int64) { change() }, nil, true); err != nil {
		t.Fatal(err)
	}
	wantOneRun(t, *seen)
}

// A removed verb runs nothing, and the verb chosen next is still the same task
// as the do_command that declined the line.
func TestCommandWhoseVerbIsGoneRunsNothing(t *testing.T) {
	rt, store, seen, _ := launchRaceWorld(t)
	addServerVerbTestObject(t, store, 0, 0)
	store.AddVerb(0, dbstore.NewVerb([]string{"do_command"}, 2, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"return 0;"}))
	worker := rt.NewCommandWorker()
	defer worker.Close()
	var hookID, verbID int64
	if _, err := worker.RunDoCommand(0, nil, 2, "probe", func(id int64) { hookID = id }); err != nil {
		t.Fatal(err)
	}
	cmd := command.ParseCommand("probe")
	match := command.FindVerb(store, 2, 2, cmd)
	tx := store.BeginSnapshot(0)
	verb, err := tx.ResolveVerbOnObject(2, "probe")
	if err != nil {
		t.Fatal(err)
	}
	if ec := tx.DeleteResolvedVerb(verb); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx.Release()
	if err := worker.ExecuteVerbTaskSyncWithStart(2, match, cmd, "", nil); !errors.Is(err, ErrVerbGone) {
		t.Fatalf("error = %v, want ErrVerbGone", err)
	}
	if len(*seen) != 0 {
		t.Fatalf("the removed verb ran: %q", *seen)
	}
	store.AddVerb(2, dbstore.NewVerb([]string{"probe"}, 2, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, []string{`probe_saw("again");`}))
	match = command.FindVerb(store, 2, 2, cmd)
	if err := worker.ExecuteVerbTaskSyncWithStart(2, match, cmd, "", func(id int64) { verbID = id }); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 1 || verbID != hookID {
		t.Fatalf("saw %q as task %d, want one run as task %d", *seen, verbID, hookID)
	}
}

// An edit that lands while the command runs makes it lose its commit, and the
// retry runs the edited verb.
func TestCommandRetryRunsTheEditedVerb(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	flags := dbstore.VerbRead | dbstore.VerbExecute | dbstore.VerbDebug
	store.AddVerb(2, dbstore.NewVerb([]string{"probe"}, 2, flags,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, []string{`probe_saw("old"); #2.name = "from old";`}))
	var seen []string
	var saw builtins.BuiltinFunc
	rt := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("probe_saw", 1, 1, []int64{2}, &saw))
	saw = func(_ *builtins.Execution, args []types.Value) types.Result {
		seen = append(seen, args[0].Str())
		if len(seen) == 1 {
			tx := store.BeginSnapshot(0)
			defer tx.Release()
			if ec := tx.SetVerbCode(2, "probe", []string{`probe_saw("new"); #2.name = "from new";`}); ec != types.E_NONE {
				t.Error(ec)
			}
			if ec := tx.Commit(); ec != types.E_NONE {
				t.Error(ec)
			}
		}
		return types.Ok(types.NewInt(0))
	}
	cmd := command.ParseCommand("probe")
	if err := rt.ExecuteVerbTaskSync(2, command.FindVerb(store, 2, 2, cmd), cmd, ""); err != nil {
		t.Fatal(err)
	}
	name, _ := store.DirectTxn().ObjectName(2)
	if len(seen) != 2 || seen[1] != "new" || name != "from new" {
		t.Fatalf("attempts ran %q and left the name %q, want old then new", seen, name)
	}
}
