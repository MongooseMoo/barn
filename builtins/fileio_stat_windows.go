//go:build windows

package builtins

import (
	"os"
	"syscall"
)

// fileAccessChangeTimes returns the access time and, as the C runtime's
// st_ctime does on Windows, the creation time.
func fileAccessChangeTimes(st os.FileInfo) (atime, ctime int64) {
	if sys, ok := st.Sys().(*syscall.Win32FileAttributeData); ok {
		return sys.LastAccessTime.Nanoseconds() / 1e9, sys.CreationTime.Nanoseconds() / 1e9
	}
	return st.ModTime().Unix(), st.ModTime().Unix()
}

// fileBlockSize is 0: Windows has no st_blksize, so a stdio buffer is BUFSIZ.
func fileBlockSize(os.FileInfo) int64 { return 0 }
