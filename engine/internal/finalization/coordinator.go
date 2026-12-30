// Package finalization owns the engine's private execution-liveness and
// deferred-finalization coordination state. It does not define MOO-visible GC
// behavior; engine.Runtime remains the composition root for that behavior.
package finalization

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// PendingWaif is one deferred waif liveness request and its captured roots.
// DirectRoots are the owning VM's direct finalizable references, captured at
// defer time; they are canonicalized against persistent state only if a
// shutdown claims them before the deferred sweep runs.
type PendingWaif struct {
	Waif        types.Value
	Ctx         *task.Context
	Task        *task.State
	OwnRefs     []types.Value
	DirectRoots vm.DirectFinalizationRoots
}

// ExecutionContextOwners stores duplicate leases of one physical owner inline
// and only allocates a map while multiple task IDs claim the context.
type ExecutionContextOwners struct {
	id    int64
	count int
	many  map[int64]int
}

func (o *ExecutionContextOwners) Acquire(id int64) {
	if o.many != nil {
		o.many[id]++
		return
	}
	if o.count == 0 || o.id == id {
		o.id = id
		o.count++
		return
	}
	o.many = map[int64]int{o.id: o.count, id: 1}
}

// Release drops one lease and reports whether no owners remain.
func (o *ExecutionContextOwners) Release(id int64) bool {
	if o.many == nil {
		if o.id == id && o.count > 0 {
			o.count--
		}
		return o.count == 0
	}
	switch count := o.many[id]; {
	case count == 0:
		return false
	case count > 1:
		o.many[id] = count - 1
	default:
		delete(o.many, id)
		if len(o.many) == 1 {
			for id, count := range o.many {
				o.id, o.count = id, count
			}
			o.many = nil
		}
	}
	return false
}

func (o ExecutionContextOwners) Claim() (id int64, claimed, attributable bool) {
	if o.many != nil {
		return 0, true, false
	}
	if o.count == 0 {
		return 0, false, false
	}
	return o.id, true, true
}

// Coordinator owns the state connecting physical VM execution, root capture,
// deferred collection, and shutdown publication. Fields are exposed only to
// the parent engine tree; Go's internal-package boundary keeps this private.
type Coordinator struct {
	ExecutingTasks         map[int64]int
	ExecutionContexts      map[*task.Context]ExecutionContextOwners
	SweepContexts          map[*task.Context]int
	ExecutionStartObserver func()

	SweepMu   barrier
	VMStartMu barrier

	Mu                          sync.Mutex
	ShutdownRequested           atomic.Bool
	ShutdownPublishing          bool
	ShutdownPublished           bool
	ShutdownReady               chan struct{}
	ActiveFinalizationProducers atomic.Int64
	DeferredGCPending           atomic.Bool
	GCRunning                   bool
	FinalizationHeld            bool
	PendingShutdownRoots        []types.Value
	PendingWaifs                []PendingWaif
	ReleasedWaifs               map[types.WaifIdentity]struct{} // those releaseValues put in PendingWaifs; cleared with it
	PendingAnonGC               []vm.AnonGCRequest
	Batch                       uint64 // numbers the two queues' current contents (store.FinalizationChange)
	LastGCSweep                 time.Time
	LastGCCost                  time.Duration
	PendingSince                time.Time
	RetryAfter                  time.Time
	MaintenanceWake             chan struct{}
	MaintenanceDone             chan struct{}
}

// NewCoordinator creates an empty coordinator.
func NewCoordinator() Coordinator {
	return Coordinator{
		ExecutingTasks:    make(map[int64]int),
		ExecutionContexts: make(map[*task.Context]ExecutionContextOwners),
		SweepContexts:     make(map[*task.Context]int),
		SweepMu:           newBarrier(),
		VMStartMu:         newBarrier(),
		ShutdownReady:     make(chan struct{}),
		MaintenanceWake:   make(chan struct{}, 1),
		MaintenanceDone:   make(chan struct{}),
	}
}

// A barrier retains ordinary mutex acquisition for VM starts and checkpoints.
// Releases notify maintenance only while a timed acquisition is pending.
type barrier struct {
	sync.Mutex
	waiters atomic.Int32
	changed chan struct{}
}

func newBarrier() barrier { return barrier{changed: make(chan struct{}, 1)} }

func (b *barrier) Unlock() {
	b.Mutex.Unlock()
	if b.waiters.Load() != 0 {
		select {
		case b.changed <- struct{}{}:
		default:
		}
	}
}

func (b *barrier) TryLockFor(patience time.Duration) bool {
	if b.TryLock() {
		return true
	}
	if patience <= 0 {
		return false
	}
	b.waiters.Add(1)
	defer b.waiters.Add(-1)
	// A release can occur before the waiter registered, so recheck first.
	if b.TryLock() {
		return true
	}
	timer := time.NewTimer(patience)
	defer timer.Stop()
	for {
		select {
		case <-b.changed:
			if b.TryLock() {
				return true
			}
		case <-timer.C:
			return false
		}
	}
}
