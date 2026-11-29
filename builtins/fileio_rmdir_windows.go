//go:build windows

package builtins

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// fileRmdir is rmdir(2) semantics on Windows: only a real directory is
// removed. RemoveDirectory would also remove a directory symbolic link,
// which rmdir(2) refuses with ENOTDIR; ERROR_DIRECTORY reports that here.
func fileRmdir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return &os.PathError{Op: "rmdir", Path: path, Err: windows.ERROR_DIRECTORY}
	}
	return syscall.Rmdir(path)
}
