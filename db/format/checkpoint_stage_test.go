package format

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
)

func TestCheckpointStageAbortReleasesFilesAndPath(t *testing.T) {
	for _, phase := range []string{"begin", "invalid-store", "captured", "writer-failed", "serialized", "sync-failed"} {
		t.Run(phase, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "abort.db")
			checkpoint, err := BeginCheckpoint(path)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "invalid-store" {
				if err := checkpoint.Capture(nil, nil, nil, nil); err == nil {
					t.Fatal("nil store accepted")
				}
				if err := checkpoint.Capture(store.NewStore(), nil, nil, nil); err == nil {
					t.Fatal("repeated capture after failure accepted")
				}
			} else if phase != "begin" {
				var suspended []task.Snapshot
				if phase == "writer-failed" {
					suspended = []task.Snapshot{{ID: 12, State: task.TaskSuspended}}
				}
				if err := checkpoint.Capture(store.NewStore(), nil, suspended, nil); err != nil {
					t.Fatal(err)
				}
				if checkpoint.view == nil {
					t.Fatal("capture did not retain its checkpoint view")
				}
				if phase != "captured" {
					err := checkpoint.Serialize()
					if phase == "writer-failed" {
						if err == nil {
							t.Fatal("lossy suspended task accepted")
						}
					} else if err != nil {
						t.Fatal(err)
					}
					if checkpoint.view != nil {
						t.Fatal("serialization retained its captured view")
					}
				}
			}
			if phase == "sync-failed" {
				// Closing the actual staged file makes Sync return a native error.
				if err := checkpoint.file.Close(); err != nil {
					t.Fatal(err)
				}
				if err := checkpoint.Publish(); !errors.Is(err, os.ErrClosed) {
					t.Fatalf("sync error = %v", err)
				}
			}
			closeErr := checkpoint.Close()
			if checkpoint.view != nil {
				t.Fatal("Close retained its captured view")
			}
			if closeErr != nil && (phase != "sync-failed" || !errors.Is(closeErr, os.ErrClosed)) {
				t.Fatal(closeErr)
			}
			if err := checkpoint.Close(); err != nil {
				t.Fatalf("repeated Close: %v", err)
			}
			for _, suffix := range []string{".tmp", ".new"} {
				if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("abort retained %s: %v", suffix, err)
				}
			}
			// Reusing the exact output proves Close released its path lock.
			next, err := BeginCheckpoint(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := next.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCheckpointStageRejectsOutOfOrderAndRepeatedCalls(t *testing.T) {
	checkpoint, err := BeginCheckpoint(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer checkpoint.Close()
	if err := checkpoint.Publish(); err == nil {
		t.Fatal("published before serialization")
	}
	if err := checkpoint.Serialize(); err == nil {
		t.Fatal("serialized before capture")
	}
	if err := checkpoint.Capture(store.NewStore(), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Capture(store.NewStore(), nil, nil, nil); err == nil {
		t.Fatal("repeated capture accepted")
	}
	if err := checkpoint.Publish(); err == nil {
		t.Fatal("published captured state before serialization")
	}
	if err := checkpoint.Serialize(); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Serialize(); err == nil {
		t.Fatal("repeated serialization accepted")
	}
	if err := checkpoint.Publish(); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Publish(); err == nil {
		t.Fatal("repeated publication accepted")
	}
	if err := checkpoint.Close(); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Capture(store.NewStore(), nil, nil, nil); err == nil {
		t.Fatal("captured after Close")
	}
	if err := checkpoint.Serialize(); err == nil {
		t.Fatal("serialized after Close")
	}
	if err := checkpoint.Publish(); err == nil {
		t.Fatal("published after Close")
	}
}

func TestCheckpointSaysWhenTheFileSystemRefusedItsText(t *testing.T) {
	checkpoint, err := BeginCheckpoint(filepath.Join(t.TempDir(), "full.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = checkpoint.Close() }()
	if err := checkpoint.Capture(store.NewStore(), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.file.Close(); err != nil {
		t.Fatal(err)
	}
	var refused *WriteError
	if err := checkpoint.Serialize(); !errors.As(err, &refused) {
		t.Fatalf("serialize into a file that takes no writes: %v, want a WriteError", err)
	}
}
