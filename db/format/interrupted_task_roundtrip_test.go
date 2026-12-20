package format

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// A Toast-written interrupted task: VM header "top vector func_id max_stack"
// with Toast's func_id 0, and an activation without Barn's frame metadata,
// so it loads as a native (Toast-form) frame, as production checkpoints do.
const toastInterruptedTaskSection = "1 interrupted tasks\n" +
	"7 interrupted reading task\n" +
	"10\n0\n" + // task-local: empty map
	"0 0 0 50\n" +
	"language version 17\nreturn read();\n.\n0 variables\n0 rt_stack slots in use\n0\n-111\n" +
	"1\n0\n1\n0\n0\n" + // this #0, verb location #0, not threaded
	"0 -7 -8 0 -9 0 0 -10 0\nNo\nMore\nParse\nInfos\nrun\nrun\n6\n10 0\n"

// Toast's read_task_queue loads an interrupted task as TASK_SUSPENDED with
// start time 0 and value E_INTRPT, and write_task_queue then writes it in the
// suspended section with no ready flag. A verified dump must reload it as the
// same task, whatever form its VM frames are in.
func TestVerifiedDumpKeepsToastInterruptedTaskCategory(t *testing.T) {
	raw := taskRoundTripRaw(t)
	start := bytes.Index(raw, []byte("1 interrupted tasks\n"))
	end := bytes.Index(raw, []byte("0 active connections"))
	if start < 0 || end < start {
		t.Fatal("fixture lacks the interrupted section")
	}
	raw = append(append(append([]byte(nil), raw[:start]...), toastInterruptedTaskSection...), raw[end:]...)
	database := parseRaw(t, raw)
	loaded := database.SuspendedTasks[1].Snapshot
	if loaded.ID != 7 || loaded.VM.Frames[0].Native == nil {
		t.Fatalf("fixture task %d did not load as a Toast-form frame", loaded.ID)
	}
	if loaded.State != task.TaskSuspended || !loaded.StartTime.Equal(time.Unix(0, 0)) ||
		!loaded.WakeValue.Identical(types.NewErr(types.E_INTRPT)) || loaded.IsInterruptedForPersistence() {
		t.Fatalf("interrupted task loaded as state %v, start %v, wake %v; want Toast's suspended task at 0 with E_INTRPT",
			loaded.State, loaded.StartTime, loaded.WakeValue)
	}
	path := filepath.Join(t.TempDir(), "dump.db")
	if err := writeVerifiedDump(path, database, LoadDatabaseReadOnly); err != nil {
		t.Fatal(err)
	}
}
