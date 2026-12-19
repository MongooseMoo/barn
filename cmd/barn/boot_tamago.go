//go:build tamago

package main

import (
	"os"

	"github.com/MongooseMoo/barn/internal/baremetal"
)

// Bare metal has no process command line: the arguments and input files come
// from QEMU (see internal/baremetal).
func init() {
	os.Args = append(os.Args[:1:1], baremetal.Boot()...)
}
