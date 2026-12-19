//go:build tamago

package main

// The bare-metal build targets QEMU's microvm machine: TamaGo's board package
// initializes the processors, interrupt controllers, clock and serial console
// on import.
import _ "github.com/usbarmory/tamago/board/qemu/microvm"
