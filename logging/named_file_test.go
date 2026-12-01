package logging

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNamedLogFollowsOperatorRotation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX rotation requires renaming an open file")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "server.log")
	rotated := filepath.Join(dir, "rotated.log")
	if err := os.WriteFile(path, []byte("existing record\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	named, err := OpenNamedFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer named.Close()
	var stderr bytes.Buffer
	restore, err := Setup(Options{NamedFile: named, Stderr: &stderr, Dir: filepath.Join(dir, "json")})
	if err != nil {
		t.Fatal(err)
	}
	defer restore()

	slog.Info("before rotation")
	if err := os.Rename(path, rotated); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := named.Reopen(); err == nil {
		t.Fatal("reopening a directory succeeded")
	}
	slog.Info("after failed reopen")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := named.Reopen(); err != nil {
		t.Fatal(err)
	}
	slog.Info("after successful reopen")

	expected := map[string][]string{
		rotated:                                {"existing record", "before rotation", "after failed reopen"},
		path:                                   {"after successful reopen"},
		filepath.Join(dir, "json", LatestName): {"before rotation", "after failed reopen", "after successful reopen"},
	}
	for file, markers := range expected {
		buf, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range markers {
			if !strings.Contains(string(buf), marker) {
				t.Errorf("%s missing %q: %s", file, marker, buf)
			}
		}
		if file == rotated && strings.Contains(string(buf), "after successful reopen") {
			t.Errorf("new logs written to rotated file: %s", buf)
		}
	}
	if stderr.Len() > 0 {
		t.Errorf("named logging duplicated to stderr: %s", &stderr)
	}
}

func TestNamedLogAppendsAndKeepsJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.log")
	if err := os.WriteFile(path, []byte("existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	named, err := OpenNamedFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer named.Close()
	var stderr bytes.Buffer
	restore, err := Setup(Options{NamedFile: named, Dir: dir, Stderr: &stderr})
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	slog.Info("appended")
	got, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(got), "existing\n") || !strings.Contains(string(got), "appended") {
		t.Fatalf("named log: %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(dir, LatestName))
	if err != nil || !strings.Contains(string(got), `"msg":"appended"`) {
		t.Fatalf("JSON log: %q, %v", got, err)
	}
	if stderr.Len() > 0 {
		t.Errorf("named logging duplicated to stderr: %s", &stderr)
	}
}
