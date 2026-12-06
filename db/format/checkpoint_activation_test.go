package format

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestQueuedActivationPrefersTypedReferences(t *testing.T) {
	const legacy = "3 -7 -8 0 -9 0 4 -10 1\nNo\nMore\nParse\nInfos\nverb\nverb\n"
	for _, test := range []struct {
		name          string
		version       int
		fields        string
		this, verbLoc types.ObjID
		thisValue     types.Value
	}{
		{"typed", 17, fmt.Sprintf("%d\n11\n%d\n12\n0\n", TypeAnon, TypeAnon), store.LoadedAnonymousIdentity(11), store.LoadedAnonymousIdentity(12), types.NewAnon(store.LoadedAnonymousIdentity(11))},
		{"legacy", 10, "", 3, 4, types.NewObj(3)},
		// Toast's read_activ_as_pi keeps any typed _this (issue #1914).
		{"typed value without an object reference", 17, "0\n10\n0\n20\n0\n", 3, 4, types.NewInt(10)},
	} {
		t.Run(test.name, func(t *testing.T) {
			database := &Database{Version: test.version}
			queued := &QueuedTask{}
			reader := bufio.NewReader(strings.NewReader("0\n-111\n" + test.fields + legacy))
			if err := database.readQueuedTaskActivation(reader, queued); err != nil {
				t.Fatal(err)
			}
			if queued.This != test.this || queued.VerbLoc != test.verbLoc {
				t.Errorf("activation = (%d, %d), want (%d, %d)", queued.This, queued.VerbLoc, test.this, test.verbLoc)
			}
			if !queued.ThisValue.Identical(test.thisValue) {
				t.Errorf("activation this = %v, want %v", queued.ThisValue, test.thisValue)
			}
		})
	}
}

func TestCheckpointRetainsAnonymousActivationReferences(t *testing.T) {
	s := store.NewStore()
	if err := s.Add(store.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	this, verbLoc := store.LoadedAnonymousIdentity(11), store.LoadedAnonymousIdentity(99)
	for id, name := range map[types.ObjID]string{this: "receiver", verbLoc: "definition"} {
		builder := store.NewObjectBuilder(id)
		builder.SetName(name)
		builder.SetAnonymous(true)
		builder.SetLocation(types.ObjNothing)
		if err := s.AddAnonymous(builder.Build()); err != nil {
			t.Fatal(err)
		}
	}
	queued := task.Snapshot{
		ID: 1, State: task.TaskQueued, StartTime: time.Unix(100, 0), ReadingPlayer: types.ObjNothing,
		This: this, VerbLoc: verbLoc, VerbName: "queued",
		// A dump-reconstructed activation may carry its scalar ID as an object value.
		CallStack: []types.ActivationFrame{{This: this, ThisValue: types.NewObj(this), VerbLoc: verbLoc, Verb: "queued"}},
		Fork:      &task.ForkSnapshot{SourceLines: []string{"return 1;"}, FirstLine: 1},
	}
	suspended := task.Snapshot{
		ID: 2, State: task.TaskSuspended, StartTime: time.Unix(100, 0), ReadingPlayer: types.ObjNothing,
		This: this, VerbLoc: verbLoc, VerbName: "suspended",
		VM: &task.VMSnapshot{MaxStackDepth: 50, Frames: []task.VMFrameSnapshot{{
			Program: bytecode.Program{Source: []string{"return 1;"}},
			This:    this, ThisValue: types.None, VerbLoc: verbLoc, Verb: "suspended",
		}}},
	}
	path := filepath.Join(t.TempDir(), "checkpoint.db")
	if err := WriteCheckpoint(path, s, []task.Snapshot{queued}, []task.Snapshot{suspended}, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if count := bytes.Count(raw, []byte("\n-1 -7 -8 0 -9 0 -1 -10 1\n")); count != 2 {
		t.Fatalf("found %d anonymous activations with legacy NOTHING placeholders, want 2", count)
	}
	db, err := LoadDatabaseReadOnly(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if len(db.AnonymousObjs) != 2 {
		t.Fatalf("found %d anonymous objects, want both task-only activation objects", len(db.AnonymousObjs))
	}
	names := make(map[types.ObjID]string, len(db.AnonymousObjs))
	for _, object := range db.AnonymousObjs {
		names[object.ID()] = object.Name()
	}
	check := func(label string, this, verbLoc types.ObjID) {
		t.Helper()
		if names[this] != "receiver" || names[verbLoc] != "definition" {
			t.Errorf("%s activation = (%d, %d), objects %v", label, this, verbLoc, names)
		}
	}
	check("queued", db.QueuedTasks[0].This, db.QueuedTasks[0].VerbLoc)
	saved := db.SuspendedTasks[0].Snapshot
	check("suspended", saved.This, saved.VerbLoc)
	frame := saved.VM.Frames[0]
	check("frame", frame.This, frame.VerbLoc)
	if !frame.ThisValue.IsAnonymous() || frame.ThisValue.Obj() != frame.This {
		t.Errorf("typed anonymous receiver = %v, want identity %d", frame.ThisValue, frame.This)
	}
	first, second, err := checkpointTwice(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := compareRoundTripPersistence(first, second); err != nil {
		t.Fatal(err)
	}
}
