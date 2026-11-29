//go:build !linux && !windows

package builtins

import "os"

// fileAccessChangeTimes falls back to the modification time where Barn does
// not read the platform's stat layout.
func fileAccessChangeTimes(st os.FileInfo) (atime, ctime int64) {
	return st.ModTime().Unix(), st.ModTime().Unix()
}

// fileBlockSize is 0 where Barn does not read st_blksize, so a stdio buffer
// is BUFSIZ.
func fileBlockSize(os.FileInfo) int64 { return 0 }
