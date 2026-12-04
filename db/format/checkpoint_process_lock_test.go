package format

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestCheckpointSeparateProcessOwnership(t *testing.T) {
	if !checkpointFileLockSupported {
		t.Skip("OS checkpoint locks unavailable")
	}
	for _, operation := range []string{"write", "read", "recover"} {
		t.Run(operation, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "world")
			publicationFixture(t, path, []types.Value{types.NewWaif(9, 3)})
			current, err := BeginCheckpoint(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = current.Close() })
			value := types.NewWaif(9, 3)
			store := dbstore.NewStore()
			store.SetPendingFinalizations([]types.Value{value})
			if err := current.Capture(store, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			if err := current.Serialize(); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCheckpointSecondProcessHelper$")
			cmd.Env = append(os.Environ(),
				"BARN_TEST_CHECKPOINT_OPERATION="+operation,
				"BARN_TEST_CHECKPOINT_PATH="+path,
				"BARN_TEST_CHECKPOINT_WAIF="+value.WaifIdentity().String())
			output, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			scanner := bufio.NewScanner(output)
			if !scanner.Scan() || scanner.Text() != "attempting" {
				_ = cmd.Wait()
				t.Fatalf("checkpoint child startup = %q, %v", scanner.Text(), scanner.Err())
			}
			done := make(chan error, 1)
			go func() {
				var lines []string
				for scanner.Scan() {
					lines = append(lines, scanner.Text())
				}
				if err := cmd.Wait(); err != nil {
					done <- fmt.Errorf("%w: %s", err, strings.Join(lines, "\n"))
					return
				}
				done <- scanner.Err()
			}()
			select {
			case err := <-done:
				t.Fatalf("%s completed before the separate writer released its checkpoint: %v", operation, err)
			case <-time.After(200 * time.Millisecond):
			}
			if err := current.Publish(); err != nil {
				t.Fatal(err)
			}
			if err := current.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatalf("checkpoint child %s: %v", operation, err)
			}
		})
	}
}

func TestUnsupportedCheckpointLockDoesNotCreateFiles(t *testing.T) {
	if checkpointFileLockSupported {
		t.Skip("OS checkpoint locks available")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy")
	if _, err := BeginCheckpoint(path); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("begin checkpoint error = %v, want unsupported operation", err)
	}
	if err := RecoverCheckpoint(path); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("recover checkpoint error = %v, want unsupported operation", err)
	}
	for _, sibling := range []string{path + ".new.lock", path + ".new.tmp", path + ".lock"} {
		if _, err := os.Lstat(sibling); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unsupported locking changed %s: %v", sibling, err)
		}
	}
}

func TestCheckpointSecondProcessHelper(t *testing.T) {
	operation := os.Getenv("BARN_TEST_CHECKPOINT_OPERATION")
	if operation == "" {
		t.Skip("subprocess helper")
	}
	path := os.Getenv("BARN_TEST_CHECKPOINT_PATH")
	if _, err := fmt.Fprintln(os.Stdout, "attempting"); err != nil {
		t.Fatal(err)
	}
	switch operation {
	case "write":
		checkpoint, err := BeginCheckpoint(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkpoint.Close(); err != nil {
			t.Fatal(err)
		}
	case "read":
		database, err := LoadDatabaseReadOnly(path + ".new")
		if err != nil {
			t.Fatal(err)
		}
		values := database.PendingFinalizations
		if len(values) != 1 || values[0].WaifIdentity().String() != os.Getenv("BARN_TEST_CHECKPOINT_WAIF") {
			t.Fatal("read-only loader did not see the entire new checkpoint generation")
		}
	case "recover":
		if err := RecoverCheckpoint(path + ".new"); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown operation %q", operation)
	}
}

func TestReadOnlyCheckpointDoesNotCreateLockFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewWriter(file, dbstore.NewStore().Snapshot()).WriteDatabase(); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	if _, err := LoadDatabaseReadOnly(path); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDatabase(path); err != nil {
		t.Fatal(err)
	}
	if !checkpointFileLockSupported {
		if _, err := os.Lstat(path + checkpointLockSuffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("read-only load created a lock file: %v", err)
		}
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "legacy" {
		t.Fatalf("read-only load created files: %v, %v", entries, err)
	}
}
