//go:build !linux && !darwin && !windows

package builtins

import "time"

// Bare-metal Barn is the whole machine: it boots when the process starts.
var bootClockStart = time.Now()

func secondsSinceBoot(bool) float64 { return time.Since(bootClockStart).Seconds() }
