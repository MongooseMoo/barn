package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/MongooseMoo/barn/internal/cli"
)

// An older Barn wrote WAIF identities beside each checkpoint. A crash between
// its two renames left the next database beside the previous identities.
func TestRecoverCheckpointCommand(t *testing.T) {
	dir := t.TempDir()
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(dir, "change.moo")
	write(script, []byte(`add_property(#0, "recovered", 1, {#3, "r"});`))
	source := evalFixtureDB(t)
	pair := func(args ...string) (database, sidecar []byte) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "game.db")
		write(path, read(source))
		args = append([]string{"offline-checkpoint", "--db", path, "--log-dir=", "-q"}, args...)
		if code, out, errOut := barn(t, args...); code != cli.ExitOK {
			t.Fatalf("offline-checkpoint: code %d out %q err %q", code, out, errOut)
		}
		database = read(path + ".new")
		return database, fmt.Appendf(nil, "barn-waif-identities-v1 %x\n", sha256.Sum256(database))
	}
	previous, previousSidecar := pair()
	next, nextSidecar := pair("--run", script)
	if bytes.Equal(previous, next) {
		t.Fatal("the two checkpoints are the same")
	}

	save := filepath.Join(dir, "game.db.new")
	generation := save + ".recovery-1"
	if err := os.Mkdir(generation, 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(generation, "previous"), previous)
	write(filepath.Join(generation, "previous.waifids"), previousSidecar)
	write(filepath.Join(generation, "next"), next)
	write(filepath.Join(generation, "next.waifids"), nextSidecar)
	digest := func(database, sidecar []byte) map[string]any {
		return map[string]any{"Database": sha256.Sum256(database), "Sidecar": sha256.Sum256(sidecar), "HasSidecar": true}
	}
	journal, err := json.Marshal(map[string]any{"Version": 1, "Generation": filepath.Base(generation),
		"Next": digest(next, nextSidecar), "Previous": digest(previous, previousSidecar)})
	if err != nil {
		t.Fatal(err)
	}
	write(save+".publication", journal)
	write(save, next)
	write(save+".waifids", previousSidecar)

	// The second run finds a whole pair and nothing to repair.
	for _, run := range []string{"interrupted", "whole"} {
		if code, out, errOut := barn(t, "recover-checkpoint", "--db", save, "--log-dir=", "-q"); code != cli.ExitOK {
			t.Fatalf("%s: code %d out %q err %q", run, code, out, errOut)
		}
		if !bytes.Equal(read(save), next) || !bytes.Equal(read(save+".waifids"), nextSidecar) {
			t.Fatalf("%s: the save is not the next pair", run)
		}
		for _, leftover := range []string{save + ".publication", generation} {
			if _, err := os.Stat(leftover); !os.IsNotExist(err) {
				t.Fatalf("%s: %s remains: %v", run, filepath.Base(leftover), err)
			}
		}
	}

	if code, _, _ := barn(t, "recover-checkpoint", "--db", filepath.Join(dir, "absent.db"), "--log-dir=", "-q"); code != cli.ExitFailed {
		t.Fatalf("a missing save: code %d, want %d", code, cli.ExitFailed)
	}
}
