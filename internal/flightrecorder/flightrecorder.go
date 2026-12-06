// Package flightrecorder owns the process-wide Go execution trace window.
package flightrecorder

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime/trace"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	automaticCooldown = 30 * time.Second
	keepSnapshots     = 5
	timestampLayout   = "20060102T150405.000000000Z"
)

type Config struct {
	MinAge              time.Duration
	MaxBytes            uint64
	CheckpointThreshold time.Duration
	Directory           string
}

func DefaultConfig() Config {
	return Config{MinAge: 5 * time.Second, MaxBytes: 32 << 20, CheckpointThreshold: time.Second}
}

var (
	active    atomic.Pointer[Recorder]
	lifecycle sync.Mutex
)

type Recorder struct {
	config Config
	trace  *trace.FlightRecorder
	logger *slog.Logger

	writeMu  sync.Mutex
	download sync.Mutex

	automaticMu sync.Mutex
	last        time.Time
	busy        bool
	closing     bool
	automatic   sync.WaitGroup
}

// Start starts the sole process recorder. The caller must stop it before
// closing the log sinks used by its snapshots.
func Start(config Config) (*Recorder, error) {
	return start(config, slog.Default())
}

func start(config Config, logger *slog.Logger) (*Recorder, error) {
	if config.MinAge <= 0 || config.MaxBytes == 0 || config.CheckpointThreshold <= 0 {
		return nil, fmt.Errorf("flight recorder window, byte limit and checkpoint threshold must be positive")
	}
	if config.Directory != "" {
		directory, err := filepath.Abs(config.Directory)
		if err != nil {
			return nil, fmt.Errorf("resolve flight recorder directory: %w", err)
		}
		config.Directory = directory
	}
	lifecycle.Lock()
	defer lifecycle.Unlock()
	if active.Load() != nil {
		return nil, fmt.Errorf("a flight recorder is already active")
	}
	window := trace.NewFlightRecorder(trace.FlightRecorderConfig{MinAge: config.MinAge, MaxBytes: config.MaxBytes})
	if err := window.Start(); err != nil {
		return nil, fmt.Errorf("start Go flight recorder: %w", err)
	}
	recorder := &Recorder{config: config, trace: window, logger: logger}
	active.Store(recorder)
	return recorder, nil
}

func (r *Recorder) Stop() {
	lifecycle.Lock()
	defer lifecycle.Unlock()
	if !active.CompareAndSwap(r, nil) {
		return
	}
	r.automaticMu.Lock()
	r.closing = true
	r.automaticMu.Unlock()
	r.automatic.Wait()
	r.writeMu.Lock()
	r.trace.Stop()
	r.writeMu.Unlock()
}

// Checkpoint captures the window after a checkpoint over the configured limit.
func Checkpoint(elapsed time.Duration) {
	if r := active.Load(); r != nil && elapsed > r.config.CheckpointThreshold {
		r.trigger("checkpoint", time.Now())
	}
}

// RecoveredPanic captures the window from a task's Go panic handler.
func RecoveredPanic() {
	if r := active.Load(); r != nil {
		r.trigger("panic", time.Now())
	}
}

func (r *Recorder) trigger(reason string, now time.Time) {
	if r.config.Directory == "" {
		return
	}
	r.automaticMu.Lock()
	if r.closing {
		r.automaticMu.Unlock()
		return
	}
	if r.busy || now.Sub(r.last) < automaticCooldown {
		r.automaticMu.Unlock()
		r.logger.Info("flight recorder snapshot skipped", "reason", reason, "cause", "cooldown or snapshot in progress")
		return
	}
	r.last = now
	r.busy = true
	r.automatic.Add(1)
	r.automaticMu.Unlock()

	go func() {
		defer r.automatic.Done()
		defer func() {
			r.automaticMu.Lock()
			r.busy = false
			r.automaticMu.Unlock()
		}()
		r.save(reason, now)
	}()
}

func (r *Recorder) save(reason string, now time.Time) {
	start := time.Now()
	name := "flight-" + now.UTC().Format(timestampLayout) + "-" + reason + ".trace"
	path := filepath.Join(r.config.Directory, name)
	size, err := r.writeFile(path)
	r.logSnapshot(reason, path, size, start, err)
	if err == nil {
		r.prune()
	}
}

func (r *Recorder) writeFile(path string) (int64, error) {
	file, err := os.CreateTemp(r.config.Directory, ".flight-*.tmp")
	if err != nil {
		return 0, err
	}
	defer func() {
		if err := os.Remove(file.Name()); err != nil && !os.IsNotExist(err) {
			r.logger.Warn("remove temporary flight recorder snapshot", "path", file.Name(), "err", err)
		}
	}()
	r.writeMu.Lock()
	size, err := r.trace.WriteTo(file)
	r.writeMu.Unlock()
	closeErr := file.Close()
	if err != nil {
		return size, err
	}
	if closeErr != nil {
		return size, closeErr
	}
	return size, os.Rename(file.Name(), path)
}

func (r *Recorder) prune() {
	entries, err := os.ReadDir(r.config.Directory)
	if err != nil {
		r.logger.Warn("list flight recorder snapshots", "err", err)
		return
	}
	var retained int
	// ReadDir sorts by name. The UTC timestamp sorts chronologically.
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if !entry.Type().IsRegular() || !snapshotName(entry.Name()) {
			continue
		}
		retained++
		if retained > keepSnapshots {
			path := filepath.Join(r.config.Directory, entry.Name())
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				r.logger.Warn("remove old flight recorder snapshot", "path", path, "err", err)
			}
		}
	}
}

func snapshotName(name string) bool {
	stem, ok := strings.CutPrefix(name, "flight-")
	if !ok {
		return false
	}
	stamp, reason, ok := strings.Cut(stem, "-")
	if !ok || (reason != "checkpoint.trace" && reason != "panic.trace") {
		return false
	}
	_, err := time.Parse(timestampLayout, stamp)
	return err == nil
}

func (r *Recorder) logSnapshot(reason, path string, size int64, start time.Time, err error) {
	fields := []any{"reason", reason, "path", path, "bytes", size, "duration_ms", time.Since(start).Milliseconds()}
	if err != nil {
		r.logger.Warn("flight recorder snapshot failed", append(fields, "err", err)...)
		return
	}
	r.logger.Info("flight recorder snapshot", fields...)
}

// ServeHTTP returns a current snapshot from Barn's operator debug mux.
func ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r := active.Load()
	if r == nil {
		http.NotFound(w, request)
		return
	}
	if !r.download.TryLock() {
		http.Error(w, "flight recorder download in progress", http.StatusServiceUnavailable)
		return
	}
	defer r.download.Unlock()
	if !r.writeMu.TryLock() {
		http.Error(w, "flight recorder snapshot in progress", http.StatusServiceUnavailable)
		return
	}
	if !r.trace.Enabled() {
		r.writeMu.Unlock()
		http.NotFound(w, request)
		return
	}
	start := time.Now()
	var snapshot bytes.Buffer
	size, err := r.trace.WriteTo(&snapshot)
	r.writeMu.Unlock()
	if err != nil {
		r.logSnapshot("on-demand", request.URL.Path, size, start, err)
		http.Error(w, "could not capture flight recorder snapshot", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="flight.trace"`)
	size, err = io.Copy(w, &snapshot)
	r.logSnapshot("on-demand", request.URL.Path, size, start, err)
}
