package task

import (
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsCPUClockSamplesBoundThreadAcrossYield(t *testing.T) {
	t.Run("standalone", func(t *testing.T) { checkCPUClockAcrossYield(t, nil) })
	t.Run("worker", func(t *testing.T) {
		var worker CPUWorker
		defer worker.Close()
		checkCPUClockAcrossYield(t, &worker)
		if worker.bound {
			t.Fatal("resuming on another goroutine rebound the original worker")
		}
	})
}

func checkCPUClockAcrossYield(t *testing.T, worker *CPUWorker) {
	// Reserve this thread across the pause so the resumed interval must
	// bind to a different owner.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	state := NewState(1, 0, 1000, 3)
	state.SetCPUWorker(worker)
	if !state.BeginCPUExecution() {
		t.Fatal("could not start task CPU clock")
	}
	owner := state.cpu.clock
	start, err := owner.read()
	if err != nil {
		state.EndCPUExecution()
		t.Fatal(err)
	}

	type sample struct {
		thread uint32
		time   time.Duration
		err    error
	}
	sampled := make(chan sample, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// Exercise the foreign-thread path after running this thread.
		until := time.Now().Add(100 * time.Millisecond)
		for time.Now().Before(until) {
		}
		cpu, err := owner.read()
		sampled <- sample{windows.GetCurrentThreadId(), cpu, err}
	}()
	foreign := <-sampled
	end, err := owner.read()
	resume := state.PauseCPUExecution()
	if err != nil || foreign.err != nil || foreign.thread == uint32(owner) ||
		foreign.time < start || foreign.time > end {
		t.Fatalf("foreign sample = %+v, owner %d user CPU range [%v, %v], error %v", foreign, owner, start, end, err)
	}

	_, _, spent, clock := state.ExecutionBudgetUsage()
	time.Sleep(40 * time.Millisecond)
	if _, _, paused, _ := state.ExecutionBudgetUsage(); paused != spent || clock != "thread_user_cpu" {
		t.Fatalf("paused timer charged wall time: before %v, after %v, clock %q", spent, paused, clock)
	}

	resumed := make(chan sample, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		resume()
		ctx, cancel := state.CPUContext()
		cancel()
		<-ctx.Done()
		boundThread := state.cpu.clock
		cpu, err := boundThread.read()
		state.EndCPUExecution()
		resumed <- sample{uint32(boundThread), cpu, err}
	}()
	next := <-resumed
	if next.err != nil || next.thread == uint32(owner) {
		t.Fatalf("resumed clock = %+v, prior owner %d", next, owner)
	}
	if _, _, charged, label := state.ExecutionBudgetUsage(); charged < spent || label != "thread_user_cpu" {
		t.Fatalf("ended budget = (%v, %q), previous CPU %v", charged, label, spent)
	}
}

func BenchmarkWindowsTaskCPUInterval(b *testing.B) {
	state := NewState(1, 0, 1000, 1)
	b.ReportAllocs()
	for b.Loop() {
		if !state.BeginCPUExecution() {
			b.Fatal("could not bind task CPU interval")
		}
		state.EndCPUExecution()
	}
}
