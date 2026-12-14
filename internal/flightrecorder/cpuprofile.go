package flightrecorder

import (
	"net/http"
	"sync/atomic"
)

var cpuProfileRequests atomic.Int64

// TrackCPUProfile enables task labels for slices started during a capture.
// A rejected concurrent request cannot disable labels for the request that
// still owns the process-wide profile.
func TrackCPUProfile(capture http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cpuProfileRequests.Add(1)
		defer cpuProfileRequests.Add(-1)
		capture(w, r)
	}
}

// CPUProfileActive reports whether the CPU profile handler has an active request.
func CPUProfileActive() bool { return cpuProfileRequests.Load() != 0 }
