package format

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// legacyPublication is a publication an older Barn was interrupted in: it
// replaced the database and the identities file one after the other.
type legacyPublication struct {
	path, out, generation string
	next, identities      []byte
}

// interruptedPublication stops before the first rename, after it, or after both
// (renamed 0, 1, 2). The staged files are hard links of the saved ones.
func interruptedPublication(t *testing.T, previous bool, renamed int) legacyPublication {
	t.Helper()
	directory := t.TempDir()
	path := filepath.Join(directory, "out")
	p := legacyPublication{path: path, out: path + ".new", generation: path + ".new.recovery-1"}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, data []byte) { t.Helper(); check(os.WriteFile(name, data, 0600)) }
	database := func(name string, waifs int) (data, identities []byte) {
		t.Helper()
		data = mustRead(t, publicationFixture(t, filepath.Join(t.TempDir(), name), waifs))
		return data, fmt.Appendf(nil, "barn-waif-identities-v1 %x\n%s", sha256.Sum256(data), strings.Repeat(strings.Repeat("0", 32)+"\n", waifs))
	}
	digest := func(data, identities []byte) checkpointDigest {
		return checkpointDigest{Database: sha256.Sum256(data), Sidecar: sha256.Sum256(identities), HasSidecar: true}
	}
	check(os.Mkdir(p.generation, 0700))
	p.next, p.identities = database("next", 2)
	journal := checkpointJournal{Version: 1, Generation: filepath.Base(p.generation), Next: digest(p.next, p.identities)}
	if previous {
		data, identities := database("previous", 1)
		write(p.out, data)
		write(p.out+legacyWaifIdentitiesSuffix, identities)
		check(os.Link(p.out, filepath.Join(p.generation, "previous")))
		check(os.Link(p.out+legacyWaifIdentitiesSuffix, filepath.Join(p.generation, "previous"+legacyWaifIdentitiesSuffix)))
		last := digest(data, identities)
		journal.Previous = &last
	}
	write(path+".tmp", p.next)
	write(path+".tmp"+legacyWaifIdentitiesSuffix, p.identities)
	for i, suffix := range []string{"", legacyWaifIdentitiesSuffix} {
		check(os.Link(path+".tmp"+suffix, filepath.Join(p.generation, "next"+suffix)))
		if i < renamed {
			check(renameCheckpointFile(path+".tmp"+suffix, p.out+suffix))
		}
	}
	encoded, err := json.Marshal(journal)
	check(err)
	write(p.out+checkpointJournalSuffix, encoded)
	return p
}

func (p legacyPublication) check(t *testing.T) {
	t.Helper()
	if !bytes.Equal(mustRead(t, p.out), p.next) || !bytes.Equal(mustRead(t, p.out+legacyWaifIdentitiesSuffix), p.identities) {
		t.Fatal("the interrupted publication was not finished")
	}
	if exists(p.out+checkpointJournalSuffix) || exists(p.generation) {
		t.Fatal("the journal or the saved files remain")
	}
	assertCheckpointWaifs(t, p.out, 2)
}

func eachInterruption(t *testing.T, run func(t *testing.T, previous bool, renamed int)) {
	for _, previous := range []bool{false, true} {
		for renamed := range 3 {
			t.Run(fmt.Sprintf("previous=%v renamed=%d", previous, renamed), func(t *testing.T) { run(t, previous, renamed) })
		}
	}
}

func TestLegacyPublicationIsFinished(t *testing.T) {
	eachInterruption(t, func(t *testing.T, previous bool, renamed int) {
		p := interruptedPublication(t, previous, renamed)
		if _, err := LoadDatabaseReadOnly(p.out); !errors.Is(err, ErrCheckpointRecoveryPending) {
			t.Fatalf("read-only load = %v, want ErrCheckpointRecoveryPending", err)
		}
		if !exists(p.out+checkpointJournalSuffix) || !exists(p.generation) {
			t.Fatal("a read-only load changed the publication")
		}
		assertCheckpointWaifs(t, p.out, 2)
		p.check(t)
		if err := RecoverCheckpoint(p.out); err != nil {
			t.Fatal(err)
		}
		p.check(t)
	})
}

// Every step of a recovery can fail or be the last before a crash.
func TestLegacyRecoveryCanBeInterrupted(t *testing.T) {
	eachInterruption(t, func(t *testing.T, previous bool, renamed int) {
		for stop := 1; ; stop++ {
			p := interruptedPublication(t, previous, renamed)
			steps := 0
			step := func(do func() error) error {
				if steps++; steps == stop {
					return os.ErrPermission
				}
				return do()
			}
			err := recoverPublication(p.out, checkpointIO{
				rename:        func(from, to string) error { return step(func() error { return renameCheckpointFile(from, to) }) },
				syncDirectory: func(path string) error { return step(func() error { return syncParentDirectory(path) }) },
			})
			if steps < stop {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("stopped at step %d: %v", stop, err)
			}
			if err := RecoverCheckpoint(p.out); err != nil {
				t.Fatalf("recovery after a stop at step %d: %v", stop, err)
			}
			if !bytes.Equal(mustRead(t, p.out), p.next) || !bytes.Equal(mustRead(t, p.out+legacyWaifIdentitiesSuffix), p.identities) {
				t.Fatalf("a stop at step %d lost the checkpoint", stop)
			}
		}
	})
}

// The staging file of the next checkpoint can be a hard link of the database
// that was just recovered, which must stay whole until it is replaced.
func TestCheckpointWriterKeepsRecoveredDatabaseWhole(t *testing.T) {
	eachInterruption(t, func(t *testing.T, previous bool, renamed int) {
		p := interruptedPublication(t, previous, renamed)
		checkpoint, err := BeginCheckpoint(p.path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(mustRead(t, p.out), p.next) {
			t.Error("starting a checkpoint damaged the recovered database")
		}
		if err := checkpoint.Close(); err != nil {
			t.Fatal(err)
		}
		p.check(t)
	})
}

func TestLegacyRecoveryRefusesDamagedSavedFiles(t *testing.T) {
	for _, suffix := range []string{"", legacyWaifIdentitiesSuffix} {
		t.Run("next"+suffix, func(t *testing.T) {
			p := interruptedPublication(t, true, 0)
			before := mustRead(t, p.out)
			saved := filepath.Join(p.generation, "next"+suffix)
			if err := os.Remove(saved); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(saved, []byte("damaged\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := RecoverCheckpoint(p.out); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
				t.Fatalf("RecoverCheckpoint = %v, want a digest mismatch", err)
			}
			if !bytes.Equal(mustRead(t, p.out), before) || !exists(p.out+checkpointJournalSuffix) || !exists(p.generation) {
				t.Fatal("a refused recovery changed files")
			}
		})
	}
}

func TestCheckpointRecoveryRejectsInvalidJournalWithoutTouchingFiles(t *testing.T) {
	for _, bad := range []string{
		`{"Version":2,"Generation":"outside","Next":{"HasSidecar":true}}`,
		`{"Version":1,"Generation":"../../outside","Next":{"HasSidecar":true}}`,
		`{"Version":1,"Generation":"out.new.recovery-fake","Next":{"HasSidecar":false}}`,
		`{"Version":1,"Generation":"out.new.recovery-missing","Next":{"HasSidecar":true}}`,
		`{"Version":1,"Unknown":true}`,
		`{} {}`,
		strings.Repeat("x", 4097),
	} {
		out := publicationFixture(t, filepath.Join(t.TempDir(), "out"), 1)
		before := mustRead(t, out)
		if err := os.WriteFile(out+checkpointJournalSuffix, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if err := RecoverCheckpoint(out); err == nil {
			t.Fatalf("invalid journal accepted: %.80s", bad)
		}
		if !bytes.Equal(before, mustRead(t, out)) {
			t.Fatal("invalid journal changed output")
		}
	}
}
