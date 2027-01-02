//go:build linux || darwin

package builtins

import "golang.org/x/sys/unix"

// secondsSinceBoot reads CLOCK_MONOTONIC, or CLOCK_MONOTONIC_RAW for raw.
func secondsSinceBoot(raw bool) float64 {
	clock := int32(unix.CLOCK_MONOTONIC)
	if raw {
		clock = unix.CLOCK_MONOTONIC_RAW
	}
	var ts unix.Timespec
	if err := unix.ClockGettime(clock, &ts); err != nil {
		panic(err) // both clocks always exist
	}
	return float64(ts.Sec) + float64(ts.Nsec)/1e9
}
