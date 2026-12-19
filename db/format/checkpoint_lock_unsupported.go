//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !tamago

package format

import (
	"errors"
	"os"
)

const checkpointFileLockSupported = false

func lockCheckpointFile(*os.File, bool) error {
	return errors.ErrUnsupported
}

func unlockCheckpointFile(*os.File) {}
