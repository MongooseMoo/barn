package task

import (
	"time"

	"golang.org/x/sys/unix"
)

const threadCPUTime = true

// cpuTick is the kernel's TICK_NSEC. setitimer(ITIMER_VIRTUAL) adds one tick
// to the value Toast arms (kernel/time/itimer.c set_cpu_itimer), and
// clock_getres(CLOCK_REALTIME_COARSE) reports that tick (KTIME_LOW_RES).
var cpuTick = kernelTick()

func kernelTick() time.Duration {
	var res unix.Timespec
	if err := unix.ClockGetres(unix.CLOCK_REALTIME_COARSE, &res); err != nil {
		panic("clock_getres(CLOCK_REALTIME_COARSE): " + err.Error())
	}
	return time.Duration(res.Nano())
}

type threadCPUClock int32

func openThreadCPUClock() (threadCPUClock, error) {
	// Linux encodes a thread clock as the complemented TID and clock type.
	// CPUCLOCK_VIRT counts user time and can be read from a sibling thread.
	const perThread = 4
	const virtual = 1
	return threadCPUClock((^int32(unix.Gettid()) << 3) | perThread | virtual), nil
}

func (c threadCPUClock) read() (time.Duration, error) {
	var now unix.Timespec
	err := unix.ClockGettime(int32(c), &now)
	return time.Duration(now.Nano()), err
}

func (threadCPUClock) close() {}

func (c threadCPUClock) readOwner() (time.Duration, error) { return c.read() }
