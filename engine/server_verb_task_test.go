package engine

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func addServerVerbTestObject(t *testing.T, store *dbstore.Store, id types.ObjID, flags dbstore.ObjectFlags) {
	t.Helper()
	builder := dbstore.NewObjectBuilder(id)
	builder.SetOwner(2)
	builder.SetName("test")
	builder.SetFlags(flags)
	if err := store.Add(builder.Build()); err != nil {
		t.Fatalf("add object #%d: %v", id, err)
	}
}

func TestRunServerVerbTaskRunsBeforeReturning(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	if errCode := store.DirectTxn().DefineProperty(0, "started", dbstore.NewProperty(types.NewInt(0), 2, dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("define property: %v", errCode)
	}
	store.AddVerb(0, dbstore.NewVerb([]string{"server_started"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"#0.started = 1;"}))

	rt := NewRuntime(store)
	t.Cleanup(rt.Stop)
	if _, err := rt.RunServerVerbTask(0, "server_started", nil, 0); err != nil {
		t.Fatalf("run server verb task: %v", err)
	}

	value, errCode := store.DirectTxn().PropertyValue(0, "started")
	if errCode != types.E_NONE {
		t.Fatalf("read property: %v", errCode)
	}
	if value.Type() != types.TYPE_INT || value.Int() != 1 {
		t.Fatalf("started = %v, want 1 before RunServerVerbTask returns", value)
	}
}

func TestEmptyVerbsCompleteAsTasks(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	const player types.ObjID = 2
	addServerVerbTestObject(t, store, player, dbstore.FlagUser|dbstore.FlagWizard)
	for _, name := range []string{"do_command", "quiet"} {
		_, errCode := store.AddVerb(0, dbstore.NewVerb([]string{name}, player,
			dbstore.VerbRead|dbstore.VerbExecute,
			dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, nil))
		if errCode != types.E_NONE {
			t.Fatalf("add %s: %v", name, errCode)
		}
	}

	rt := NewRuntime(store)
	t.Cleanup(rt.Stop)
	t.Run("server hook", func(t *testing.T) {
		var started *Task
		result, err := rt.RunServerVerbTaskWithArgstr(0, "do_command", nil, player, "quiet", func(id int64) {
			started = rt.taskManager.GetTask(id)
		})
		if err != nil {
			t.Fatalf("run empty server hook: %v", err)
		}
		if result.Val.Type() != types.TYPE_INT || result.Val.Int() != 0 {
			t.Fatalf("empty server hook returned %v, want integer 0", result)
		}
		if started == nil || started.GetState() != task.TaskCompleted {
			t.Fatalf("empty server hook did not start and complete: %v", started)
		}
	})
	t.Run("command verb", func(t *testing.T) {
		verb, definer, err := store.DirectTxn().FindCallableVerb(0, "quiet")
		if err != nil {
			t.Fatalf("find command verb: %v", err)
		}
		match := &command.VerbMatch{Verb: verb, This: 0, VerbLoc: definer}
		var started *Task
		err = rt.ExecuteVerbTaskSyncWithStart(player, match, command.ParseCommand("quiet"), "", func(id int64) {
			started = rt.taskManager.GetTask(id)
		})
		if err != nil {
			t.Fatalf("run empty command verb: %v", err)
		}
		if started == nil || started.GetState() != task.TaskCompleted {
			t.Fatalf("empty command verb did not start and complete: %v", started)
		}
	})
}

// A hook replaced before its task begins runs the new code, and its frame
// describes that code and the verb it was selected from.
func TestServerHookFrameDescribesTheCodeItRuns(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	args := dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}
	store.AddVerb(0, dbstore.NewVerb([]string{"hook", "skipped"}, 0, dbstore.VerbRead, args, nil))
	names := []string{"hook", "selected"}
	store.AddVerb(0, dbstore.NewVerb(names, 0, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug, args, nil))
	txn := store.DirectTxn()
	if code := txn.SetVerbCode(0, "selected", []string{"return 0;"}); code != types.E_NONE {
		t.Fatalf("install original hook: %v", code)
	}
	selected, _, err := txn.FindCallableVerb(0, "hook")
	if err != nil || selected.Install == nil {
		t.Fatalf("find selected hook installation: %v, %v", selected.Install, err)
	}

	rt := NewRuntime(store)
	t.Cleanup(rt.Stop)
	var started *Task
	_, err = rt.RunServerVerbTaskWithArgstr(0, "hook", nil, 0, "", func(id int64) {
		started = rt.taskManager.GetTask(id)
		if code := txn.SetVerbCode(0, "selected", []string{"suspend();"}); code != types.E_NONE {
			t.Errorf("replace selected hook before launch: %v", code)
		}
	})
	if err != nil || started == nil {
		t.Fatalf("launch selected hook: %v", err)
	}
	machine := started.VM()
	if machine == nil || !machine.IsYielded() {
		t.Fatal("the replacement hook must suspend")
	}
	frame := machine.CurrentFrame()
	if frame == nil || !frame.VerbDebug || !slices.Equal(frame.StoredVerbNames, names) || frame.CodeInstall == selected.Install || !selected.Install.Replaced() || frame.CodeInstall.Replaced() {
		t.Fatalf("suspended frame does not describe the code it runs: %+v", frame)
	}
}

func TestCreateLoginHookTaskUsesServerOriginCaller(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	if errCode := store.DirectTxn().DefineProperty(0, "login_frame", dbstore.NewProperty(types.NewList(nil), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("define login_frame: %v", errCode)
	}
	store.AddVerb(0, dbstore.NewVerb([]string{"do_login_command"}, 0,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{`#0.login_frame = {this, player, caller, args, argstr, length(args), function_info("abs")[1]};`, "return 0;"}))

	rt := NewRuntime(store)
	t.Cleanup(rt.Stop)
	connectionPlayer := types.ObjID(-7)
	id, err := rt.CreateLoginHookTask(0, "do_login_command", nil, connectionPlayer, "", nil, nil)
	if err != nil {
		t.Fatalf("CreateLoginHookTask: %v", err)
	}
	started := rt.taskManager.GetTask(id)
	if started == nil || !started.Context.ThisValue.IsNone() {
		t.Fatal("numbered login hook must have no alternate receiver in its builtin context")
	}

	got, errCode := store.DirectTxn().PropertyValue(0, "login_frame")
	if errCode != types.E_NONE {
		t.Fatalf("read login_frame: %v", errCode)
	}
	want := types.NewList([]types.Value{
		types.NewObj(0),
		types.NewObj(connectionPlayer),
		types.NewObj(types.ObjNothing),
		types.NewList(nil),
		types.NewStr(""),
		types.NewInt(0),
		types.NewStr("abs"),
	})
	if !got.Equal(want) {
		t.Fatalf("login frame = %s, want %s", got.String(), want.String())
	}
}

// A visitor waits for the rest of a login hook that suspended, as Mongoose's web
// server does for every page. Charged to the hook's programmer, a page waited
// behind the world's own tasks of that programmer.
func TestSuspendedLoginHookTakesTurnsAsItsConnection(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	store.AddVerb(0, dbstore.NewVerb([]string{"do_login_command"}, 0,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"fork (1000) return 1; endfork suspend(1000);"}))
	rt := NewRuntime(store)
	t.Cleanup(rt.Stop)
	const connection = types.ObjID(-7)
	id, err := rt.CreateLoginHookTask(0, "do_login_command", nil, connection, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := inputAdmissionKey(connection)
	want.Class, want.Command = admission.Background, true
	forks := 0
	for _, job := range rt.taskManager.Snapshot() {
		key := backgroundAdmissionKey(job)
		if job.ID == id && key != want {
			t.Errorf("suspended login hook goes on as %+v, want %+v", key, want)
		}
		if job.IsForked {
			forks++
			// The hook goes on only after its fork's first slice, as a command does.
			if want := (admission.Key{Class: admission.Background, Command: true}); key != want {
				t.Errorf("fork of a waiting login hook takes turns as %+v, want %+v", key, want)
			}
		}
	}
	if forks != 1 || rt.GetTask(id).GetState() != task.TaskSuspended {
		t.Fatalf("%d forks, hook %v", forks, rt.GetTask(id).GetState())
	}
}

// All visitors share one key. When only one of them could ask for a permit at a
// time, as one player's commands do, every page waited for each page before it.
func TestLoginHooksAskForPermitsTogether(t *testing.T) {
	s := &scheduler{parked: map[admission.Key]int{}}
	visitors := backgroundAdmissionKey(&Task{State: task.State{LoginHook: true, Owner: -7}})
	player := backgroundAdmissionKey(&Task{State: task.State{FromCommand: true, Owner: 5}})
	s.parked[visitors], s.parked[player] = 1, 1
	if s.enoughWaitingLocked(visitors) {
		t.Error("a second visitor may not ask while one waits")
	}
	if !s.enoughWaitingLocked(player) {
		t.Error("a second command of one player may ask while one waits")
	}
	s.parked[visitors] = backgroundWaiters
	if !s.enoughWaitingLocked(visitors) {
		t.Error("visitors may ask without limit")
	}
}

func TestCreateLoginHookTaskSettlesBeforeReturning(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	store.AddVerb(0, dbstore.NewVerb([]string{"do_login_command"}, 0,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"return 0;"}))
	rt := NewRuntime(store)
	t.Cleanup(rt.Stop)

	const connectionPlayer = types.ObjID(-7)
	flushes := 0
	rt.SetTaskOutputFlusher(func(player types.ObjID, _ string) {
		flushes++
		if player != connectionPlayer {
			t.Errorf("flushed output for %v, want %v", player, connectionPlayer)
		}
	})
	var loginTask *Task
	onStart := func(id int64) {
		loginTask = rt.GetTask(id)
		if loginTask == nil {
			t.Fatal("login task is not registered at start")
		}
		loginTask.Done = make(chan struct{})
	}
	if _, err := rt.CreateLoginHookTask(0, "do_login_command", nil, connectionPlayer, "", onStart, nil); err != nil {
		t.Fatalf("CreateLoginHookTask: %v", err)
	}
	if flushes != 1 {
		t.Errorf("flushed output %d times, want once", flushes)
	}
	select {
	case <-loginTask.Done:
	default:
		t.Error("terminal login task left Done open")
	}
}
