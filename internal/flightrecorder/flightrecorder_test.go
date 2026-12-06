package flightrecorder

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestRecorder(t *testing.T, config Config, log *bytes.Buffer) *Recorder {
	t.Helper()
	recorder, err := start(config, slog.New(slog.NewTextHandler(log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(recorder.Stop)
	return recorder
}

func requireTrace(t *testing.T, path string) {
	t.Helper()
	if output, err := exec.Command("go", "tool", "trace", "-pprof=sched", path).CombinedOutput(); err != nil || len(output) == 0 {
		t.Fatalf("go tool trace rejected %s: %v\n%s", path, err, output)
	}
}

func TestOnDemandWindowAndDisabledState(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/debug/flightrecorder", nil)
	response := httptest.NewRecorder()
	ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("disabled status = %d, want 404", response.Code)
	}

	var log bytes.Buffer
	recorder := newTestRecorder(t, DefaultConfig(), &log)
	Checkpoint(time.Hour)
	RecoveredPanic()
	if !recorder.last.IsZero() {
		t.Fatal("an empty log directory allowed an automatic snapshot")
	}
	response = httptest.NewRecorder()
	ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.Len() == 0 {
		t.Fatalf("status = %d, body length = %d", response.Code, response.Body.Len())
	}
	path := filepath.Join(t.TempDir(), "download.trace")
	if err := os.WriteFile(path, response.Body.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	requireTrace(t, path)
	if !strings.Contains(log.String(), "reason=on-demand") || !strings.Contains(log.String(), "bytes=") {
		t.Fatalf("on-demand snapshot record missing: %s", &log)
	}
	recorder.Stop()
	response = httptest.NewRecorder()
	ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("stopped status = %d, want 404", response.Code)
	}
}

func TestCheckpointThresholdAndAutomaticCooldown(t *testing.T) {
	config := DefaultConfig()
	config.Directory = t.TempDir()
	var log bytes.Buffer
	recorder := newTestRecorder(t, config, &log)
	Checkpoint(config.CheckpointThreshold)
	recorder.automatic.Wait()
	if entries, err := os.ReadDir(config.Directory); err != nil || len(entries) != 0 {
		t.Fatalf("snapshot at the limit: %v, %v", entries, err)
	}
	Checkpoint(config.CheckpointThreshold + time.Nanosecond)
	recorder.automatic.Wait()
	RecoveredPanic()
	recorder.automatic.Wait()
	entries, err := os.ReadDir(config.Directory)
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), "-checkpoint.trace") {
		t.Fatalf("checkpoint and cooldown: %v, %v", entries, err)
	}
	requireTrace(t, filepath.Join(config.Directory, entries[0].Name()))
	if !strings.Contains(log.String(), "flight recorder snapshot skipped") || !strings.Contains(log.String(), "reason=panic") {
		t.Fatalf("cooldown skip was not logged: %s", &log)
	}
	recorder.Stop()
	Checkpoint(time.Hour)
	RecoveredPanic()
	if files, err := os.ReadDir(config.Directory); err != nil || len(files) != 1 {
		t.Fatalf("stopped recorder changed the files: %v, %v", files, err)
	}
}

func TestKeepsFiveNewestAutomaticSnapshots(t *testing.T) {
	config := DefaultConfig()
	config.Directory = t.TempDir()
	var log bytes.Buffer
	recorder := newTestRecorder(t, config, &log)
	const unrelated = "flight-keep-me.trace"
	if err := os.WriteFile(filepath.Join(config.Directory, unrelated), nil, 0600); err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 6 {
		recorder.trigger("panic", first.Add(time.Duration(i)*automaticCooldown))
		recorder.automatic.Wait()
	}
	entries, err := os.ReadDir(config.Directory)
	if err != nil || len(entries) != keepSnapshots+1 {
		t.Fatalf("retention left %v, %v", entries, err)
	}
	for i := 1; i <= keepSnapshots; i++ {
		expected := "flight-" + first.Add(time.Duration(i)*automaticCooldown).Format(timestampLayout) + "-panic.trace"
		if got := entries[i-1].Name(); got != expected {
			t.Fatalf("retained name = %s, want %s", got, expected)
		}
	}
	if entries[keepSnapshots].Name() != unrelated {
		t.Fatal("retention deleted the unrelated trace")
	}
}

func TestFailedRenameCleansTemporarySnapshot(t *testing.T) {
	config := DefaultConfig()
	config.Directory = t.TempDir()
	var log bytes.Buffer
	recorder := newTestRecorder(t, config, &log)
	destination := filepath.Join(config.Directory, "destination")
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	_, err := recorder.writeFile(destination)
	var renameErr *os.LinkError
	if !errors.As(err, &renameErr) || renameErr.Op != "rename" || renameErr.New != destination {
		t.Fatalf("snapshot error = %v, want the destination rename failure", err)
	}
	entries, err := os.ReadDir(config.Directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != "destination" {
		t.Fatalf("failed rename left %v, %v", entries, err)
	}
}
