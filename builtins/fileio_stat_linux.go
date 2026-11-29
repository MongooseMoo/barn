//go:build linux

package builtins

import (
	"os"
	"syscall"
)

// fileAccessChangeTimes returns stat's st_atime and st_ctime, which Toast's
// file_last_access and file_last_change report.
func fileAccessChangeTimes(st os.FileInfo) (atime, ctime int64) {
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return sys.Atim.Sec, sys.Ctim.Sec
	}
	return st.ModTime().Unix(), st.ModTime().Unix()
}

// fileBlockSize is stat's st_blksize, which sizes a stdio buffer.
func fileBlockSize(st os.FileInfo) int64 {
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return int64(sys.Blksize)
	}
	return 0
}
