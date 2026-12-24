package server

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
)

// TestCheckpointsReuseUnchangedObjects verifies that the server hands each
// checkpoint what the last one remembered, and that the file stays the same.
func TestCheckpointsReuseUnchangedObjects(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	s := &Server{
		store:       store,
		runtime:     engine.NewRuntime(store),
		input:       NewInputProcessor(store, engine.NewRuntime(store)),
		connManager: NewConnectionManager(0),
		dbPath:      filepath.Join(t.TempDir(), "world.db"),
	}
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(previous)

	var first []byte
	for i, want := range []string{"objects=0 remembered=2", "objects=2 remembered=2"} {
		log.Reset()
		if err := s.checkpoint(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(log.String(), want) {
			t.Errorf("checkpoint %d did not log %q:\n%s", i, want, log.String())
		}
		written, err := os.ReadFile(s.dbPath + ".new")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = written
		} else if !bytes.Equal(written, first) {
			t.Error("the second checkpoint of an unchanged world differs from the first")
		}
	}
}
