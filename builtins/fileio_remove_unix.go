//go:build !windows

package builtins

import (
	"errors"
	"os"
	"syscall"
)

// fileRemove is glibc's remove(3): unlink, and rmdir only when unlink says
// the path is a directory. os.Remove always tries both and picks an error
// its own way.
func fileRemove(path string) error {
	err := syscall.Unlink(path)
	if err == nil {
		return nil
	}
	if !errors.Is(err, syscall.EISDIR) {
		return &os.PathError{Op: "unlink", Path: path, Err: err}
	}
	if err := syscall.Rmdir(path); err != nil {
		return &os.PathError{Op: "rmdir", Path: path, Err: err}
	}
	return nil
}
