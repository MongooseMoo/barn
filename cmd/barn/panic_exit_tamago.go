//go:build tamago

package main

import "os"

// Bare metal has no process to replace and no signal status for a supervisor
// to read. Exit with the shell-level SIGABRT status the POSIX fallback uses;
// the board package decides what exiting means (halt or reset).
func terminatePanicShutdown() {
	os.Exit(128 + 6)
}
