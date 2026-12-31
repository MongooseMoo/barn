package engine

import (
	"testing"
	"testing/synctest"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

func TestGCParkDoesNotChargeService(t *testing.T) {
	t.Run("ordinary", func(t *testing.T) { testGCParkService(t, nil) })
	t.Run("reserved retry", func(t *testing.T) { testGCParkService(t, new(dbstore.RetryGuard)) })
}

func TestExpensiveGCSweepAllowsReservedRetryToFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := new(Runtime)
		rt.lifecycle.LastGCSweep = time.Now()
		rt.lifecycle.LastGCCost = 6 * cheapGCSweep
		running := NewTask(17, 0, 1000, 1)
		slice := taskSliceExecution{runtime: rt, task: running, executionCtx: task.NewContext()}
		guard := new(dbstore.RetryGuard)
		slice.commitControl.Retry = guard
		machine := &vm.VM{Task: &running.State}
		running.BeginCPUExecution()
		defer running.EndCPUExecution()
		for i := 1; i <= 6; i++ {
			time.Sleep(gcSweepInterval)
			release := rt.requestGCHandshake()
			time.AfterFunc(maintenanceBarrierPatience, release)
			slice.preemptVM(machine)
			if i < 6 && slice.commitControl.Retry != guard {
				t.Fatalf("discarded retry priority at sweep interval %d", i)
			}
		}
		if slice.commitControl.Retry != nil {
			t.Fatal("retries can postpone an expensive sweep indefinitely")
		}
	})
}

func testGCParkService(t *testing.T, guard *dbstore.RetryGuard) {
	synctest.Test(t, func(t *testing.T) {
		rt := new(Runtime)
		running := NewTask(17, 0, 1000, 1)
		controller := admission.New(admission.Options{Limit: 1})
		scope := controller.TryEnter(admission.Key{Principal: 17, Class: admission.Input})
		slice := taskSliceExecution{runtime: rt, task: running, scope: scope, ownsScope: true, executionCtx: task.NewContext()}
		running.BeginCPUExecution()
		defer running.EndCPUExecution()
		scope.Start()
		slice.commitControl.Retry = guard
		machine := &vm.VM{Task: &running.State}
		slice.preemptVM(machine)
		if slice.commitControl.Retry != guard {
			t.Fatal("ordinary tick dropped retry priority")
		}
		time.Sleep(time.Millisecond)
		release := rt.requestGCHandshake()
		parked := false
		time.AfterFunc(time.Second, func() {
			rt.mu.Lock()
			parked = rt.gcParked[running.ID] == machine
			rt.mu.Unlock()
			release()
		})
		slice.preemptVM(machine)
		if slice.commitControl.Retry != nil || !parked {
			t.Fatal("sweep could not park the VM free of retry reservations")
		}
		time.Sleep(time.Millisecond)
		scope.Finish()
		if got := controller.Snapshot(); got.Service != 2*time.Millisecond || got.GateWait != 0 {
			t.Fatalf("charged a one-second GC stop to the player: %+v", got)
		}
	})
}

func TestGCParkWaitObservesNewExecutionLease(t *testing.T) {
	rt := NewRuntime(dbstore.NewStore())
	t.Cleanup(rt.Stop)
	release := rt.requestGCHandshake()
	defer func() {
		if release != nil {
			release()
		}
	}()
	if !rt.awaitGCParked(0) {
		t.Fatal("empty lease set was not ready")
	}
	running := NewTask(17, 0, 1000, 1)
	if !rt.acquireTaskExecution(running) {
		t.Fatal("could not acquire a new lease")
	}
	defer rt.releaseTaskExecution(running.ID)
	if rt.awaitGCParked(0) {
		t.Fatal("an earlier ready observation ignored the newly acquired lease")
	}

	continued := make(chan struct{})
	machine := &vm.VM{Task: &running.State}
	go func() {
		rt.parkForGC(running.ID, machine)
		close(continued)
	}()
	if !rt.awaitGCParked(time.Second) {
		t.Fatal("new lease did not report its parked VM")
	}
	select {
	case <-continued:
		t.Fatal("VM resumed before the handshake released it")
	default:
	}
	release()
	release = nil
	select {
	case <-continued:
	case <-time.After(time.Second):
		t.Fatal("VM did not resume after releasing the handshake")
	}
}

func TestEvalWakesAtTimedSuspension(t *testing.T) {
	rt := NewRuntime(dbstore.NewStore())
	t.Cleanup(rt.Stop)
	out := rt.Eval(types.ObjNothing, []string{"suspend(0.02); return 5;"})
	if out.Panic != nil || out.Result.IsError() || !out.Result.Val.Equal(types.NewInt(5)) {
		t.Fatalf("timed eval = %+v, want 5", out)
	}
}

func TestEvalWakesOnExternalTaskKill(t *testing.T) {
	rt := NewRuntime(dbstore.NewStore())
	t.Cleanup(rt.Stop)
	finished := make(chan EvalOutcome, 1)
	go func() {
		finished <- rt.Eval(types.ObjNothing, []string{"suspend(30); return 5;"})
	}()

	deadline := time.Now().Add(time.Second)
	var suspended *Task
	for suspended == nil && time.Now().Before(deadline) {
		for _, running := range rt.taskManager.Unfinished() {
			if running.GetState() == task.TaskSuspended {
				suspended = running
				break
			}
		}
		if suspended == nil {
			time.Sleep(time.Millisecond)
		}
	}
	if suspended == nil {
		t.Fatal("eval did not suspend")
	}
	suspended.Kill()
	select {
	case out := <-finished:
		if out.Panic != nil || out.Result.Error != types.E_INVARG {
			t.Fatalf("killed eval = %+v, want E_INVARG", out)
		}
	case <-time.After(time.Second):
		t.Fatal("eval waited for its original wake time after kill")
	}
}

func TestFinalizationBarrierHonorsNoWaitAndDeadline(t *testing.T) {
	rt := NewRuntime(dbstore.NewStore())
	t.Cleanup(rt.Stop)
	barrier := &rt.lifecycle.SweepMu
	barrier.Lock()
	defer barrier.Unlock()
	for _, patience := range []time.Duration{0, time.Millisecond} {
		if barrier.TryLockFor(patience) {
			t.Fatalf("acquired an already-held barrier with patience %s", patience)
		}
	}
}

func BenchmarkRuntimeWakeWaits(b *testing.B) {
	b.Run("gc_lease_release", func(b *testing.B) {
		rt := NewRuntime(dbstore.NewStore())
		b.Cleanup(rt.Stop)
		running := NewTask(17, 0, 1000, 1)
		b.ReportAllocs()
		for b.Loop() {
			if !rt.acquireTaskExecution(running) {
				b.Fatal("could not acquire a lease")
			}
			release := rt.requestGCHandshake()
			time.AfterFunc(250*time.Microsecond, func() { rt.releaseTaskExecution(running.ID) })
			parked := rt.awaitGCParked(time.Second)
			release()
			if !parked {
				b.Fatal("GC wait missed the released lease")
			}
		}
	})
	b.Run("barrier_release", func(b *testing.B) {
		rt := NewRuntime(dbstore.NewStore())
		b.Cleanup(rt.Stop)
		b.ReportAllocs()
		for b.Loop() {
			rt.lifecycle.SweepMu.Lock()
			time.AfterFunc(250*time.Microsecond, rt.lifecycle.SweepMu.Unlock)
			if !rt.lifecycle.SweepMu.TryLockFor(time.Second) {
				b.Fatal("could not acquire the barrier after release")
			}
			rt.lifecycle.SweepMu.Unlock()
		}
	})
	b.Run("timed_eval", func(b *testing.B) {
		rt := NewRuntime(dbstore.NewStore())
		b.Cleanup(rt.Stop)
		source := []string{"suspend(0.02); return 5;"}
		b.ReportAllocs()
		for b.Loop() {
			out := rt.Eval(types.ObjNothing, source)
			if out.Panic != nil || out.Result.IsError() || !out.Result.Val.Equal(types.NewInt(5)) {
				b.Fatalf("timed eval = %+v, want 5", out)
			}
		}
	})
}
