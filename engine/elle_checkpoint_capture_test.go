//go:build elle

package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

func TestElleCheckpointCapture(t *testing.T) {
	output := os.Getenv("BARN_ELLE_OUTPUT")
	if output == "" {
		t.Skip("checker supplies an output directory")
	}
	isolationprobe.Reset()
	store := dbstore.NewStore()
	for _, id := range []types.ObjID{0, 1} {
		builder := dbstore.NewObjectBuilder(id)
		builder.SetOwner(0)
		builder.SetLocation(types.ObjNothing)
		builder.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer)
		if err := store.Add(builder.Build()); err != nil {
			t.Fatal(err)
		}
		prop := dbstore.NewProperty(types.NewList(nil), 0, dbstore.PropRead|dbstore.PropWrite, false, true)
		if code := store.DirectTxn().DefineProperty(id, "ledger", prop); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	recorder := newElleRecorder()
	var observe builtins.BuiltinFunc = recorder.observe
	slot := testBuiltinSlot("elle_observe", 3, 3, []int64{2, 2, -1}, &observe)
	runtime := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{AdmissionLimit: 2}, 2, slot)
	defer runtime.Stop()
	initial := elleTask(t, runtime, 1, `
#0.ledger = {1}; #1.ledger = {2};
elle_observe("append", "checkpoint-left", 1); elle_observe("append", "checkpoint-right", 2);`)
	elleDrain(t, runtime, []*Task{initial})

	path := filepath.Join(t.TempDir(), "capture.db")
	checkpoint, err := dbformat.BeginCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	defer checkpoint.Close()
	if err := runtime.WithCheckpointBarrier(func() error {
		return checkpoint.Capture(store, nil, nil, nil)
	}); err != nil {
		t.Fatal(err)
	}
	isolationprobe.Note("checkpoint_capture")
	held, resume, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	hold := sync.OnceFunc(func() { close(held); <-resume })
	isolationprobe.SetPause(func(point string, _ []string) {
		if point == "checkpoint/object-captured/0" {
			hold()
		}
	})
	defer isolationprobe.SetPause(nil)
	var serializeErr error
	go func() {
		serializeErr = checkpoint.Serialize()
		close(finished)
	}()
	defer func() { release(); <-finished }()
	select {
	case <-held:
	case <-finished:
		t.Fatalf("serialization skipped the held walk: %v", serializeErr)
	case <-time.After(10 * time.Second):
		t.Fatal("checkpoint did not enter its object walk")
	}
	writer := elleTask(t, runtime, 2, `
#0.ledger = {@#0.ledger, 3}; #1.ledger = {@#1.ledger, 4};
elle_observe("append", "checkpoint-left", 3); elle_observe("append", "checkpoint-right", 4);`)
	elleDrain(t, runtime, []*Task{writer})
	isolationprobe.Note("checkpoint_writer_overlap")
	release()
	<-finished
	if serializeErr != nil {
		t.Fatal(serializeErr)
	}
	if err := checkpoint.Publish(); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Close(); err != nil {
		t.Fatal(err)
	}
	database, err := dbformat.LoadDatabaseReadOnly(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	readerRuntime := newTestRuntimeWithWorkersAndBuiltins(t, restored, config.Options{AdmissionLimit: 2}, 2, slot)
	defer readerRuntime.Stop()
	reader := elleTask(t, readerRuntime, 3, `
left = #0.ledger; right = #1.ledger;
elle_observe("r", "checkpoint-left", left); elle_observe("r", "checkpoint-right", right);
return {left, right};`)
	elleDrain(t, readerRuntime, []*Task{reader})
	want := "{{1}, {2}}"
	if isolationprobe.ActiveFault() == "checkpoint-live-reads" {
		want = "{{1}, {2, 4}}"
	}
	if reader.Result.Val.String() != want {
		t.Fatalf("checkpoint lookup = %v, want %s", reader.Result.Val, want)
	}
	isolationprobe.Note("checkpoint_reload_read")
	if err := os.MkdirAll(output, 0700); err != nil {
		t.Fatal(err)
	}
	counts, err := recorder.write(filepath.Join(output, "list-append.edn"))
	if err != nil {
		t.Fatal(err)
	}
	if counts["ok"] != 3 || counts["append/checkpoint-left"] != 2 || counts["append/checkpoint-right"] != 2 ||
		counts["r/checkpoint-left"] != 1 || counts["r/checkpoint-right"] != 1 || counts["fail"] != 0 || counts["info"] != 0 {
		t.Fatalf("incomplete committed checkpoint history: %v", counts)
	}
	manifest, err := json.MarshalIndent(map[string]any{
		"history_counts": counts, "paths": isolationprobe.Snapshot(), "fault": isolationprobe.ActiveFault(),
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(output, "manifest.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
}
