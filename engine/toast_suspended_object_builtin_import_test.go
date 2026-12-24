package engine

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

const (
	toastSuspendedObjectBuiltinFixture = "testdata/toast-suspended-object-builtin.db"
	toastSuspendedObjectBuiltinHash    = "1f9137836d83264523564fc0ff74060ae58c7676e434d20d42bc109d70f00152"
	toastObjectContinuationDropMessage = "dropped suspended task: Toast create/recreate/recycle continuation of an anonymous object (#981)"
)

// toastSuspendedObjectBuiltinTasks returns the fixture's object-builtin task
// ids and its unrelated suspended task id, as the producer stored them on #0.
// See testdata/toast-suspended-object-builtin.md.
func toastSuspendedObjectBuiltinTasks(t *testing.T, store *dbstore.Store) ([]int64, int64) {
	t.Helper()
	list, code := store.DirectTxn().PropertyValue(0, "oc_builtin_tasks")
	if code != types.E_NONE || list.Type() != types.TYPE_LIST {
		t.Fatalf("#0.oc_builtin_tasks=%s error=%s", list, code)
	}
	other, code := store.DirectTxn().PropertyValue(0, "oc_other_task")
	if code != types.E_NONE || other.Type() != types.TYPE_INT {
		t.Fatalf("#0.oc_other_task=%s error=%s", other, code)
	}
	var builtinTasks []int64
	for _, id := range list.Elements() {
		builtinTasks = append(builtinTasks, id.Int())
	}
	if len(builtinTasks) != 5 {
		t.Fatalf("fixture builtin task ids=%v, want five", builtinTasks)
	}
	return builtinTasks, other.Int()
}

// resumeToastSuspendedObjectBuiltins restores all six tasks and runs the five
// object-builtin ones to completion. Each hook must continue past suspend(),
// create and recreate must return an object and recycle an integer to the fork
// that called them, and both recycled objects must be gone.
func resumeToastSuspendedObjectBuiltins(t *testing.T, database *dbformat.Database, store *dbstore.Store) {
	t.Helper()
	builtinTasks, other := toastSuspendedObjectBuiltinTasks(t, store)
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	rt.Session().LoadServerOptionsFromStore(store)
	rt.Session().LoadProtectedBuiltinsFromStore(store)
	if err := rt.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		t.Fatal(err)
	}
	if rt.GetTask(other) == nil {
		t.Fatalf("unrelated suspended task %d was not restored", other)
	}
	entered := strings.Repeat(`, "hook entered"`, 5)[2:]
	want := "{" + entered
	for index, returned := range []string{
		`"create", 1`, `"recreate", 1`, `"recycle", 0`, `"call_function create", 1`, `"call_function recycle", 0`,
	} {
		restored := rt.GetTask(builtinTasks[index])
		if restored == nil {
			t.Fatalf("task %d (%s) was not restored", builtinTasks[index], returned)
		}
		if err := rt.ResumeTask(builtinTasks[index], types.NewInt(0)); err != nil {
			t.Fatal(err)
		}
		driveNativeImportedContinuation(t, rt, restored)
		want += `, "hook continued", {"builtin returned", ` + returned + `}`
		marks, code := store.DirectTxn().PropertyValue(0, "oc_marks")
		if code != types.E_NONE || marks.String() != want+"}" {
			t.Fatalf("after %s: marks=%s error=%s, want %s}", returned, marks, code, want)
		}
	}
	for object, valid := range map[types.ObjID]bool{11: true, 12: false, 13: false, 14: true, 15: true} {
		if store.DirectTxn().Valid(object) != valid {
			t.Errorf("#%d valid=%t, want %t", object, !valid, valid)
		}
	}
}

// Toast saves create's, recreate's and recycle's continuation as the object's
// number on the frame of the verb each called. Barn finishes the builtin from
// it, called directly or through call_function.
func TestToastSuspendedObjectBuiltinTasksFinish(t *testing.T) {
	database := loadNativeImportFixture(t, toastSuspendedObjectBuiltinFixture, toastSuspendedObjectBuiltinHash)
	if len(database.SuspendedTasks) != 6 {
		t.Fatalf("native suspended tasks=%d, want 6", len(database.SuspendedTasks))
	}
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	resumeToastSuspendedObjectBuiltins(t, database, store)
}

// Barn writes those tasks as Toast does: importing Toast's checkpoint and
// writing it out again gives every frame Toast's pcs, stack and builtin state,
// and the tasks finish from that file too.
func TestToastSuspendedObjectBuiltinTasksExportToastState(t *testing.T) {
	database := loadNativeImportFixture(t, toastSuspendedObjectBuiltinFixture, toastSuspendedObjectBuiltinHash)
	toast := make(map[int64]*task.VMSnapshot)
	for _, saved := range loadNativeImportFixture(t, toastSuspendedObjectBuiltinFixture, toastSuspendedObjectBuiltinHash).SuspendedTasks {
		toast[saved.Snapshot.ID] = saved.Snapshot.VM
	}
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	rt.Session().LoadServerOptionsFromStore(store)
	rt.Session().LoadProtectedBuiltinsFromStore(store)
	if err := rt.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		rt.Stop()
		t.Fatal(err)
	}
	_, suspended := rt.TaskSnapshots()
	rt.Stop()
	if len(suspended) != len(toast) {
		t.Fatalf("checkpoint holds %d tasks, want %d", len(suspended), len(toast))
	}
	for _, snapshot := range suspended {
		want := toast[snapshot.ID]
		if len(snapshot.VM.Frames) != len(want.Frames) {
			t.Fatalf("task %d has %d frames, want %d", snapshot.ID, len(snapshot.VM.Frames), len(want.Frames))
		}
		for index, frame := range snapshot.VM.Frames {
			if frame.Native == nil {
				t.Fatalf("task %d frame %d was not written in Toast's form", snapshot.ID, index)
			}
			expected := want.Frames[index]
			if frame.IP != expected.IP || frame.BuiltinPC != expected.BuiltinPC || len(frame.Stack) != len(expected.Stack) {
				t.Errorf("task %d frame %d pc/builtin pc/stack = %d/%d/%v, want Toast's %d/%d/%v", snapshot.ID, index,
					frame.IP, frame.BuiltinPC, frame.Stack, expected.IP, expected.BuiltinPC, expected.Stack)
			}
			// Under call_function Barn no longer knows recreate from create;
			// this file's call is to create.
			if !reflect.DeepEqual(frame.Native.Builtin, expected.Native.Builtin) {
				t.Errorf("task %d frame %d builtin = %+v, want Toast's %+v", snapshot.ID, index, frame.Native.Builtin, expected.Native.Builtin)
			}
		}
	}
	path := filepath.Join(t.TempDir(), "barn.db")
	if err := dbformat.WriteCheckpoint(path, store, nil, suspended, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := dbformat.LoadDatabase(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	reloadedStore, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	resumeToastSuspendedObjectBuiltins(t, reloaded, reloadedStore)
}

// Toast saves an anonymous object as its address in the process that wrote the
// file. Barn drops only the tasks that continue with one, with an ERROR record,
// and restores every other task.
func TestToastSuspendedAnonymousObjectBuiltinTasksAreDroppedAtBoot(t *testing.T) {
	database := loadNativeImportFixture(t, toastSuspendedObjectBuiltinFixture, toastSuspendedObjectBuiltinHash)
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	builtinTasks, other := toastSuspendedObjectBuiltinTasks(t, store)
	for _, saved := range database.SuspendedTasks {
		if saved.Snapshot.ID != other {
			// The verb's this, as Toast saves it for an anonymous object.
			saved.Snapshot.VM.Frames[1].ThisValue = types.NewAnon(900)
		}
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	rt.Session().LoadServerOptionsFromStore(store)
	rt.Session().LoadProtectedBuiltinsFromStore(store)
	var loadErr error
	records := captureRecords(t, func() { loadErr = rt.LoadSuspendedTasks(database.SuspendedTasks) })
	if loadErr != nil {
		t.Fatalf("LoadSuspendedTasks refused the checkpoint: %v", loadErr)
	}
	if rt.GetTask(other) == nil {
		t.Fatalf("unrelated suspended task %d was not restored", other)
	}
	for _, id := range builtinTasks {
		if rt.GetTask(id) != nil {
			t.Errorf("task %d was restored, want dropped", id)
		}
	}
	if len(records) != len(builtinTasks) {
		t.Fatalf("%d records, want %d: %v", len(records), len(builtinTasks), records)
	}
	for _, record := range records {
		if reason, _ := record["reason"].(string); record["msg"] != toastObjectContinuationDropMessage ||
			record["level"] != "ERROR" || !strings.Contains(reason, "anonymous object") {
			t.Errorf("unexpected record %#v", record)
		}
	}
}

// Only Toast's exact create/recreate/recycle state is converted. Any other
// builtin state still refuses the checkpoint.
func TestToastSuspendedObjectBuiltinWithOtherStateStillRefuses(t *testing.T) {
	database := loadNativeImportFixture(t, toastSuspendedObjectBuiltinFixture, toastSuspendedObjectBuiltinHash)
	changed := 0
	for _, saved := range database.SuspendedTasks {
		for _, frame := range saved.Snapshot.VM.Frames {
			if frame.Native == nil || frame.Native.Builtin == nil || frame.Native.Builtin.Name != "create" {
				continue
			}
			builtin := *frame.Native.Builtin
			builtin.State = strings.Replace(builtin.State, "oid = ", "oid = x", 1)
			frame.Native.Builtin = &builtin
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("fixture has no create frame")
	}
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	rt.Session().LoadServerOptionsFromStore(store)
	rt.Session().LoadProtectedBuiltinsFromStore(store)

	var loadErr error
	captureRecords(t, func() { loadErr = rt.LoadSuspendedTasks(database.SuspendedTasks) })
	if loadErr == nil || !strings.Contains(loadErr.Error(), "native builtin continuation requires conversion") {
		t.Fatalf("LoadSuspendedTasks error=%v, want the conversion refusal", loadErr)
	}
}
