package task

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// A change made while the execution lease is held does not wake a selector,
// which cannot run the task until the lease ends; releasing the lease does.
func TestScheduleSignalWaitsForLeaseRelease(t *testing.T) {
	changed := make(chan struct{}, 1)
	tk := NewState(1, 2, 100, 5)
	tk.BindSchedulingLocked(nil, changed)
	tk.SetState(TaskQueued)
	drain := func() bool {
		select {
		case <-changed:
			return true
		default:
			return false
		}
	}
	drain()

	if !tk.StartExecution() {
		t.Fatal("StartExecution refused a queued task")
	}
	drain()
	tk.SuspendSeconds(0)
	if drain() {
		t.Fatal("suspend(0) inside the lease woke the selector")
	}
	if tk.GetState() != TaskQueued {
		t.Fatalf("state after suspend(0) = %v, want queued", tk.GetState())
	}

	tk.SetExecutionActive(false)
	if !drain() {
		t.Fatal("releasing the lease did not wake the selector")
	}

	// Outside a lease, a change still wakes it at once.
	tk.SuspendSeconds(-1)
	if !drain() {
		t.Fatal("suspend outside the lease did not wake the selector")
	}
	if !tk.Resume(types.NewInt(0)) {
		t.Fatal("Resume refused a suspended task")
	}
	if !drain() {
		t.Fatal("resume outside the lease did not wake the selector")
	}
}
