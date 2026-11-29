//go:build !linux && !windows

package builtins

import "os"

// fileAccessChangeTimes falls back to the modification time where Barn does
// not read the platform's stat layout.
func fileAccessChangeTimes(st os.FileInfo) (atime, ctime int64) {
	return st.ModTime().Unix(), st.ModTime().Unix()
}
