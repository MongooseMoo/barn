//go:build unix

package builtins

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// rmdirInRoot removes the empty directory path below root with rmdir(2)
// semantics, as Toast's file_rmdir does (src/fileio.cc:1362): a regular file
// or a symbolic link is refused with ENOTDIR and left in place. The parent is
// opened through root, so the confinement root gives other file builtins
// holds here too.
func rmdirInRoot(root *os.Root, path string) error {
	trimmed := strings.TrimRight(path, "/")
	parent, base := ".", path
	if i := strings.LastIndexByte(trimmed, '/'); i >= 0 {
		parent, base = path[:i+1], path[i+1:]
	}
	dir, err := root.Open(parent)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := unix.Unlinkat(int(dir.Fd()), base, unix.AT_REMOVEDIR); err != nil {
		return &os.PathError{Op: "rmdir", Path: path, Err: err}
	}
	return nil
}
