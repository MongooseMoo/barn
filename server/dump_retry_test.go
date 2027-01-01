package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

func refuseWrite() error { return &dbformat.WriteError{Err: syscall.ENOSPC} }

// A dump that the disk has no room for at shutdown is tried again until it is
// saved, as in Toast, instead of losing the changes since the last checkpoint.
func TestTerminalDumpWaitsUntilTheFileSystemTakesIt(t *testing.T) {
	previous := dumpRetryInterval
	dumpRetryInterval = time.Millisecond
	t.Cleanup(func() { dumpRetryInterval = previous })

	for _, tc := range []struct {
		name, output string
		begin        func(string) (*dbformat.Checkpoint, error)
	}{{"shutdown", ".new", dbformat.BeginCheckpoint}, {"panic", ".new.PANIC", dbformat.BeginPanicCheckpoint}} {
		t.Run(tc.name, func(t *testing.T) {
			store := dbstore.NewStore()
			addTestObject(t, store, 0, dbstore.FlagWizard)
			if code := store.DirectTxn().DefineProperty(0, "kept", dbstore.NewProperty(types.NewInt(41), 0, dbstore.PropRead, false, true)); code != types.E_NONE {
				t.Fatal(code)
			}
			rt := engine.NewRuntimeWithOptions(store, config.Options{AdmissionLimit: 1})
			defer rt.Stop()
			server := &Server{store: store, runtime: rt, connManager: NewConnectionManager(0), dbPath: filepath.Join(t.TempDir(), "full.db")}
			attempts := 0
			begin := func(path string) (checkpointStage, error) {
				attempts++
				stage, err := tc.begin(path)
				if err != nil {
					return nil, err
				}
				switch attempts {
				case 1:
					return &checkpointProbe{Checkpoint: stage, beforePublish: refuseWrite}, nil
				case 2:
					_ = stage.Close()
					return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrPermission}
				}
				return stage, nil
			}
			if err := server.dumpCheckpoint(begin, tc.name == "shutdown", checkpointTerminal); err != nil {
				t.Fatal(err)
			}
			if attempts != 3 {
				t.Fatalf("dump began %d times, want 3", attempts)
			}
			saved, err := dbformat.LoadDatabaseReadOnly(server.dbPath + tc.output)
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := saved.NewStoreFromDatabase()
			if err != nil {
				t.Fatal(err)
			}
			if value, code := loaded.DirectTxn().PropertyValue(0, "kept"); code != types.E_NONE || value.Int() != 41 {
				t.Fatalf("saved property = %v, %v", value, code)
			}
		})
	}
}
