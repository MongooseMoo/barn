package config

import (
	"strings"
	"testing"
	"time"
)

func TestCommitLogDefaults(t *testing.T) {
	log := DefaultOptions().CommitLog
	if log != (CommitLogOptions{}) {
		t.Fatalf("default = %+v, want the log off and nothing set", log)
	}
	if log.Interval() != 100*time.Millisecond || log.WarnBehind() != time.Second || log.CheckpointBytes() != 1<<30 {
		t.Fatalf("defaults = %v, %v, %d", log.Interval(), log.WarnBehind(), log.CheckpointBytes())
	}
}

func TestCommitLogConfiguration(t *testing.T) {
	options, err := Parse(strings.NewReader(`COMMIT_LOG = 1
COMMIT_LOG_INTERVAL_MS = 250
COMMIT_LOG_WARN_BEHIND_MS = 5000
COMMIT_LOG_CHECKPOINT_MIB = 64
COMMIT_LOG_DIRECTORY = /var/lib/barn/log
COMMIT_LOG_IGNORE_DAMAGE = 1
`), "log.conf")
	if err != nil {
		t.Fatal(err)
	}
	want := CommitLogOptions{Enabled: true, IntervalMS: 250, WarnBehindMS: 5000, CheckpointMiB: 64, Directory: "/var/lib/barn/log", IgnoreDamage: true}
	if options.CommitLog != want {
		t.Fatalf("parsed %+v, want %+v", options.CommitLog, want)
	}
	if got := options.CommitLog; got.Interval() != 250*time.Millisecond || got.WarnBehind() != 5*time.Second || got.CheckpointBytes() != 64<<20 {
		t.Fatalf("values = %v, %v, %d", got.Interval(), got.WarnBehind(), got.CheckpointBytes())
	}
}

func TestCommitLogRejectsBadSettings(t *testing.T) {
	for _, line := range []string{
		"COMMIT_LOG = yes",
		"COMMIT_LOG_IGNORE_DAMAGE = 2",
		"COMMIT_LOG_INTERVAL_MS = -1",
		"COMMIT_LOG_INTERVAL_MS = 60001",
		"COMMIT_LOG_INTERVAL_MS = 1.5",
		"COMMIT_LOG_WARN_BEHIND_MS = 60001",
		"COMMIT_LOG_WARN_BEHIND_MS = 100", // no more than the default interval
		"COMMIT_LOG_INTERVAL_MS = 1000",   // no less than the default warning
		"COMMIT_LOG_CHECKPOINT_MIB = -1",
		"COMMIT_LOG_CHECKPOINT_MIB = 1048577",
	} {
		if _, err := Parse(strings.NewReader(line), "log.conf"); err == nil {
			t.Errorf("accepted %q", line)
		} else if name, _, _ := strings.Cut(line, " "); !strings.Contains(err.Error(), name) {
			t.Errorf("%q: error %q does not name the setting", line, err)
		}
	}
}
