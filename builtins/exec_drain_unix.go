//go:build unix

package builtins

import (
	"io"
	"os"
	"syscall"
)

// drainPipe copies what a nonblocking pipe holds now, without waiting for more.
func drainPipe(out io.Writer, pipe *os.File) {
	conn, err := pipe.SyscallConn()
	if err != nil {
		return
	}
	buf := make([]byte, 4096)
	for {
		n := 0
		if err := conn.Read(func(fd uintptr) bool {
			for {
				n, err = syscall.Read(int(fd), buf)
				if err != syscall.EINTR {
					return true
				}
			}
		}); err != nil || n <= 0 {
			return
		}
		if _, err := out.Write(buf[:n]); err != nil {
			return
		}
	}
}
