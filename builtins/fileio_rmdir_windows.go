//go:build windows

package builtins

import (
	"os"

	"golang.org/x/sys/windows"
)

// rmdirInRoot removes the empty directory path below root. Like Toast's
// rmdir(2) (src/fileio.cc:1362) it refuses anything that is not a directory,
// leaving it in place; os.Root.Remove alone would delete a regular file.
// ERROR_DIRECTORY is what RemoveDirectory reports for a file.
func rmdirInRoot(root *os.Root, path string) error {
	info, err := root.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &os.PathError{Op: "rmdir", Path: path, Err: windows.ERROR_DIRECTORY}
	}
	return root.Remove(path)
}
