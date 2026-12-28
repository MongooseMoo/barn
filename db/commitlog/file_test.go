package commitlog

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeGroups makes a log file with n groups and copies it, WAL file and all,
// as a crash would leave it.
func writeGroups(t *testing.T, n, size int) (dir string) {
	t.Helper()
	live := t.TempDir()
	f, err := createFile(live, fileHeader{number: 1, run: "r"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.close(); err != nil {
			t.Error(err)
		}
	}()
	for i := range n {
		if err := f.append(uint64(i+1), time.Unix(int64(i), 0), bytes.Repeat([]byte{byte('a' + i%26)}, size)); err != nil {
			t.Fatal(err)
		}
	}
	dir = t.TempDir()
	for _, suffix := range []string{"", "-wal"} {
		text, err := os.ReadFile(f.path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filePath(dir, 1)+suffix, text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func readGroups(dir string) (n int, err error) {
	f, err := openFile(dir, 1)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.close()) }()
	err = f.groups(func(at time.Time, text []byte) error {
		if at.Unix() != int64(n) || text[0] != byte('a'+n%26) {
			return fmt.Errorf("group %d has the wrong content", n)
		}
		n++
		return nil
	})
	return n, err
}

type walFrame struct {
	offset int
	commit bool
}

func walFrames(t *testing.T, path string) (wal []byte, frames []walFrame) {
	t.Helper()
	wal, err := os.ReadFile(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	size := 24 + int(binary.BigEndian.Uint32(wal[8:]))
	for at := 32; at+size <= len(wal); at += size {
		frames = append(frames, walFrame{at, binary.BigEndian.Uint32(wal[at+4:]) != 0})
	}
	return wal, frames
}

// A power cut can leave any part of the last transaction. Cutting the WAL
// anywhere gives whole groups up to there, never an error or a partial one.
func TestLogFileCutAnywhere(t *testing.T) {
	const groups = 4
	source := writeGroups(t, groups, 20_000)
	path := filePath(source, 1)
	wal, frames := walFrames(t, path)
	database, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	commits := 0
	for _, frame := range frames {
		if frame.commit {
			commits++
		}
	}
	before := commits - groups // the transactions that make the tables
	last := -1
	for i, frame := range frames {
		for _, extra := range []int{0, 7, 24, 5000} {
			dir := t.TempDir()
			if err := os.WriteFile(filePath(dir, 1), database, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filePath(dir, 1)+"-wal", wal[:min(frame.offset+extra, len(wal))], 0o600); err != nil {
				t.Fatal(err)
			}
			want := -before
			for _, earlier := range frames[:i] {
				if earlier.commit {
					want++
				}
			}
			got, err := readGroups(dir)
			if want < 0 {
				if !errors.Is(err, errUnfinished) {
					t.Errorf("cut in frame %d: %v, want an unfinished file", i, err)
				}
				continue
			}
			if err != nil || got != want {
				t.Errorf("cut in frame %d: %d groups, %v; want %d", i, got, err, want)
			}
			last = got
		}
	}
	if last != groups-1 {
		t.Errorf("the last cut kept %d groups", last)
	}
}

// Damage to a group that was on disk is an error, except in the last
// transaction, which looks as if its sync had never ended.
func TestLogFileDamage(t *testing.T) {
	const groups = 4
	source := writeGroups(t, groups, 20_000)
	wal, frames := walFrames(t, filePath(source, 1))
	database, err := os.ReadFile(filePath(source, 1))
	if err != nil {
		t.Fatal(err)
	}
	lastCommit := 0 // the frame that ends the transaction before the last
	for i, frame := range frames[:len(frames)-1] {
		if frame.commit {
			lastCommit = i
		}
	}
	for i, frame := range frames {
		for _, at := range []int{5, 9, 17, 30, 12_000} {
			dir := t.TempDir()
			damaged := bytes.Clone(wal)
			damaged[frame.offset+at] ^= 0x10
			if err := os.WriteFile(filePath(dir, 1), database, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filePath(dir, 1)+"-wal", damaged, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readGroups(dir)
			if i > lastCommit {
				if err != nil || got != groups-1 {
					t.Errorf("byte %d of frame %d, in the last transaction: %d groups, %v", at, i, got, err)
				}
			} else if err == nil {
				t.Errorf("byte %d of frame %d of %d: read %d groups without an error", at, i, len(frames), got)
			} else if got >= groups-1 {
				t.Errorf("byte %d of frame %d of %d: read %d groups past the damage", at, i, len(frames), got)
			}
		}
	}
}

// Groups SQLite has moved from the WAL to the database are covered by their own
// checksums.
func TestLogFileDamageInDatabase(t *testing.T) {
	live := t.TempDir()
	f, err := createFile(live, fileHeader{number: 1, run: "r"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		if err := f.append(uint64(i+1), time.Unix(int64(i), 0), bytes.Repeat([]byte{byte('a' + i)}, 40_000)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.close(); err != nil {
		t.Fatal(err)
	}
	if n, err := readGroups(live); n != 6 || err != nil {
		t.Fatalf("read %d groups, %v", n, err)
	}
	path := filepath.Join(live, "00000001.sqlite")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(text, bytes.Repeat([]byte("d"), 1000))
	if at < 0 {
		t.Fatal("no text of group 3 in the database")
	}
	text[at+500] = 'x'
	if err := os.WriteFile(path, text, 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := readGroups(live); n != 3 || err == nil {
		t.Errorf("read %d groups of a damaged file, %v; want 3 and an error", n, err)
	}
}
