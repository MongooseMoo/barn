//go:build elle

package format

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
)

func TestCheckpointPausePointsAtPublicationBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.db")
	out, temp := path+".new", path+".tmp"
	publicationFixture(t, path, 1)
	old := mustRead(t, out)

	var events []string
	isolationprobe.SetPause(func(point string, artifacts []string) {
		events = append(events, point)
		if !slices.Equal(artifacts, []string{out, temp}) {
			t.Errorf("%s artifacts = %v", point, artifacts)
		}
		if point == isolationprobe.CheckpointDatabaseRenamed {
			if exists(temp) || slices.Equal(mustRead(t, out), old) {
				t.Error("database-renamed: output database not replaced")
			}
			return
		}
		if !slices.Equal(mustRead(t, out), old) {
			t.Errorf("%s: output database already replaced", point)
		}
		if info, err := os.Stat(temp); err != nil || (info.Size() == 0) != (point == isolationprobe.CheckpointCapture) {
			t.Errorf("%s: temporary database: %v, %v", point, info, err)
		}
	})
	t.Cleanup(func() { isolationprobe.SetPause(nil) })

	checkpoint, err := BeginCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.fs = checkpointIO{
		rename: func(from, to string) error {
			events = append(events, "rename "+filepath.Base(to))
			return renameCheckpointFile(from, to)
		},
		syncDirectory: func(path string) error {
			events = append(events, "sync")
			return syncParentDirectory(path)
		},
	}
	if err := errors.Join(checkpoint.Capture(waifStore(2), nil, nil, nil), checkpoint.Serialize(), checkpoint.Publish(), checkpoint.Close()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		isolationprobe.CheckpointCapture,
		isolationprobe.CheckpointSerialize,
		isolationprobe.CheckpointStaged,
		"rename " + filepath.Base(out),
		isolationprobe.CheckpointDatabaseRenamed,
		"sync",
	}
	if !slices.Equal(events, want) {
		t.Fatalf("events =\n%q\nwant\n%q", events, want)
	}
	assertCheckpointWaifs(t, out, 2)
}
