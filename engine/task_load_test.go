package engine

import (
	"path/filepath"
	"testing"
	"time"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestLoadQueuedTaskWithEmptyBody(t *testing.T) {
	rt := NewRuntime(protectedRedirectStore(t))
	defer rt.Stop()
	rt.LoadQueuedTasks([]*dbformat.QueuedTask{{
		ID: 9001, StartTime: time.Now().Add(time.Hour).Unix(),
		Player: 2, Programmer: 2, This: 0, ThisValue: types.NewObj(0), VerbLoc: 0, Verb: "empty-fork",
	}})
	queued := rt.GetTask(9001)
	if queued == nil || queued.GetState() != task.TaskQueued {
		t.Fatal("valid queued fork with an empty body was dropped")
	}
	if queued.Program == nil || queued.VM() == nil || queued.VM().CurrentFrame() == nil {
		t.Fatal("restored empty fork has no executable VM frame")
	}
}

func TestLoadQueuedTaskRetainsTypedAnonymousReceiver(t *testing.T) {
	store := protectedRedirectStore(t)
	receiver, definition := dbstore.LoadedAnonymousIdentity(5), dbstore.LoadedAnonymousIdentity(6)
	for _, id := range []types.ObjID{receiver, definition} {
		object := dbstore.NewObjectBuilder(id)
		object.SetAnonymous(true)
		object.SetLocation(types.ObjNothing)
		if err := store.AddAnonymous(object.Build()); err != nil {
			t.Fatal(err)
		}
	}
	rt := NewRuntime(store)
	defer rt.Stop()
	rt.LoadQueuedTasks([]*dbformat.QueuedTask{{
		ID: 9003, StartTime: time.Now().Add(time.Hour).Unix(),
		Player: 2, Programmer: 2, This: receiver, ThisValue: types.NewAnon(receiver), VerbLoc: definition, Verb: "anonymous-fork",
		Code: []string{"return 1;"}, FirstLine: 1,
	}})
	queued := rt.GetTask(9003)
	if queued == nil || queued.VM() == nil || queued.VM().CurrentFrame() == nil {
		t.Fatal("anonymous fork was not restored as an executable task")
	}
	want := types.NewAnon(receiver)
	frame := queued.VM().CurrentFrame()
	if !frame.ThisValue.Identical(want) || frame.VerbLoc != definition || !queued.Context.ThisValue.Identical(want) {
		t.Fatalf("VM/context activation = %v, %v, %v", frame.ThisValue, frame.VerbLoc, queued.Context.ThisValue)
	}
	var invocation lagInvocation
	invocation.capture(frame, queued.Programmer)
	if invocation.receiver != types.ObjNothing || !invocation.this.Identical(want) {
		t.Fatalf("restored fork record receiver = #%d, this = %v", invocation.receiver, invocation.this)
	}
	stack := queued.GetCallStack()
	if len(stack) != 1 || !stack[0].ThisValue.Identical(want) || stack[0].VerbLoc != definition {
		t.Fatalf("task call stack = %+v, want the anonymous activation", stack)
	}
}

// Issue #1914: a queued fork whose `this` is a WAIF keeps it through a
// checkpoint, as Toast's read_activ_as_pi keeps the typed _this Var
// (execute.cc). The reader used to keep only object references and fall back
// to the legacy receiver number.
func TestCheckpointedQueuedForkKeepsWaifReceiver(t *testing.T) {
	store := protectedRedirectStore(t)
	receiver := types.NewWaif(1, 2)
	queued := task.Snapshot{
		ID: 9004, State: task.TaskQueued, StartTime: time.Now().Add(time.Hour), Owner: 2,
		Programmer: 2, This: 1, VerbLoc: 1, VerbName: "waif-fork", ReadingPlayer: types.ObjNothing,
		CallStack: []types.ActivationFrame{{
			This: 1, ThisValue: receiver, Player: 2, Programmer: 2, VerbLoc: 1, Verb: "waif-fork",
		}},
		Fork: &task.ForkSnapshot{
			Variables:     map[string]types.Value{"this": receiver},
			VariableNames: []string{"this"},
			SourceLines:   []string{"return this;"},
			FirstLine:     1,
		},
	}
	path := filepath.Join(t.TempDir(), "checkpoint.db")
	if err := dbformat.WriteCheckpoint(path, store, []task.Snapshot{queued}, nil, nil); err != nil {
		t.Fatal(err)
	}
	database, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if len(database.QueuedTasks) != 1 {
		t.Fatalf("queued tasks = %d, want 1", len(database.QueuedTasks))
	}
	loaded, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime(loaded)
	defer rt.Stop()
	rt.LoadQueuedTasks(database.QueuedTasks)
	restored := rt.GetTask(9004)
	if restored == nil || restored.VM() == nil || restored.VM().CurrentFrame() == nil {
		t.Fatal("WAIF fork was not restored as an executable task")
	}
	isReceiver := func(value types.Value) bool {
		return value.Type() == types.TYPE_WAIF && value.Class() == 1
	}
	frame := restored.VM().CurrentFrame()
	if !isReceiver(frame.ThisValue) || !isReceiver(restored.Context.ThisValue) || frame.This != 1 {
		t.Fatalf("VM/context activation = #%d %v, %v", frame.This, frame.ThisValue, restored.Context.ThisValue)
	}
	if restored.ForkInfo == nil || !isReceiver(restored.ForkInfo.ThisValue) {
		t.Fatalf("fork info this = %+v", restored.ForkInfo)
	}
	stack := restored.GetCallStack()
	if len(stack) != 1 || !isReceiver(stack[0].ThisValue) || stack[0].This != 1 {
		t.Fatalf("task call stack = %+v, want the WAIF activation", stack)
	}
}

// A suspended task that cannot be restored is dropped, so its warning must name
// the verb it was running; the task id alone is gone with the task.
func TestRestoreSuspendedTaskFailureNamesTheVerb(t *testing.T) {
	s := NewRuntime(dbstore.NewStore())
	t.Cleanup(s.Stop)
	saved := &dbformat.SuspendedTask{Snapshot: task.Snapshot{
		ID: 99, VerbName: "heartbeat", VerbLoc: 5, This: 6, Programmer: 7,
		VM: &task.VMSnapshot{},
	}}

	records := captureRecords(t, func() { s.LoadSuspendedTasks([]*dbformat.SuspendedTask{saved}) })

	if len(records) != 1 || records[0]["msg"] != "failed to restore suspended task" {
		t.Fatalf("want one restore warning, got %#v", records)
	}
	rec := records[0]
	if rec["task_id"] != float64(99) || rec["verb"] != "heartbeat" || rec["verbloc"] != float64(5) ||
		rec["this"] != float64(6) || rec["programmer"] != float64(7) {
		t.Errorf("warning does not identify the task: %#v", rec)
	}
}

// Issue #909: a queued fork's header names the line, in the verb it was
// forked from, of its saved body's first line, and Toast numbers the loaded
// program from it (tasks.cc read_task_queue: program->first_lineno).
func TestLoadQueuedTaskNumbersBodyFromItsFirstLine(t *testing.T) {
	rt := NewRuntime(protectedRedirectStore(t))
	defer rt.Stop()
	rt.LoadQueuedTasks([]*dbformat.QueuedTask{{
		ID: 9002, StartTime: time.Now().Add(time.Hour).Unix(),
		Player: 2, Programmer: 2, This: 0, ThisValue: types.NewObj(0), VerbLoc: 0, Verb: "numbered-fork",
		Code: []string{"x = 1;", "return 1 + \"a\";"}, FirstLine: 12,
	}})
	queued := rt.GetTask(9002)
	if queued == nil || queued.Program == nil {
		t.Fatal("queued fork was not restored")
	}
	program := queued.Program
	if got := program.LineForIP(0); got != 12 {
		t.Errorf("first statement is line %d, want 12", got)
	}
	if got := program.LineForIP(len(program.Code) - 1); got != 13 {
		t.Errorf("second statement is line %d, want 13", got)
	}
	if stack := queued.GetCallStack(); len(stack) != 1 || stack[0].LineNumber != 12 {
		t.Errorf("root activation = %+v, want one frame at line 12", stack)
	}
}
