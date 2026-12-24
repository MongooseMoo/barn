package format

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/db/store"
)

// Checkpoint cost on a real database (issue #1293). Gated by
// BARN_CHECKPOINT_DB=<path to a v17 database>; the file is only read.

func loadCheckpointFixture(tb testing.TB) *store.Store {
	tb.Helper()
	path := os.Getenv("BARN_CHECKPOINT_DB")
	if path == "" {
		tb.Skip("set BARN_CHECKPOINT_DB to a database path")
	}
	// The fixture's startup-repair warnings would interleave with benchmark
	// result lines.
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	tb.Cleanup(func() { slog.SetDefault(previous) })
	database, err := LoadDatabaseReadOnly(path)
	if err != nil {
		tb.Fatalf("load %s: %v", path, err)
	}
	s, err := database.NewStoreFromDatabase()
	if err != nil {
		tb.Fatalf("build store: %v", err)
	}
	return s
}

func liveHeap() (uint64, uint64) {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc, m.HeapObjects
}

// TestCheckpointFixtureLiveHeap reports the live heap a first checkpoint
// leaves attached to the store once its snapshot is dropped, and the dump's
// SHA-256 so two builds can be compared byte for byte.
func TestCheckpointFixtureLiveHeap(t *testing.T) {
	s := loadCheckpointFixture(t)
	beforeBytes, beforeObjects := liveHeap()

	digest := sha256.New()
	// The snapshot and writer are unreachable once this returns.
	snapshotTime, writeTime := func() (time.Duration, time.Duration) {
		start := time.Now()
		snapshot := s.Snapshot()
		snapshotTime := time.Since(start)
		writer := NewWriter(digest, snapshot)
		start = time.Now()
		if err := writer.WriteDatabase(); err != nil {
			t.Fatal(err)
		}
		return snapshotTime, time.Since(start)
	}()

	afterBytes, afterObjects := liveHeap()
	runtime.KeepAlive(s)
	t.Logf("snapshot %v, write %v, dump sha256 %x", snapshotTime, writeTime, digest.Sum(nil))
	t.Logf("live heap before %.1f MB (%d objs), after dropping snapshot %.1f MB (%d objs), retained delta %+.1f MB (%+d objs)",
		float64(beforeBytes)/1e6, beforeObjects, float64(afterBytes)/1e6, afterObjects,
		(float64(afterBytes)-float64(beforeBytes))/1e6, int64(afterObjects)-int64(beforeObjects))
}

func BenchmarkCheckpointFixtureLoad(b *testing.B) {
	path := os.Getenv("BARN_CHECKPOINT_DB")
	if path == "" {
		b.Skip("set BARN_CHECKPOINT_DB to a database path")
	}
	b.ReportAllocs()
	for b.Loop() {
		database, err := LoadDatabaseReadOnly(path)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := database.NewStoreFromDatabase(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckpointFixtureSnapshot(b *testing.B) {
	s := loadCheckpointFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = s.Snapshot()
	}
}

func BenchmarkCheckpointFixtureWrite(b *testing.B) {
	s := loadCheckpointFixture(b)
	snapshot := s.Snapshot()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		w := NewWriter(io.Discard, snapshot)
		if err := w.WriteDatabase(); err != nil {
			b.Fatal(fmt.Errorf("write: %w", err))
		}
	}
}
