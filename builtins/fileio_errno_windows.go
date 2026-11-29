//go:build windows

package builtins

import (
	"errors"
	"io/fs"
	"syscall"

	"golang.org/x/sys/windows"
)

// errnoStrerror returns the glibc strerror(errno) text Toast's FileIO errors
// carry on Linux (src/fileio.cc:245-255) for the Windows error that stands for
// the same failure. Codes without a POSIX counterpart keep Windows' own text.
func errnoStrerror(errno syscall.Errno) string {
	switch errno {
	case windows.ERROR_DIRECTORY:
		return "Not a directory"
	case windows.ERROR_DIR_NOT_EMPTY, syscall.ENOTEMPTY:
		return "Directory not empty"
	case syscall.EISDIR:
		return "Is a directory"
	case windows.ERROR_NEGATIVE_SEEK, windows.ERROR_INVALID_PARAMETER, windows.ERROR_INVALID_NAME, windows.ERROR_BAD_PATHNAME, syscall.EINVAL:
		return "Invalid argument"
	case windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL, syscall.ENOSPC:
		return "No space left on device"
	case windows.ERROR_TOO_MANY_OPEN_FILES, syscall.EMFILE:
		return "Too many open files"
	case windows.ERROR_INVALID_HANDLE, syscall.EBADF:
		return "Bad file descriptor"
	case windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, syscall.EBUSY:
		return "Device or resource busy"
	case windows.ERROR_NOT_SAME_DEVICE, syscall.EXDEV:
		return "Invalid cross-device link"
	case windows.ERROR_WRITE_PROTECT, syscall.EROFS:
		return "Read-only file system"
	case windows.ERROR_FILENAME_EXCED_RANGE, syscall.ENAMETOOLONG:
		return "File name too long"
	}
	// On Windows syscall.ENOTDIR is ERROR_PATH_NOT_FOUND, a missing path, so it
	// is left to fs.ErrNotExist here.
	switch {
	case errors.Is(errno, fs.ErrNotExist):
		return "No such file or directory"
	case errors.Is(errno, fs.ErrExist):
		return "File exists"
	case errors.Is(errno, fs.ErrPermission):
		return "Permission denied"
	}
	return errno.Error()
}
