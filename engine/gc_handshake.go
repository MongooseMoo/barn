package engine

import (
	"maps"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// The deferred sweep runs beside executing slices instead of pausing
// admission until they end. It asks every running VM to park at its tick
// checkpoint (the preempt hook), where the owner goroutine blocks keeping its
// VM, transaction and lease, so the VM is not being mutated and can be walked.

// A protected retry can keep an expensive sweep from parking all VMs.
// Give it time to finish before taking away its priority again. Amortize
// the last sweep at cheapGCSweep per interval, measured from its start:
// missed handshakes never move this deadline. Ordinary VMs still park
// every time, so a sweep can proceed sooner if no retry stands in its way.
func (s *Runtime) sweepMayInterruptRetry() bool {
	s.lifecycle.Mu.Lock()
	last, cost := s.lifecycle.LastGCSweep, s.lifecycle.LastGCCost
	s.lifecycle.Mu.Unlock()
	return cost <= cheapGCSweep || time.Since(last)/(gcSweepInterval/cheapGCSweep) >= cost
}

// parkForGC blocks a slice's VM at its tick checkpoint while a sweep holds a
// handshake. The VM is recorded under s.mu, after its last mutation, so the
// sweep reading it under s.mu sees a complete VM.
func (s *Runtime) parkForGC(taskID int64, machine *vm.VM) time.Duration {
	if !s.gcHandshake.Load() {
		return 0
	}
	start := time.Now()
	s.mu.Lock()
	release := s.gcRelease
	if release == nil {
		s.mu.Unlock()
		return 0
	}
	s.gcParked[taskID] = machine
	s.notifyGCLeaseChangeLocked()
	s.mu.Unlock()
	defer machine.Task.PauseCPUExecution()()
	<-release
	return time.Since(start)
}

// yieldForGC records a VM that waits at its tick checkpoint for its next turn.
// It counts as parked: the turn can be one that a parked VM holds, so a sweep
// waiting for this VM to go on would wait for itself. The function it returns
// is called when the turn comes, and blocks until a sweep that counted the VM
// is over.
func (s *Runtime) yieldForGC(taskID int64, machine *vm.VM) (resume func()) {
	s.mu.Lock()
	if s.gcYielding == nil {
		s.gcYielding = make(map[int64]*vm.VM)
	}
	s.gcYielding[taskID] = machine
	if s.gcParked != nil {
		s.gcParked[taskID] = machine
		s.notifyGCLeaseChangeLocked()
	}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.gcYielding, taskID)
		var release chan struct{}
		if s.gcParked[taskID] != nil {
			release = s.gcRelease
		}
		s.mu.Unlock()
		if release != nil {
			<-release
		}
	}
}

// requestGCHandshake asks running VMs to park and returns the function that
// releases them. Release forgets the parked set before waking anyone, so a
// later handshake never counts a VM that has resumed.
func (s *Runtime) requestGCHandshake() (release func()) {
	ch := make(chan struct{})
	s.mu.Lock()
	s.gcRelease = ch
	s.gcParkChanged = make(chan struct{}, 1)
	s.gcParked = make(map[int64]*vm.VM)
	maps.Copy(s.gcParked, s.gcYielding)
	s.mu.Unlock()
	s.gcHandshake.Store(true)
	return func() {
		s.gcHandshake.Store(false)
		s.mu.Lock()
		s.gcRelease = nil
		s.gcParkChanged = nil
		s.gcParked = nil
		s.mu.Unlock()
		close(ch)
	}
}

// awaitGCParked waits up to patience for every execution lease to be parked.
func (s *Runtime) awaitGCParked(patience time.Duration) bool {
	s.mu.Lock()
	changed, parked := s.gcParkChanged, s.leasesParkedLocked()
	s.mu.Unlock()
	if parked || patience <= 0 {
		return parked
	}

	timer := time.NewTimer(patience)
	defer timer.Stop()
	for {
		expired := false
		select {
		case <-changed:
		case <-timer.C:
			expired = true
		}
		// A new VM can acquire a lease in the first phase of the handshake.
		// Treat a wake as permission to check the predicate again.
		s.mu.Lock()
		parked = s.leasesParkedLocked()
		s.mu.Unlock()
		if parked || expired {
			return parked
		}
	}
}

// The waiter checks the predicate under mu. Coalesce updates without blocking
// a VM that is relinquishing or parking its lease.
func (s *Runtime) notifyGCLeaseChangeLocked() {
	select {
	case s.gcParkChanged <- struct{}{}:
	default:
	}
}

// leasesParkedLocked reports whether every physical execution lease belongs to
// a VM parked or yielding at its tick checkpoint. A task holding more than one lease has
// an outer VM inside a builtin, which never parks. Caller holds s.mu.
func (s *Runtime) leasesParkedLocked() bool {
	for id, count := range s.lifecycle.ExecutingTasks {
		if count != 1 || s.gcParked[id] == nil {
			return false
		}
	}
	return true
}

// collectParkedRoots adds a parked VM's roots: its own values, the property
// values only its transaction holds (staged writes, anonymous read copies) and
// the resume() values in its staged task rows.
func collectParkedRoots(exec *vm.VM, anon map[types.ObjID]struct{}, waifs *types.WaifSet) {
	vm.CollectAnonymousRefsFromVM(exec, anon)
	vm.CollectWaifsFromVMInto(exec, waifs)
	if exec.Context == nil {
		return
	}
	visit := func(value types.Value) {
		types.CollectAnonymousRefs(value, anon, true)
		waifs.AddReachable(value, true)
	}
	exec.Context.StoreTxn.VisitPrivatePropertyValues(visit)
	exec.Context.StoreTxn.VisitStagedTaskRowValues(visit)
}

// addParkedHistoryRoots adds what each parked snapshot is served from history
// instead of the live image. History retained for idle readers (a suspended
// task's unused snapshot) is not a root: an entry judged live is dropped from
// the batch for good, so that would lose its :recycle. Parked VMs stay parked
// until the sweep releases them, so their transactions are read after s.mu.
func (s *Runtime) addParkedHistoryRoots(anon map[types.ObjID]struct{}, waifs []types.Value) []types.Value {
	s.mu.Lock()
	txns := make([]*dbstore.StoreTxn, 0, len(s.gcParked))
	for _, exec := range s.gcParked {
		if exec.Context != nil {
			txns = append(txns, exec.Context.StoreTxn)
		}
	}
	s.mu.Unlock()
	set := types.NewWaifSet(waifs)
	// The caller collected anonymous references from the same roots as
	// waifs. Expand each additional WAIF only once across all revisions.
	mark := func(id types.ObjID) { anon[id] = struct{}{} }
	s.store.VisitSnapshotHistoryValues(txns, func(value types.Value) {
		set.AddReachableReportingAnonymous(value, true, mark)
	})
	return set.Values
}
