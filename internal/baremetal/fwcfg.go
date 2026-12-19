//go:build tamago && amd64

package baremetal

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"runtime"
	"strings"
	"sync/atomic"
	"unsafe"
)

// QEMU's firmware configuration device on x86 I/O ports, as specified in
// QEMU's docs/specs/fw_cfg.rst.
const (
	fwCfgSelectorPort = 0x510
	fwCfgDataPort     = 0x511
	fwCfgDMAHighPort  = 0x514
	fwCfgDMALowPort   = 0x518

	fwCfgSignature   = 0x0000
	fwCfgID          = 0x0001
	fwCfgCmdlineSize = 0x0014
	fwCfgCmdlineData = 0x0015
	fwCfgFileDir     = 0x0019

	fwCfgFeatureDMA = 1 << 1

	fwCfgDMAError  = 0x01
	fwCfgDMARead   = 0x02
	fwCfgDMASelect = 0x08

	fwCfgFileEntrySize = 64
)

// defined in io_amd64.s
func outw(port uint16, val uint16)
func outl(port uint16, val uint32)
func inb(port uint16) uint8

// fwCfgFile is one entry of the fw_cfg file directory.
type fwCfgFile struct {
	name     string
	size     uint32
	selector uint16
}

// fwCfgDMAAccess is the device's DMA descriptor; every field is big-endian.
type fwCfgDMAAccess struct {
	control uint32
	length  uint32
	address uint64
}

func fwCfgSelect(key uint16) { outw(fwCfgSelectorPort, key) }

// fwCfgReadPort reads n bytes of the selected item through the data port.
func fwCfgReadPort(buf []byte) {
	for i := range buf {
		buf[i] = inb(fwCfgDataPort)
	}
}

func fwCfgPresent() bool {
	var sig [4]byte
	fwCfgSelect(fwCfgSignature)
	fwCfgReadPort(sig[:])
	return string(sig[:]) == "QEMU"
}

func fwCfgFeatures() uint32 {
	var id [4]byte
	fwCfgSelect(fwCfgID)
	fwCfgReadPort(id[:])
	return binary.LittleEndian.Uint32(id[:])
}

// fwCfgCmdline is the kernel command line QEMU was given with -append.
func fwCfgCmdline() string {
	var size [4]byte
	fwCfgSelect(fwCfgCmdlineSize)
	fwCfgReadPort(size[:])
	n := binary.LittleEndian.Uint32(size[:])
	if n == 0 {
		return ""
	}
	data := make([]byte, n)
	fwCfgSelect(fwCfgCmdlineData)
	fwCfgReadPort(data)
	return strings.TrimRight(string(data), "\x00")
}

func fwCfgFiles() []fwCfgFile {
	var count [4]byte
	fwCfgSelect(fwCfgFileDir)
	fwCfgReadPort(count[:])
	files := make([]fwCfgFile, binary.BigEndian.Uint32(count[:]))
	var entry [fwCfgFileEntrySize]byte
	for i := range files {
		fwCfgReadPort(entry[:])
		name := entry[8:]
		if end := strings.IndexByte(string(name), 0); end >= 0 {
			name = name[:end]
		}
		files[i] = fwCfgFile{
			size:     binary.BigEndian.Uint32(entry[0:4]),
			selector: binary.BigEndian.Uint16(entry[4:6]),
			name:     string(name),
		}
	}
	return files
}

// fwCfgRead returns a file's contents, through DMA when the device offers it:
// the data port moves one byte per I/O exit, too slow for a database.
func fwCfgRead(file fwCfgFile, dma bool) ([]byte, error) {
	buf := make([]byte, file.size)
	if file.size == 0 {
		return buf, nil
	}
	if !dma {
		fwCfgSelect(file.selector)
		fwCfgReadPort(buf)
		return buf, nil
	}
	// TamaGo maps memory one to one, so a heap address is the physical
	// address the device writes to; Go never moves heap objects.
	access := &fwCfgDMAAccess{
		control: bits.ReverseBytes32(uint32(file.selector)<<16 | fwCfgDMASelect | fwCfgDMARead),
		length:  bits.ReverseBytes32(file.size),
		address: bits.ReverseBytes64(uint64(uintptr(unsafe.Pointer(&buf[0])))),
	}
	descriptor := uint64(uintptr(unsafe.Pointer(access)))
	outl(fwCfgDMAHighPort, bits.ReverseBytes32(uint32(descriptor>>32)))
	outl(fwCfgDMALowPort, bits.ReverseBytes32(uint32(descriptor)))
	for {
		control := bits.ReverseBytes32(atomic.LoadUint32(&access.control))
		if control&fwCfgDMAError != 0 {
			return nil, fmt.Errorf("fw_cfg DMA read of %q failed", file.name)
		}
		if control == 0 {
			break
		}
	}
	runtime.KeepAlive(access)
	return buf, nil
}
