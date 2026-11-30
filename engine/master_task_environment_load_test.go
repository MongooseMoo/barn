package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// A checkpoint Barn wrote before its task environments carried every
// built-in variable still loads and resumes. In that format a queued fork's
// saved environment holds only its program's names and the command variables
// (bfork's has no this, player or args at all), and a suspended frame holds
// the program it ran, which must still compile to the same fingerprint.
//
// testdata/barn-master-task-environments.db was written by origin/master
// 8b58114a through dbformat.WriteCheckpoint from #0..#3 and this setup, run
// as wizard #3:
//
//	c = create(#-1); add_property(c, "out", {}, ...); add_property(#0, "tvb", c, ...);
//	c:sleep = {"suspend(3600);", "this.out = {@this.out, {\"sleep\", this, player, caller, verb, args}};"}
//	c:pfork = {"fork (3600)", "  this.out = {@this.out, {\"fork\", this, player, caller, verb, args}};", "endfork"}
//	c:bfork = {"fork (3600)", "  #0.tvb.out = {@#0.tvb.out, \"bare fork\"};", "endfork"}
//	c:pfork("a", 2); c:bfork("c"); fork (0) c:sleep("b"); endfork
//
// It holds two queued forks and one task suspended in c:sleep.
func TestMasterCheckpointTaskEnvironmentsLoadAndResume(t *testing.T) {
	database := loadNativeImportFixture(t, "testdata/barn-master-task-environments.db", "32657820ad3f0de9c0ae5b6de00df698d906b7c8b0e3dd94487b2f533e739087")
	if len(database.QueuedTasks) != 2 || len(database.SuspendedTasks) != 1 {
		t.Fatalf("fixture holds %d queued and %d suspended tasks, want 2 and 1", len(database.QueuedTasks), len(database.SuspendedTasks))
	}
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	due := time.Now().Add(-time.Second)
	for _, queued := range database.QueuedTasks {
		queued.StartTime = due.Unix()
	}
	database.SuspendedTasks[0].Snapshot.StartTime = due
	rt.LoadQueuedTasks(database.QueuedTasks)
	if err := rt.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		t.Fatalf("load suspended task: %v", err)
	}
	for _, queued := range database.QueuedTasks {
		if rt.GetTask(queued.ID) == nil {
			t.Fatalf("queued fork %d was not restored", queued.ID)
		}
	}
	if rt.GetTask(database.SuspendedTasks[0].Snapshot.ID) == nil {
		t.Fatal("suspended task was not restored (a program fingerprint mismatch drops it)")
	}

	holder, code := store.DirectTxn().PropertyValue(0, "tvb")
	if code != types.E_NONE {
		t.Fatalf("#0.tvb: %s", code)
	}
	var out types.Value
	deadline := time.Now().Add(5 * time.Second)
	for {
		rt.ProcessReadyTasks()
		out, code = store.DirectTxn().PropertyValue(holder.Obj(), "out")
		if code != types.E_NONE {
			t.Fatalf("out: %s", code)
		}
		if out.Len() == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("resumed tasks recorded %s, want three entries", out)
		}
		time.Sleep(time.Millisecond)
	}
	want := map[string]types.Value{
		"fork": types.NewList([]types.Value{types.NewStr("fork"), holder, types.NewObj(3), types.NewObj(types.ObjNothing), types.NewStr("pfork"),
			types.NewList([]types.Value{types.NewStr("a"), types.NewInt(2)})}),
		"sleep": types.NewList([]types.Value{types.NewStr("sleep"), holder, types.NewObj(3), types.NewObj(types.ObjNothing), types.NewStr("sleep"),
			types.NewList([]types.Value{types.NewStr("b")})}),
		"bare fork": types.NewStr("bare fork"),
	}
	for _, entry := range out.Elements() {
		var key string
		switch entry.Type() {
		case types.TYPE_LIST:
			key = entry.Elements()[0].Str()
		case types.TYPE_STR:
			key = entry.Str()
		}
		expected, ok := want[key]
		if !ok || !entry.Equal(expected) {
			t.Fatalf("resumed entry %s, want %v", entry, want)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatalf("missing resumed entries %v in %s", want, out)
	}
}
