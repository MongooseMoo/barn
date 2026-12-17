//go:build !linux && !windows

package builtins

// Toast reads load averages with sysinfo() and memory from /proc/self/statm.
// Without them, usage() reports zeros and memory_usage() cannot open statm.
func readProcessUsage() processUsage { return processUsage{} }

// ProcessCPUSeconds signals that CPU accounting is unavailable.
func ProcessCPUSeconds() float64 { return 0 }

func readProcessMemory() (processMemory, error) {
	return processMemory{}, errProcessMemoryUnreadable
}
