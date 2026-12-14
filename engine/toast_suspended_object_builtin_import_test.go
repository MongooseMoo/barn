package engine

import (
	"sort"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

const (
	toastSuspendedObjectBuiltinFixture = "testdata/toast-suspended-object-builtin.db"
	toastSuspendedObjectBuiltinHash    = "1f9137836d83264523564fc0ff74060ae58c7676e434d20d42bc109d70f00152"
	toastObjectContinuationDropMessage = "dropped suspended task: Toast create/recreate/recycle continuation (#981)"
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

// Toast boots a checkpoint holding a task suspended inside a verb that create,
// recreate or recycle called (directly or through call_function), and Barn
// cannot convert Toast's state for it (#981). Barn boots, drops only those
// tasks with an ERROR record, and restores every other task.
func TestToastSuspendedObjectBuiltinTasksAreDroppedAtBoot(t *testing.T) {
	database := loadNativeImportFixture(t, toastSuspendedObjectBuiltinFixture, toastSuspendedObjectBuiltinHash)
	if len(database.SuspendedTasks) != 6 {
		t.Fatalf("native suspended tasks=%d, want 6", len(database.SuspendedTasks))
	}
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	builtinTasks, other := toastSuspendedObjectBuiltinTasks(t, store)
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
			t.Errorf("object-builtin task %d was restored, want dropped", id)
		}
	}

	var dropped []int64
	var builtinNames []string
	for _, record := range records {
		if record["msg"] != toastObjectContinuationDropMessage {
			t.Errorf("unexpected record %#v", record)
			continue
		}
		if record["level"] != "ERROR" {
			t.Errorf("drop record level=%v, want ERROR", record["level"])
		}
		id, _ := record["task_id"].(float64)
		dropped = append(dropped, int64(id))
		name, _ := record["builtin"].(string)
		builtinNames = append(builtinNames, name)
		if _, ok := record["programmer"]; !ok {
			t.Errorf("drop record does not name the programmer: %#v", record)
		}
		if reason, _ := record["reason"].(string); !strings.Contains(reason, "#981") {
			t.Errorf("drop record reason=%q, want it to cite #981", reason)
		}
	}
	sort.Slice(dropped, func(i, j int) bool { return dropped[i] < dropped[j] })
	want := append([]int64(nil), builtinTasks...)
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if len(dropped) != len(want) {
		t.Fatalf("dropped tasks=%v, want %v", dropped, want)
	}
	for index := range want {
		if dropped[index] != want[index] {
			t.Fatalf("dropped tasks=%v, want %v", dropped, want)
		}
	}
	sort.Strings(builtinNames)
	if got := strings.Join(builtinNames, " "); got != "call_function(create) call_function(recycle) create recreate recycle" {
		t.Errorf("dropped builtins=%q", got)
	}
}

// Only Toast's exact create/recreate/recycle state is dropped. Any other
// builtin state Barn cannot convert still refuses the checkpoint.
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
