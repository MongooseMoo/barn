//go:build !unix

package builtins

import (
	"io"
	"os"
)

// drainPipe has nothing to do where pipes have no read deadline: their reader
// runs to the end of the pipe or until it is closed.
func drainPipe(io.Writer, *os.File) {}
