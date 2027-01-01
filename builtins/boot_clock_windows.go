package builtins

import (
	"time"

	"golang.org/x/sys/windows"
)

// Windows counts from boot in steps of about 16 ms; time.Since is finer.
var (
	bootClockStart = time.Now()
	bootClockBase  = windows.DurationSinceBoot()
)

func secondsSinceBoot(bool) float64 {
	return (bootClockBase + time.Since(bootClockStart)).Seconds()
}
