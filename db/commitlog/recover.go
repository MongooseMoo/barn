package commitlog

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/db/format"
)

// Recovered says what Recover did.
type Recovered struct {
	Groups int
	// Until is the moment the database is now at, or zero if no group was applied.
	Until time.Time
	// Damaged are the numbers of the files of a damaged log. They stay until a
	// checkpoint holds what was recovered: SetAside.
	Damaged []int64
}

// SetAside renames the log files a start from a damaged log left, once a
// checkpoint holds what could be recovered from them.
func SetAside(path string, options config.CommitLogOptions, damaged []int64) error {
	return setAllAside(Directory(path, options), damaged)
}

// DamageError reports a log that cannot be read to its end.
type DamageError struct {
	Until time.Time // the last change that can still be recovered, or zero
	Err   error
}

func (e *DamageError) Error() string {
	until := "nothing after the checkpoint can be recovered"
	if !e.Until.IsZero() {
		until = "changes up to " + e.Until.Format(time.RFC3339Nano) + " can be recovered"
	}
	return fmt.Sprintf("the commit log is damaged: %v; %s, the rest is lost; set COMMIT_LOG_IGNORE_DAMAGE = 1 to start with that", e.Err, until)
}

func (e *DamageError) Unwrap() error { return e.Err }

// Recover brings database, loaded from path, up to the last change its log
// holds. A log of another database is set aside, not used and not deleted. On a
// DamageError the database must not be used.
func Recover(path string, options config.CommitLogOptions, database *format.Database) (Recovered, error) {
	var done Recovered
	dir := Directory(path, options)
	numbers, err := listFiles(dir)
	if err != nil || len(numbers) == 0 {
		return done, err
	}
	digest, err := format.DatabaseDigest(path)
	if err != nil {
		return done, err
	}
	replayed, err := replay(path, dir, numbers, digest[:], database)
	var damage *DamageError
	if !errors.As(err, &damage) {
		return replayed, err
	}
	if !options.IgnoreDamage {
		return done, err
	}
	slog.Error("starting from a damaged commit log, as COMMIT_LOG_IGNORE_DAMAGE asks", slog.Any("err", damage.Err),
		slog.Time("recovered_until", damage.Until))
	replayed.Damaged = numbers
	return replayed, nil
}

func setAllAside(dir string, numbers []int64) error {
	for _, number := range numbers {
		if err := setAside(filePath(dir, number)); err != nil {
			return err
		}
	}
	return nil
}

// replay applies the files that follow the checkpoint with this digest. After
// damage the database holds the changes before it.
func replay(path, dir string, numbers []int64, digest []byte, database *format.Database) (done Recovered, err error) {
	files := make(map[int64]*file)
	defer func() {
		for _, f := range files {
			err = errors.Join(err, f.close())
		}
	}()
	unreadable := make(map[int64]error)
	var damaged error
	var first *file
	for _, number := range numbers {
		f, err := openFile(dir, number)
		if err != nil {
			if errors.Is(err, errFormat) {
				return done, err
			}
			unreadable[number] = err
			if !errors.Is(err, errUnfinished) {
				damaged = errors.Join(damaged, err)
			}
			continue
		}
		files[number] = f
		if bytes.Equal(f.head.checkpoint, digest) {
			first = f
		}
	}
	if first == nil {
		if damaged != nil {
			// One of the damaged files may be the log of this database.
			return done, &DamageError{Err: damaged}
		}
		if next, err := format.DatabaseDigest(path + ".new"); err == nil {
			for _, f := range files {
				if bytes.Equal(f.head.checkpoint, next[:]) {
					return done, fmt.Errorf("the commit log in %s follows the newer database %s.new; move that to %s, or remove the log to go back to the older one", dir, path, path)
				}
			}
		}
		slog.Warn("the commit log belongs to another database; it is not used", slog.String("dir", dir))
		for number, f := range files {
			delete(files, number)
			if err := f.close(); err != nil {
				return done, err
			}
		}
		return done, setAllAside(dir, numbers)
	}

	log, err := format.NewLogReplay(database, first.head.identities)
	if err != nil {
		return done, err
	}
	stop := func(cause error) error {
		if err := log.Finish(); err != nil {
			return err
		}
		return &DamageError{Until: done.Until, Err: cause}
	}
	for f := first; ; {
		if err := log.StartFile(); err != nil {
			return done, err
		}
		if err := f.groups(func(at time.Time, text []byte) error {
			if err := log.Apply(text); err != nil {
				return err
			}
			done.Groups++
			done.Until = at
			return nil
		}); err != nil {
			var unusable *applyError
			if errors.As(err, &unusable) {
				return done, err
			}
			return done, stop(err)
		}
		next, err := follower(numbers, files, unreadable, f)
		if err != nil {
			return done, stop(err)
		}
		if next == nil {
			return done, log.Finish()
		}
		if next.head.after != f.last || !bytes.Equal(next.head.sum, f.sum) {
			return done, stop(fmt.Errorf("the end of %s is missing: its last group is %d, and %s goes on from %d",
				filepath.Base(f.path), f.last, filepath.Base(next.path), next.head.after))
		}
		f = next
	}
}

// follower returns the file that goes on from f, or nil when f is the last.
func follower(numbers []int64, files map[int64]*file, unreadable map[int64]error, f *file) (*file, error) {
	for _, number := range numbers {
		if number <= f.head.number {
			continue
		}
		next := files[number]
		if next == nil {
			// A crash can interrupt the making of a file, which then has no
			// groups.
			if err := unreadable[number]; !errors.Is(err, errUnfinished) {
				return nil, err
			}
			continue
		}
		if next.head.run == f.head.run && next.head.follows == f.head.number {
			return next, nil
		}
		// The server gave up on f and went on in a new file that is of no use
		// without its checkpoint.
		return nil, nil
	}
	return nil, nil
}

// Remove deletes the log of the database at path, whose changes a checkpoint
// now holds.
func Remove(path string, options config.CommitLogOptions) error {
	dir := Directory(path, options)
	numbers, err := listFiles(dir)
	if err != nil || len(numbers) == 0 {
		return err
	}
	for _, number := range numbers {
		err = errors.Join(err, removeFile(filePath(dir, number)))
	}
	return errors.Join(err, syncDirectory(dir))
}
