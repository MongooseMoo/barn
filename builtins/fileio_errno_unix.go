//go:build !windows

package builtins

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
)

// errnoStrerror returns glibc's strerror(errno) text, which Toast's
// file_raise_errno puts in a FileIO error (src/fileio.cc:245-255). Go's errno
// table is glibc's with the first letter lower-cased; Go spells the numbers
// glibc has no text for "errno N", where glibc says "Unknown error N". Go has
// no text for Linux's EHWPOISON (133).
func errnoStrerror(errno syscall.Errno) string {
	if runtime.GOOS == "linux" && errno == 133 {
		return "Memory page has hardware error"
	}
	text := errno.Error()
	if text == "" || strings.HasPrefix(text, "errno ") {
		return fmt.Sprintf("Unknown error %d", int(errno))
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
