//go:build windows

package builtins

import "os"

// fileRemove removes a file or an empty directory. Windows' DeleteFile does
// not report a directory as EISDIR, so remove(3)'s two steps are os.Remove's.
func fileRemove(path string) error {
	return os.Remove(path)
}
