// Package metrics publishes Barn's runtime counters through expvar.
//
// The counters answer "what has this server been doing" at a glance — how many
// tasks ran, how many died, how often the database was checkpointed and how long
// it took. They are served as JSON at /debug/vars alongside pprof, so both a
// human and a script can read them without attaching a profiler.
//
// This package imports only the standard library, so any Barn package may depend
// on it without risking an import cycle.
package metrics

import (
	"expvar"
	"strconv"
	"sync"
	"sync/atomic"
)

var (
	// TasksStarted counts every task the execution runtime has created.
	TasksStarted = expvar.NewInt("barn.tasks_started")
	// TasksKilled counts tasks that died — killed, or aborted by an error.
	TasksKilled = expvar.NewInt("barn.tasks_killed")

	// UncaughtExceptions counts MOO errors that escaped to the top of a task.
	UncaughtExceptions = expvar.NewInt("barn.uncaught_exceptions")
	// PanicsRecovered counts Go panics caught before they could kill the server.
	// A nonzero value here is always a bug in Barn.
	PanicsRecovered = expvar.NewInt("barn.panics_recovered")
	// WASMFaultsRecovered counts guest-triggered faults contained by the WASM host.
	WASMFaultsRecovered = expvar.NewInt("barn.wasm_faults_recovered")

	// Checkpoints counts completed database checkpoints.
	Checkpoints = expvar.NewInt("barn.checkpoints")
	// CheckpointLastMs is how long the most recent checkpoint took.
	CheckpointLastMs = expvar.NewInt("barn.checkpoint_last_ms")

	// GCSweeps counts anonymous-object collection passes.
	GCSweeps = expvar.NewInt("barn.gc_sweeps")
	// GCSweepLastMs is how long the most recent sweep took.
	GCSweepLastMs = expvar.NewInt("barn.gc_sweep_last_ms")
)

var gaugeRegistration sync.Mutex

type gauge struct {
	read atomic.Pointer[func() int64]
}

func (g *gauge) String() string {
	return strconv.FormatInt((*g.read.Load())(), 10)
}

// PublishGauge exposes a value read on demand. Publishing an existing gauge
// replaces its reader. Other expvar names remain reserved by their owners.
func PublishGauge(name string, read func() int64) {
	gaugeRegistration.Lock()
	defer gaugeRegistration.Unlock()

	switch published := expvar.Get(name).(type) {
	case nil:
		g := new(gauge)
		g.read.Store(&read)
		expvar.Publish(name, g)
	case *gauge:
		published.read.Store(&read)
	}
}
