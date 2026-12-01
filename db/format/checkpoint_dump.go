package format

import (
	"errors"
	"fmt"
	"slices"

	"github.com/MongooseMoo/barn/task"
)

// WriteVerifiedDump writes a complete loaded database to path, using reload to
// verify the staged database before publishing it. It consumes database:
// its suspended-task values are rewritten to their portable identities.
func WriteVerifiedDump(path string, database *Database, reload func(string) (*Database, error)) (resultErr error) {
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
			return fmt.Errorf("reload dump: %w", err)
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
