package commitlog

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/types"
)

const (
	fileSuffix   = ".sqlite"
	unusedSuffix = ".unused"
	// fileFormat 1 left the identities of the WAIFs to a file beside the database.
	fileFormat = 2
)

// errUnfinished reports a file the server stopped making before it held anything.
var errUnfinished = errors.New("empty commit log file")

// errFormat reports a whole file that this Barn cannot read and another can.
var errFormat = errors.New("the commit log was written by another version of Barn; start that version on this database and shut it down, which saves everything in the database, or remove the log to lose what it holds")

// A log is a chain of files. Each starts at the moment of a checkpoint and
// follows the file before it, unless that one could not be finished.
type fileHeader struct {
	number int64
	run    string // the server process that wrote it
	// after is the number of the group before the file's first, and sum that
	// group's checksum. follows is the file that has it, or 0.
	follows, after int64
	sum            []byte
	// checkpoint is the SHA-256 of the checkpoint the file starts at, once that
	// is written, and identities are those of the things in it.
	checkpoint []byte
	identities format.Identities
}

// file is an open log file.
type file struct {
	path string
	db   *sql.DB
	conn *sql.Conn
	head fileHeader
	last int64 // the last group's number and checksum
	sum  []byte
	// damage is why the file has fewer groups than were written, or nil.
	damage  error
	scratch string // the directory of the copy that is read instead, or empty
}

func filePath(dir string, number int64) string {
	return filepath.Join(dir, fmt.Sprintf("%08d%s", number, fileSuffix))
}

// listFiles returns the numbers of the log files in dir, lowest first.
func listFiles(dir string) ([]int64, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var numbers []int64
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), fileSuffix)
		if number, err := strconv.ParseInt(name, 10, 64); ok && err == nil {
			numbers = append(numbers, number)
		}
	}
	slices.Sort(numbers)
	return numbers, nil
}

func openDatabase(path string) (*sql.DB, *sql.Conn, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		return nil, nil, errors.Join(err, db.Close())
	}
	return db, conn, nil
}

func (f *file) exec(query string, args ...any) error {
	_, err := f.conn.ExecContext(context.Background(), query, args...)
	return err
}

func (f *file) close() error {
	err := errors.Join(f.conn.Close(), f.db.Close())
	if f.scratch != "" {
		err = errors.Join(err, os.RemoveAll(f.scratch))
	}
	return err
}

func copyFile(from, to string) (err error) {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	target, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source)
	return errors.Join(err, target.Close())
}

// createFile makes a log file and syncs it.
func createFile(dir string, head fileHeader) (_ *file, err error) {
	path := filePath(dir, head.number)
	if _, err := os.Lstat(path); err == nil {
		return nil, fmt.Errorf("commit log file %s already exists", path)
	}
	db, conn, err := openDatabase(path)
	if err != nil {
		return nil, err
	}
	f := &file{path: path, db: db, conn: conn, head: head, last: head.after, sum: head.sum}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.close())
		}
	}()
	for _, statement := range []string{
		// Another process must not use the file, and none may share the WAL.
		"PRAGMA locking_mode = EXCLUSIVE",
		"PRAGMA page_size = 16384",
		"PRAGMA journal_mode = WAL",
		// NORMAL would leave the last commits unsynced.
		"PRAGMA synchronous = FULL",
		"PRAGMA wal_autocheckpoint = 1024",
	} {
		if err := f.exec(statement); err != nil {
			return nil, fmt.Errorf("%s: %w", statement, err)
		}
	}
	if err := f.exec(`BEGIN;
CREATE TABLE file (format INTEGER, run TEXT, follows INTEGER, after INTEGER, sum BLOB, checkpoint BLOB, anonymous BLOB, waifs BLOB);
CREATE TABLE groups (number INTEGER PRIMARY KEY, clock INTEGER, time INTEGER, sum BLOB, text BLOB)`); err != nil {
		return nil, err
	}
	if err := f.exec("INSERT INTO file VALUES (?, ?, ?, ?, ?, NULL, NULL, NULL)", fileFormat, head.run, head.follows, head.after, head.sum); err != nil {
		return nil, err
	}
	if err := f.exec("COMMIT"); err != nil {
		return nil, err
	}
	return f, syncDirectory(dir)
}

// bind records which checkpoint the file starts at.
func (f *file) bind(checkpoint []byte, identities format.Identities) error {
	anonymous := make([]byte, 0, 16*len(identities.Anonymous))
	for number, id := range identities.Anonymous {
		anonymous = binary.BigEndian.AppendUint64(anonymous, uint64(number))
		anonymous = binary.BigEndian.AppendUint64(anonymous, uint64(id))
	}
	waifs := make([]byte, 0, types.WaifIdentitySize*len(identities.Waifs))
	for _, identity := range identities.Waifs {
		waifs = identity.AppendBytes(waifs)
	}
	f.head.checkpoint, f.head.identities = checkpoint, identities
	return f.exec("UPDATE file SET checkpoint = ?, anonymous = ?, waifs = ?", checkpoint, anonymous, waifs)
}

func groupSum(previous []byte, number int64, clock uint64, at int64, text []byte) []byte {
	hash := sha256.New()
	hash.Write(previous)
	var fields [24]byte
	binary.BigEndian.PutUint64(fields[:], uint64(number))
	binary.BigEndian.PutUint64(fields[8:], clock)
	binary.BigEndian.PutUint64(fields[16:], uint64(at))
	hash.Write(fields[:])
	hash.Write(text)
	return hash.Sum(nil)
}

// append writes one group and returns when it is on disk.
func (f *file) append(clock uint64, at time.Time, text []byte) error {
	number := f.last + 1
	sum := groupSum(f.sum, number, clock, at.UnixNano(), text)
	if err := f.exec("INSERT INTO groups VALUES (?, ?, ?, ?, ?)", number, int64(clock), at.UnixNano(), sum, text); err != nil {
		return err
	}
	f.last, f.sum = number, sum
	return nil
}

// openFile opens a log file to read it. Opening finishes what SQLite was doing
// when the server stopped.
func openFile(dir string, number int64) (_ *file, err error) {
	path := filePath(dir, number)
	readable := path
	scratch := ""
	damage := checkWAL(path)
	if damage != nil {
		// SQLite cuts a damaged WAL file short when it closes it, and the next
		// start would see an undamaged log. It gets a copy.
		if scratch, err = os.MkdirTemp("", "barn-commit-log-"); err != nil {
			return nil, errors.Join(damage, err)
		}
		readable = filepath.Join(scratch, "copy"+fileSuffix)
		for _, suffix := range []string{"", "-wal"} {
			if err := copyFile(path+suffix, readable+suffix); err != nil {
				return nil, errors.Join(damage, err, os.RemoveAll(scratch))
			}
		}
	}
	db, conn, err := openDatabase(readable)
	if err != nil {
		return nil, err
	}
	f := &file{path: path, db: db, conn: conn, damage: damage, scratch: scratch}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.close())
			if damage != nil && !errors.Is(err, errFormat) {
				err = damage
			}
		}
	}()
	if err := f.exec("PRAGMA locking_mode = EXCLUSIVE"); err != nil {
		return nil, err
	}
	f.head.number = number
	var tables int
	if err := conn.QueryRowContext(context.Background(), "SELECT count(*) FROM sqlite_master").Scan(&tables); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if tables == 0 {
		return nil, fmt.Errorf("%s: %w", path, errUnfinished)
	}
	var version int
	if err := conn.QueryRowContext(context.Background(), "SELECT format FROM file").Scan(&version); err != nil {
		return nil, fmt.Errorf("read the format of %s: %w", path, err)
	}
	if version != fileFormat {
		return nil, fmt.Errorf("%s has format %d, not %d: %w", path, version, fileFormat, errFormat)
	}
	var anonymous, waifs []byte
	row := conn.QueryRowContext(context.Background(), "SELECT run, follows, after, sum, checkpoint, anonymous, waifs FROM file")
	if err := row.Scan(&f.head.run, &f.head.follows, &f.head.after, &f.head.sum, &f.head.checkpoint, &anonymous, &waifs); err != nil {
		return nil, fmt.Errorf("read the header of %s: %w", path, err)
	}
	if len(anonymous)%16 != 0 || len(waifs)%types.WaifIdentitySize != 0 {
		return nil, fmt.Errorf("the identities in %s are cut short", path)
	}
	f.head.identities.Anonymous = make(map[types.ObjID]types.ObjID, len(anonymous)/16)
	for ; len(anonymous) != 0; anonymous = anonymous[16:] {
		f.head.identities.Anonymous[types.ObjID(binary.BigEndian.Uint64(anonymous))] = types.ObjID(binary.BigEndian.Uint64(anonymous[8:]))
	}
	for ; len(waifs) != 0; waifs = waifs[types.WaifIdentitySize:] {
		f.head.identities.Waifs = append(f.head.identities.Waifs, types.WaifIdentityFromBytes([types.WaifIdentitySize]byte(waifs)))
	}
	f.last, f.sum = f.head.after, f.head.sum
	return f, nil
}

// applyError reports a group that was read as it was written and still cannot be
// applied, which is a defect in Barn. It leaves the database half changed.
type applyError struct{ error }

func (e *applyError) Unwrap() error { return e.error }

// groups calls apply for each group in order. It checks that none is missing
// and none has changed since it was written.
func (f *file) groups(apply func(at time.Time, text []byte) error) error {
	rows, err := f.conn.QueryContext(context.Background(), "SELECT number, clock, time, sum, text FROM groups ORDER BY number")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var number, clock, at int64
		var sum []byte
		var text sql.RawBytes
		if err := rows.Scan(&number, &clock, &at, &sum, &text); err != nil {
			return err
		}
		if number != f.last+1 {
			return fmt.Errorf("group %d of %s is missing", f.last+1, f.path)
		}
		if want := groupSum(f.sum, number, uint64(clock), at, text); !slices.Equal(sum, want) {
			return fmt.Errorf("group %d of %s has checksum %s, not %s", number, f.path, hex.EncodeToString(want), hex.EncodeToString(sum))
		}
		if err := apply(time.Unix(0, at), text); err != nil {
			return &applyError{fmt.Errorf("group %d of %s is whole but cannot be applied: %w", number, f.path, err)}
		}
		f.last, f.sum = number, sum
	}
	return cmp.Or(rows.Err(), f.damage)
}

// removeFile deletes a log file and what SQLite keeps beside it. The database
// goes first: a WAL file without one is ignored, while a database without its
// WAL file would look like a shorter log.
func removeFile(path string) error {
	var failed error
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// setAside renames a log file so that it is kept but never read again.
func setAside(path string) error {
	// Numbers start again at 1 when no file is left, so the name can be taken.
	free := strings.TrimSuffix(path, fileSuffix) + unusedSuffix
	for n := 2; ; n++ {
		if _, err := os.Lstat(free + fileSuffix); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return err
		}
		free = fmt.Sprintf("%s%s-%d", strings.TrimSuffix(path, fileSuffix), unusedSuffix, n)
	}
	for _, suffix := range []string{"-wal", "-shm", ""} {
		target := free + fileSuffix + suffix
		if err := os.Rename(path+suffix, target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
