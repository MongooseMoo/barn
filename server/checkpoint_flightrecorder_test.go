package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/internal/flightrecorder"
)

func TestSlowCheckpointTakesOneFlightSnapshot(t *testing.T) {
	config := flightrecorder.DefaultConfig()
	config.Directory = t.TempDir()
	config.CheckpointThreshold = time.Nanosecond
	recorder, err := flightrecorder.Start(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(recorder.Stop)

	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	server := &Server{store: store, runtime: runtime, connManager: NewConnectionManager(0), dbPath: filepath.Join(t.TempDir(), "checkpoint.db")}
	for range 2 {
		if err := server.checkpoint(); err != nil {
			t.Fatal(err)
		}
	}
	recorder.Stop()
	files, err := os.ReadDir(config.Directory)
	if err != nil || len(files) != 1 || !strings.HasSuffix(files[0].Name(), "-checkpoint.trace") {
		t.Fatalf("slow checkpoint files = %v, %v", files, err)
	}
}
