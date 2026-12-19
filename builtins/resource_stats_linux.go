//go:build linux

package builtins

import (
	"bytes"
	"fmt"
	"strconv"
	"syscall"
)

// readProcessUsage follows Toast's bf_usage: load averages come from
// sysinfo() and rusage from getrusage(); a failed call leaves its fields 0.
func readProcessUsage() processUsage {
	var stats processUsage
	var info syscall.Sysinfo_t
	if syscall.Sysinfo(&info) == nil {
		for i := range stats.loadAverage {
			stats.loadAverage[i] = int64(info.Loads[i])
		}
	}
	var r syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &r) == nil {
		seconds := func(v syscall.Timeval) float64 { return float64(v.Sec) + float64(v.Usec)/1e6 }
		stats.userSeconds, stats.systemSeconds = seconds(r.Utime), seconds(r.Stime)
		stats.minorFaults, stats.majorFaults = r.Minflt, r.Majflt
		stats.inputBlocks, stats.outputBlocks = r.Inblock, r.Oublock
		stats.voluntarySwitches, stats.involuntarySwitches = r.Nvcsw, r.Nivcsw
		stats.signals = r.Nsignals
	}
	return stats
}

// ProcessCPUSeconds returns process user and system CPU time for diagnostics.
func ProcessCPUSeconds() float64 {
	u := readProcessUsage()
	return u.userSeconds + u.systemSeconds
}

// readProcessMemory follows Toast's bf_memory_usage: open /proc/self/statm
// (E_FILE when it cannot be opened) and read its seven fields (E_NACC unless
// all seven parse). The file is read with raw open/read/close into one
// buffer, as stdio does for Toast; fmt.Fscan on a bare *os.File issued one
// read(2) per byte, and os.File adds an fstat and allocations per call.
func readProcessMemory() (processMemory, error) {
	fd, err := syscall.Open("/proc/self/statm", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return processMemory{}, fmt.Errorf("%w: %v", errProcessMemoryUnreadable, err)
	}
	defer func() { _ = syscall.Close(fd) }()
	var buf [256]byte
	n := 0
	for n < len(buf) {
		read, err := syscall.Read(fd, buf[n:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return processMemory{}, fmt.Errorf("%w: %v", errProcessMemoryMalformed, err)
		}
		if read <= 0 {
			break
		}
		n += read
	}
	return parseStatm(buf[:n])
}

// parseStatm reads statm's size, resident, shared, text, lib, data and dt
// page counts; memory_usage() reports all but lib and dt.
func parseStatm(data []byte) (processMemory, error) {
	var fields [7]int64
	rest := data
	for i := range fields {
		rest = bytes.TrimLeft(rest, " \t\n")
		end := bytes.IndexAny(rest, " \t\n")
		if end < 0 {
			end = len(rest)
		}
		value, err := strconv.ParseInt(string(rest[:end]), 10, 64)
		if err != nil {
			return processMemory{}, fmt.Errorf("%w: field %d: %v", errProcessMemoryMalformed, i+1, err)
		}
		fields[i] = value
		rest = rest[end:]
	}
	return processMemory{total: fields[0], resident: fields[1], shared: fields[2], text: fields[3], data: fields[5]}, nil
}
