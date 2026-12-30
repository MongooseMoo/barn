package format

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
)

type checkpointIO struct {
	rename        func(string, string) error
	syncDirectory func(string) error
}

// hashedCheckpointFile binds a digest to the file that produced it.
type hashedCheckpointFile struct {
	digest [sha256.Size]byte
	info   os.FileInfo
}

// DatabaseDigest returns the SHA-256 of a database file.
func DatabaseDigest(path string) (digest [sha256.Size]byte, err error) {
	file, err := os.Open(path)
	if err != nil {
		return digest, err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return digest, err
	}
	hash.Sum(digest[:0])
	return digest, nil
}

// sameCheckpointFile reports whether current is still the file that was hashed.
func sameCheckpointFile(current, hashed os.FileInfo) bool {
	return os.SameFile(current, hashed) && current.Size() == hashed.Size() && current.ModTime().Equal(hashed.ModTime())
}

// renameFailure is Toast's log text for the same failure, which the conformance
// suite checks.
const renameFailure = "Renaming temporary dump file"

// publishCheckpointFile replaces outPath with the synced file at tempPath. The
// rename is atomic, so outPath is always one whole checkpoint or the other. An
// error after the rename means that a power loss may still bring back the old
// one.
func publishCheckpointFile(outPath, tempPath string, fs checkpointIO) error {
	if err := fs.rename(tempPath, outPath); err != nil {
		return fmt.Errorf("%s (%s): %w", renameFailure, tempPath, err)
	}
	isolationprobe.Pause(isolationprobe.CheckpointDatabaseRenamed, outPath, tempPath)
	if err := fs.syncDirectory(outPath); err != nil {
		return fmt.Errorf("sync the directory of the published checkpoint: %w", err)
	}
	return nil
}

// Barn once published a database together with a file of WAIF identities, and
// kept a journal and a saved copy of both while it replaced them. The rest of
// this file finishes such a publication that was interrupted.
const (
	checkpointJournalSuffix    = ".publication"
	legacyWaifIdentitiesSuffix = ".waifids"
)

type checkpointDigest struct {
	Database   [sha256.Size]byte
	Sidecar    [sha256.Size]byte
	HasSidecar bool
}

type checkpointJournal struct {
	Version    int
	Generation string
	Next       checkpointDigest
	Previous   *checkpointDigest `json:",omitempty"`
}

func readCheckpointJournal(outPath string) (checkpointJournal, string, error) {
	var journal checkpointJournal
	path := outPath + checkpointJournalSuffix
	info, err := os.Lstat(path)
	if err != nil {
		return journal, "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return journal, "", fmt.Errorf("invalid checkpoint publication journal")
	}
	file, err := os.Open(path)
	if err != nil {
		return journal, "", err
	}
	defer func() { _ = file.Close() }()
	decoder := json.NewDecoder(io.LimitReader(file, 4097))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&journal); err != nil {
		return journal, "", err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return journal, "", fmt.Errorf("trailing checkpoint publication journal data")
	}
	if journal.Version != 1 || !journal.Next.HasSidecar || journal.Generation != filepath.Base(journal.Generation) ||
		!strings.HasPrefix(journal.Generation, filepath.Base(outPath)+".recovery-") {
		return journal, "", fmt.Errorf("invalid checkpoint publication journal fields")
	}
	generation := filepath.Join(filepath.Dir(outPath), journal.Generation)
	info, err = os.Lstat(generation)
	if err != nil {
		return journal, "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return journal, "", fmt.Errorf("invalid checkpoint recovery directory")
	}
	return journal, generation, nil
}

// recoverPublication finishes the publication a journal beside outPath
// describes, and does nothing without one. The identities file is kept in step
// although Barn no longer reads it: the older Barn must be able to load what is
// here if its commit log still has to be applied. The caller holds the output's
// publication lock.
func recoverPublication(outPath string, fs checkpointIO) error {
	if _, err := os.Lstat(outPath + checkpointJournalSuffix); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	journal, generation, err := readCheckpointJournal(outPath)
	if err != nil {
		return fmt.Errorf("read checkpoint publication journal: %w", err)
	}
	next := filepath.Join(generation, "next")
	err = errors.Join(
		checkSavedMember(next, outPath, journal.Next.Database),
		checkSavedMember(next+legacyWaifIdentitiesSuffix, outPath+legacyWaifIdentitiesSuffix, journal.Next.Sidecar))
	if err == nil {
		err = installSavedMember(next, outPath, journal.Next.Database, fs)
	}
	if err == nil {
		err = installSavedMember(next+legacyWaifIdentitiesSuffix, outPath+legacyWaifIdentitiesSuffix, journal.Next.Sidecar, fs)
	}
	if err == nil {
		err = fs.syncDirectory(outPath)
	}
	if err == nil {
		err = os.Remove(outPath + checkpointJournalSuffix)
	}
	if err == nil {
		err = fs.syncDirectory(outPath)
	}
	if err == nil {
		err = os.RemoveAll(generation)
	}
	if err != nil {
		return fmt.Errorf("recover checkpoint (saved files %s): %w", generation, err)
	}
	return nil
}

func hasDigest(path string, want [sha256.Size]byte) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("checkpoint member is not a regular file: %s", path)
	}
	digest, err := DatabaseDigest(path)
	return digest == want, err
}

// checkSavedMember returns an error unless out or saved is the file with digest.
func checkSavedMember(saved, out string, digest [sha256.Size]byte) error {
	if same, err := hasDigest(out, digest); err == nil && same {
		return nil
	}
	same, err := hasDigest(saved, digest)
	if err == nil && !same {
		err = fmt.Errorf("checkpoint digest mismatch: %s", saved)
	}
	return err
}

func installSavedMember(saved, out string, digest [sha256.Size]byte, fs checkpointIO) error {
	if same, err := hasDigest(out, digest); err == nil && same {
		return nil
	}
	return fs.rename(saved, out)
}

// RecoverCheckpoint finishes a publication that an older Barn was interrupted
// in. Without a journal it changes nothing.
func RecoverCheckpoint(path string) error {
	release, err := lockCheckpointWriter(path)
	if err != nil {
		return err
	}
	defer release()
	return recoverPublication(path, checkpointIO{renameCheckpointFile, syncParentDirectory})
}
