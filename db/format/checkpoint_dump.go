package format

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/MongooseMoo/barn/task"
)

// WriteVerifiedDump loads source and verifies a complete staged dump before
// publishing it to target. The loader is called with the source and stage paths.
func WriteVerifiedDump(source, target string, load func(string) (*Database, error)) error {
	if err := checkDumpPaths(source, target); err != nil {
		return err
	}
	database, err := load(source)
	if err != nil {
		return fmt.Errorf("load database: %w", err)
	}
	return writeVerifiedDump(target, database, load)
}

func checkDumpPaths(source, target string) error {
	members := func(path string) ([]string, error) {
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return nil, err
		}
		dir, err = filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		path = filepath.Join(dir, filepath.Base(path))
		// Reserve the checkpoint locking sibling as well so a dump cannot
		// replace a file used for cross-process locking.
		return []string{path, path + waifIdentitySidecarSuffix, path + checkpointJournalSuffix, path + ".lock"}, nil
	}
	input, err := members(source)
	if err != nil {
		return fmt.Errorf("resolve source database: %w", err)
	}
	output, err := members(target)
	if err != nil {
		return fmt.Errorf("resolve dump target: %w", err)
	}
	inputInfo := make([]os.FileInfo, len(input))
	for i, path := range input {
		info, err := os.Stat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat source member: %w", err)
		}
		inputInfo[i] = info
	}
	for _, path := range output {
		info, err := os.Stat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat dump member: %w", err)
		}
		for i, sourcePath := range input {
			if path == sourcePath || (runtime.GOOS == "windows" && strings.EqualFold(path, sourcePath)) ||
				(info != nil && inputInfo[i] != nil && os.SameFile(info, inputInfo[i])) {
				return fmt.Errorf("dump output %s aliases source member %s", path, sourcePath)
			}
		}
	}
	return nil
}

// writeVerifiedDump consumes database: suspended-task values are rewritten to
// their portable identities during capture.
func writeVerifiedDump(path string, database *Database, reload func(string) (*Database, error)) (resultErr error) {
	original, err := captureDatabase(database)
	if err != nil {
		return err
	}
	checkpoint, err := beginCheckpoint(path, "")
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, checkpoint.Close()) }()

	checkpoint.captureStarted = true
	checkpoint.setCapture(original, database.ActiveConnections)
	if err := checkpoint.Serialize(); err != nil {
		return err
	}
	return checkpoint.publish(func(path string) error {
		staged, err := reload(path)
		if err != nil {
			return fmt.Errorf("reload database: %w", err)
		}
		if !slices.Equal(staged.ActiveConnections, database.ActiveConnections) {
			return fmt.Errorf("round-trip verification failed: active connections differ")
		}
		reloaded, err := captureDatabase(staged)
		if err != nil {
			return fmt.Errorf("capture reloaded dump: %w", err)
		}
		return compareRoundTripPersistence(original, reloaded)
	}, true)
}

// captureDatabase builds the state a checkpoint of database writes, through
// the checkpoint's own task-root snapshot. It consumes database: suspended
// task values are rewritten in place, so capture each Database once.
func captureDatabase(database *Database) (persistedState, error) {
	s, err := database.NewStoreFromDatabase()
	if err != nil {
		return persistedState{}, fmt.Errorf("construct store: %w", err)
	}
	queued := make([]task.Snapshot, len(database.QueuedTasks))
	for i, saved := range database.QueuedTasks {
		queued[i] = saved.persistenceSnapshot()
	}
	suspended := make([]task.Snapshot, len(database.SuspendedTasks))
	for i, saved := range database.SuspendedTasks {
		suspended[i] = saved.Snapshot
	}
	return persistedState{snapshot: snapshotWithTaskRoots(s, queued, suspended), queued: queued, suspended: suspended}, nil
}
