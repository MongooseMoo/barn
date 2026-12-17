package task

import (
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const threadCPUTime = true

// cpuTick is zero: Windows has no ITIMER_VIRTUAL adding a tick.
var cpuTick time.Duration

var getThreadTimes = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetThreadTimes")

type threadCPUClock uint32

func openThreadCPUClock() (threadCPUClock, error) {
	return threadCPUClock(windows.GetCurrentThreadId()), nil
}

// read is called at every 1,024-tick checkpoint, so it must not allocate.
// LazyProc.Call is //go:uintptrescapes and would move the four Filetimes to
// the heap on each call; syscall.SyscallN keeps them alive on the stack, as
// x/sys's generated wrappers do.
func (c threadCPUClock) read() (time.Duration, error) {
	thread := windows.CurrentThread()
	if uint32(c) != windows.GetCurrentThreadId() {
		// The active CPU interval keeps its owner bound to this thread ID.
		// A timer callback needs a real handle, scoped to this query.
		var err error
		thread, err = windows.OpenThread(windows.THREAD_QUERY_LIMITED_INFORMATION, false, uint32(c))
		if err != nil {
			return 0, err
		}
		defer func() { _ = windows.CloseHandle(thread) }()
	}
	return readThreadCPU(thread)
}

// Entry and exit always run on the owner. Only other samples (including
// CPUContext callbacks) need to look up and compare the current thread ID.
func (threadCPUClock) readOwner() (time.Duration, error) {
	return readThreadCPU(windows.CurrentThread())
}

func readThreadCPU(thread windows.Handle) (time.Duration, error) {
	var created, exited, kernel, user windows.Filetime
	ok, _, errno := syscall.SyscallN(getThreadTimes.Addr(), uintptr(thread), uintptr(unsafe.Pointer(&created)),
		uintptr(unsafe.Pointer(&exited)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	if ok == 0 {
		return 0, errno
	}
	interval := uint64(user.HighDateTime)<<32 | uint64(user.LowDateTime)
	return time.Duration(interval) * (100 * time.Nanosecond), nil
}

func (threadCPUClock) close() {}
