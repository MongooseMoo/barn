package config

import (
	"fmt"
	"time"
)

// CommitLogOptions configures the log of changes made since the last
// checkpoint. A zero number selects its default.
type CommitLogOptions struct {
	Enabled bool
	// IntervalMS is how often the changes made so far are written and synced.
	IntervalMS int
	// WarnBehindMS is how old the oldest unsaved change may be before the server
	// logs a warning.
	WarnBehindMS int
	// CheckpointMiB is the size of one log file that asks for a checkpoint,
	// which starts a new file.
	CheckpointMiB int
	// Directory holds the log files. Empty selects the database's own path with
	// ".commitlog" added. It must not be shared by two databases.
	Directory string
	// IgnoreDamage lets the server start from a damaged log, keeping only the
	// changes before the damage.
	IgnoreDamage bool
}

const (
	defaultCommitLogIntervalMS    = 100
	defaultCommitLogWarnBehindMS  = 1000
	defaultCommitLogCheckpointMiB = 1024

	maxCommitLogMS            = 60 * 1000
	maxCommitLogCheckpointMiB = 1024 * 1024
)

func orDefault(value, fallback int) int {
	if value == 0 {
		return fallback
	}
	return value
}

// Interval returns how often the log is written.
func (o CommitLogOptions) Interval() time.Duration {
	return time.Duration(orDefault(o.IntervalMS, defaultCommitLogIntervalMS)) * time.Millisecond
}

// WarnBehind returns the age of an unsaved change that is worth a warning.
func (o CommitLogOptions) WarnBehind() time.Duration {
	return time.Duration(orDefault(o.WarnBehindMS, defaultCommitLogWarnBehindMS)) * time.Millisecond
}

// CheckpointBytes returns the size of a log file that asks for a checkpoint.
func (o CommitLogOptions) CheckpointBytes() int64 {
	return int64(orDefault(o.CheckpointMiB, defaultCommitLogCheckpointMiB)) << 20
}

func (o CommitLogOptions) validate() error {
	for _, setting := range []struct {
		name       string
		value, max int
	}{
		{"COMMIT_LOG_INTERVAL_MS", o.IntervalMS, maxCommitLogMS},
		{"COMMIT_LOG_WARN_BEHIND_MS", o.WarnBehindMS, maxCommitLogMS},
		{"COMMIT_LOG_CHECKPOINT_MIB", o.CheckpointMiB, maxCommitLogCheckpointMiB},
	} {
		if setting.value < 0 || setting.value > setting.max {
			return fmt.Errorf("%s must be between 0 and %d", setting.name, setting.max)
		}
	}
	if o.WarnBehind() <= o.Interval() {
		return fmt.Errorf("COMMIT_LOG_WARN_BEHIND_MS (%d) must be more than COMMIT_LOG_INTERVAL_MS (%d)",
			o.WarnBehind().Milliseconds(), o.Interval().Milliseconds())
	}
	return nil
}
