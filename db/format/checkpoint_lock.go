package format

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const checkpointLockSuffix = ".lock"

type checkpointPathLock struct {
	mu    sync.Mutex
	users int
}

var checkpointPathLocks = struct {
	sync.Mutex
	paths map[string]*checkpointPathLock
}{paths: make(map[string]*checkpointPathLock)}

// Entries exist only while a writer, loader, or recovery operation uses a path.
// Distinct ordinary and panic checkpoint paths retain independent ownership.
func lockCheckpointPath(path string) (func(), error) {
	key, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	checkpointPathLocks.Lock()
	entry := checkpointPathLocks.paths[key]
	if entry == nil {
		entry = &checkpointPathLock{}
		checkpointPathLocks.paths[key] = entry
	}
	entry.users++
	checkpointPathLocks.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		checkpointPathLocks.Lock()
		entry.users--
		if entry.users == 0 {
			delete(checkpointPathLocks.paths, key)
		}
		checkpointPathLocks.Unlock()
	}, nil
}

func lockCheckpointWriter(path string) (func(), error) {
	releasePath, err := lockCheckpointPath(path)
	if err != nil {
		return nil, err
	}
	releaseFile, err := openCheckpointFileLock(path, true)
	if err != nil {
		releasePath()
		return nil, err
	}
	return func() {
		releaseFile()
		releasePath()
	}, nil
}

// The lock file stays beside the checkpoint. Removing it would let a new
// process lock a different file from one another process still has open.
func openCheckpointFileLock(path string, exclusive bool) (func(), error) {
	lockPath := path + checkpointLockSuffix
	flags := os.O_RDONLY
	if exclusive {
		if !checkpointFileLockSupported {
			return nil, fmt.Errorf("lock checkpoint %s: %w", lockPath, errors.ErrUnsupported)
		}
		flags = os.O_RDWR | os.O_CREATE
	}
	file, err := os.OpenFile(lockPath, flags, 0666)
	if !exclusive && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open checkpoint lock: %w", err)
	}
	if err := lockCheckpointFile(file, exclusive); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock checkpoint %s: %w", lockPath, err)
	}
	return func() {
		unlockCheckpointFile(file)
		_ = file.Close()
	}, nil
}
