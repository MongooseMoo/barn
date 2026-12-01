package format

import (
	"os"

	"golang.org/x/sys/windows"
)

const checkpointFileLockSupported = true

func lockCheckpointFile(file *os.File, exclusive bool) error {
	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	var offset windows.Overlapped
	return windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &offset)
}

func unlockCheckpointFile(file *os.File) {
	var offset windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &offset)
}
