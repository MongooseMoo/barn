//go:build !windows

package builtins

import "syscall"

// fileRmdir is rmdir(2).
func fileRmdir(path string) error { return syscall.Rmdir(path) }
