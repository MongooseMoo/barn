//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package format

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

const checkpointFileLockSupported = true

func lockCheckpointFile(file *os.File, exclusive bool) error {
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	for {
		err := unix.Flock(int(file.Fd()), mode)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

func unlockCheckpointFile(file *os.File) {
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
