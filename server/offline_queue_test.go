package server

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast runs a line forced on an object without a connection as its command
// (tasks.cc bf_force_input, run_ready_tasks), and queue_info() reports the
// queue while it holds a line or the object owns queued tasks.
func TestForcedInputRunsForPlayerWithoutConnection(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	worker := addTestObject(t, store, 2, dbstore.FlagWizard|dbstore.FlagProgrammer)
	addVerb := func(name string, code ...string) {
		store.AddVerb(worker, dbstore.NewVerb([]string{name}, worker, dbstore.VerbRead|dbstore.VerbExecute,
			dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, code))
	}
	addVerb("work", `add_property(this, "ran", {task_id(), player}, {this, "r"});`)
	addVerb("arm", "fork (3600)", "endfork", `add_property(this, "armed", task_id(), {this, "r"});`)

	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	t.Cleanup(processor.Stop)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	configureTestBuiltinHost(rt.Session(), func(host *builtins.Host) {
		host.ConnManager = cm
		host.InputForcer = processor
	})

	info := func() types.Value {
		t.Helper()
		ctx := task.NewContext()
		ctx.Player, ctx.Programmer, ctx.Store = 0, worker, store
		result, ok := rt.Session().CallByNameWithExecution("queue_info", rt.Session().NewExecution(ctx, nil), []types.Value{types.NewObj(worker)})
		if !ok || result.IsError() {
			t.Fatalf("queue_info: ok=%v result=%+v", ok, result)
		}
		return result.Val
	}
	field := func(value types.Value, name string) int64 {
		t.Helper()
		got, ok := value.MapGet(types.NewStr(name))
		if !ok {
			t.Fatalf("queue_info has no %s: %v", name, value)
		}
		return got.Int()
	}
	property := func(name string) types.Value {
		t.Helper()
		value, code := store.DirectTxn().PropertyValue(worker, name)
		if code != types.E_NONE {
			t.Fatalf("%s: %v; the forced line did not run", name, code)
		}
		return value
	}

	if got := info(); got.Truthy() {
		t.Fatalf("queue_info before any input = %v, want 0", got)
	}
	done := make(chan struct{}, 2)
	force := func(line string) { processor.ForceInput(worker, line, false, func() { done <- struct{}{} }) }
	wait := func() {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("forced line was not processed")
		}
	}

	force("work")
	queued := info()
	if size, last := field(queued, "total_input_length"), field(queued, "last_input_task_id"); size != 4 || last != 0 {
		t.Fatalf("queue_info with a waiting line: length %d, last task %d; want 4, 0", size, last)
	}
	processor.Start()
	wait()
	if ran := property("ran"); ran.Get(2).ID() != worker {
		t.Fatalf("command ran as %v, want its player %v", ran, worker)
	}
	if got := info(); got.Truthy() {
		t.Fatalf("queue_info after the only line = %v, want 0", got)
	}

	force("arm")
	wait()
	armed := info()
	if last, want := field(armed, "last_input_task_id"), property("armed").Int(); last != want {
		t.Fatalf("last_input_task_id with a queued task = %d, want %d", last, want)
	}
	if size := field(armed, "total_input_length"); size != 0 {
		t.Fatalf("total_input_length after the line = %d, want 0", size)
	}
}

// Logging in replaces the player's queue and discards its lines (tasks.cc do_login_task).
func TestLoginDiscardsInputForcedBeforeIt(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard|dbstore.FlagProgrammer)
	store.AddVerb(player, dbstore.NewVerb([]string{"work"}, player, dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, []string{`add_property(this, "ran", 1, {this, "r"});`}))
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	t.Cleanup(processor.Stop)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)

	done := make(chan struct{})
	processor.ForceInput(player, "work", false, func() { close(done) })
	conn := cm.NewConnectionFromTransport(newRecordingTransport("client"))
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatal(err)
	}
	processor.Start()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the line was neither run nor discarded")
	}
	if _, code := store.DirectTxn().PropertyValue(player, "ran"); code != types.E_PROPNF {
		t.Fatalf("the line forced before login ran (%v)", code)
	}
}
