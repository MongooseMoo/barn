package format

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// waifStore is a store whose checkpoints hold n WAIFs, which tells them apart.
func waifStore(n int) *dbstore.Store {
	values := make([]types.Value, n)
	for i := range values {
		values[i] = types.NewWaif(9, 3)
	}
	s := dbstore.NewStore()
	s.SetPendingFinalizations(values)
	return s
}

func publicationFixture(t *testing.T, path string, waifs int) string {
	t.Helper()
	if err := WriteCheckpoint(path, waifStore(waifs), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	return path + ".new"
}

func assertCheckpointWaifs(t *testing.T, path string, want int) {
	t.Helper()
	loaded, err := LoadDatabase(path)
	if err != nil {
		t.Fatalf("no whole checkpoint at %s: %v", path, err)
	}
	if got := len(loaded.PendingFinalizations); got != want {
		t.Fatalf("%s holds the checkpoint with %d WAIFs, want %d", filepath.Base(path), got, want)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCheckpointIsOneFile(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "out.db")
	publicationFixture(t, path, 1)
	publicationFixture(t, path, 2)
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if got := strings.Join(names, " "); got != "out.db.new out.db.new.lock" {
		t.Fatalf("two checkpoints left %s", got)
	}
	assertCheckpointWaifs(t, path+".new", 2)
}

func TestCheckpointPublicationFailure(t *testing.T) {
	for _, previous := range []bool{false, true} {
		for _, fail := range []string{"rename", "sync"} {
			name := fail + " first"
			if previous {
				name = fail + " replace"
			}
			t.Run(name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "out.db")
				if previous {
					publicationFixture(t, path, 1)
				}
				checkpoint, err := BeginCheckpoint(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := errors.Join(checkpoint.Capture(waifStore(2), nil, nil, nil), checkpoint.Serialize()); err != nil {
					t.Fatal(err)
				}
				if fail == "rename" {
					checkpoint.fs.rename = func(string, string) error { return os.ErrPermission }
				} else {
					checkpoint.fs.syncDirectory = func(string) error { return os.ErrPermission }
				}
				if err := checkpoint.Publish(); !errors.Is(err, os.ErrPermission) {
					t.Fatalf("Publish = %v, want the %s error", err, fail)
				}
				if err := checkpoint.Close(); err != nil {
					t.Fatal(err)
				}
				switch {
				case fail == "sync":
					assertCheckpointWaifs(t, path+".new", 2)
				case previous:
					assertCheckpointWaifs(t, path+".new", 1)
				case exists(path + ".new"):
					t.Fatal("a failed rename left an output")
				}
				if fail == "rename" {
					assertCheckpointWaifs(t, path+".tmp", 2)
				}
				// The next checkpoint works.
				publicationFixture(t, path, 3)
				assertCheckpointWaifs(t, path+".new", 3)
			})
		}
	}
}

func TestCheckpointConcurrentLoadAndPublishKeepsOneGeneration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	publicationFixture(t, path, 1)
	var workers sync.WaitGroup
	errorsFound := make(chan error, 40)
	for waifs := 1; waifs <= 3; waifs++ {
		workers.Go(func() {
			s := waifStore(waifs)
			for range 8 {
				if err := WriteCheckpoint(path, s, nil, nil, nil); err != nil {
					errorsFound <- err
					return
				}
			}
		})
	}
	workers.Go(func() {
		for range 16 {
			loaded, err := LoadDatabase(path + ".new")
			if err != nil {
				errorsFound <- err
				return
			}
			if n := len(loaded.PendingFinalizations); n < 1 || n > 3 {
				errorsFound <- errors.New("mixed checkpoint")
				return
			}
		}
	})
	workers.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Error(err)
	}
}

func TestCheckpointPublicationLongPathAndPanicNamespace(t *testing.T) {
	directory := filepath.Join(t.TempDir(), strings.Repeat("nested-", 18), strings.Repeat("nested-", 18))
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "database")
	publicationFixture(t, path, 1)
	if err := WritePanicCheckpoint(path, waifStore(2), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	assertCheckpointWaifs(t, path+".new", 1)
	assertCheckpointWaifs(t, path+".new.PANIC", 2)
	if exists(path) {
		t.Fatal("input path modified")
	}
}

// A database that an older Barn left beside its identities loads whether or not
// those match it.
func TestLoadDatabaseIgnoresLegacyIdentities(t *testing.T) {
	path := publicationFixture(t, filepath.Join(t.TempDir(), "out"), 1)
	stale := []byte("identities of another database\n")
	if err := os.WriteFile(path+legacyWaifIdentitiesSuffix, stale, 0600); err != nil {
		t.Fatal(err)
	}
	assertCheckpointWaifs(t, path, 1)
	if !bytes.Equal(mustRead(t, path+legacyWaifIdentitiesSuffix), stale) {
		t.Fatal("loading changed the identities file")
	}
}
