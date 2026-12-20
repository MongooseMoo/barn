package format

import (
	"bufio"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

const savedFrameProgram = "language version 4\nreturn suspend();\n.\n0 variables\n0 rt_stack slots in use\n0\n-111\n"
const savedFrameDescriptor = "2 -7 -8 3 -9 3 9 -10 8\nNo\nMore\nParse\nInfos\nrun\nrun\n6\n10 0\n"

func TestReadHistoricalSuspendedTaskDatabase(t *testing.T) {
	for _, version := range []int{4, 5, 17} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			prefix, suffix := "0\n0\n0\n0\n0 clocks\n0 queued tasks\n", ""
			firstVM := "0 -1 0\n" + savedFrameProgram + savedFrameDescriptor
			secondVM := "0 -1 0 61\n" + savedFrameProgram + savedFrameDescriptor
			receiver := types.NewObj(2)
			verbLoc := types.ObjID(9)
			threadMode := true
			local := types.NewEmptyMap()
			if version == 17 {
				prefix = "0\n0 values pending finalization\n0 clocks\n0 queued tasks\n"
				suffix = "0 interrupted tasks\n0 active connections\n0\n0\n0\n"
				frame := savedFrameProgram + "1\n22\n1\n99\n0\n" + savedFrameDescriptor
				firstVM = "10\n0\n0 -1 0\n" + frame
				secondVM = "2\nlocal value\n0 -1 0 61\n" + frame
				verbLoc, threadMode = 99, false
				// The numbered receiver remains in the numeric descriptor.
				receiver, local = types.NewObj(22), types.NewStr("local value")
			}
			input := fmt.Sprintf("** LambdaMOO Database, Format Version %d **\n%s2 suspended tasks\n-1 41\n%s100 42 2\nwake value\n%s%s", version, prefix, firstVM, secondVM, suffix)
			database, err := parseDatabaseWithWaifIdentities(bufio.NewReader(strings.NewReader(input)), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(database.SuspendedTasks) != 2 {
				t.Fatalf("loaded %d tasks, want 2", len(database.SuspendedTasks))
			}
			first, second := database.SuspendedTasks[0].Snapshot, database.SuspendedTasks[1].Snapshot
			if first.ID != 41 || !first.StartTime.Equal(task.IndefiniteSuspendStartTime) || !first.WakeValue.Equal(types.NewInt(0)) || first.VM.MaxStackDepth != 50 {
				t.Errorf("legacy task time, wake value, or stack depth: id=%d time=%v wake=%v depth=%d", first.ID, first.StartTime, first.WakeValue, first.VM.MaxStackDepth)
			}
			if second.ID != 42 || !second.StartTime.Equal(time.Unix(100, 0)) || !second.WakeValue.Equal(types.NewStr("wake value")) || !second.TaskLocal.Equal(local) || second.VM.MaxStackDepth != 61 {
				t.Errorf("explicit task fields: id=%d time=%v wake=%v local=%v depth=%d", second.ID, second.StartTime, second.WakeValue, second.TaskLocal, second.VM.MaxStackDepth)
			}
			frame := first.VM.Frames[0]
			if !first.TaskLocal.Equal(types.NewEmptyMap()) || frame.Native.LanguageVersion != 4 || !frame.ThisValue.Equal(receiver) || frame.VerbLoc != verbLoc || frame.ThreadMode != threadMode || frame.Native.ErrorPC != frame.IP {
				t.Errorf("frame or task local: this=%v verb location=%d thread mode=%t language=%d PC=%d error PC=%d local=%v", frame.ThisValue, frame.VerbLoc, frame.ThreadMode, frame.Native.LanguageVersion, frame.IP, frame.Native.ErrorPC, first.TaskLocal)
			}
		})
	}
}

func TestReadInterruptedTaskWithoutSavedMaxStackDepth(t *testing.T) {
	input := "41 interrupted reading task\n10\n0\n0 -1 0\n" + savedFrameProgram + "1\n2\n1\n9\n1\n" + savedFrameDescriptor
	database := &Database{Version: 17}
	got, err := database.readInterruptedTask(bufio.NewReader(strings.NewReader(input)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Snapshot.ID != 41 || got.Snapshot.State != task.TaskSuspended || !got.Snapshot.WakeValue.Equal(types.NewErr(types.E_INTRPT)) || got.Snapshot.VM.MaxStackDepth != 50 {
		t.Errorf("interrupted task fields: id=%d state=%v wake=%v depth=%d", got.Snapshot.ID, got.Snapshot.State, got.Snapshot.WakeValue, got.Snapshot.VM.MaxStackDepth)
	}
}
