package task

import (
	"context"
	"log/slog"
	"math"
	"runtime"
	"time"
)

// executionCPU is process-local. A task retains spent CPU across interpreter
// entries until its next execution slice, including after forks. A slice rerun
// after a lost commit goes back to what it had spent when it started
// (ReplayCPUSpent), as it does for ticks.
type executionCPU struct {
	worker  *CPUWorker
	clock   threadCPUClock
	started time.Duration
	// wallStarted is the monotonic wall time at started. A thread's CPU time
	// over an interval never exceeds the interval's wall time, so the wall
	// clock gives SecondsLeftAtLeast a lower bound without a clock syscall.
	wallStarted time.Time
	spent       time.Duration
	active      bool
	failed      bool
}

// CPUWorker owns one thread clock for successive VM entries on the same
// goroutine. The zero value binds lazily. Its owner must call Close before
// exiting. Each task still measures its own start and stop samples.
type CPUWorker struct {
	clock threadCPUClock
	bound bool
}

func (w *CPUWorker) bind() (threadCPUClock, error) {
	if w != nil && w.bound {
		return w.clock, nil
	}
	if threadCPUTime {
		runtime.LockOSThread()
	}
	clock, err := openThreadCPUClock()
	if err != nil {
		if threadCPUTime {
			runtime.UnlockOSThread()
		}
	} else if w != nil {
		w.clock, w.bound = clock, true
	}
	return clock, err
}

func (w *CPUWorker) Close() {
	if w.bound {
		releaseCPUClock(w.clock)
		w.bound = false
	}
}

func releaseCPUClock(clock threadCPUClock) {
	clock.close()
	if threadCPUTime {
		runtime.UnlockOSThread()
	}
}

// SetCPUWorker lends a clock to a task under its exclusive execution lease.
// The worker's goroutine sets it before VM entry and clears it after VM exit,
// before another goroutine can claim the task. Standalone VMs use nil.
func (t *State) SetCPUWorker(w *CPUWorker) {
	t.cpu.worker = w
}

// BeginCPUExecution binds the calling goroutine or borrows its worker's clock.
// A synchronous nested interpreter shares its caller's live task clock.
// Only the caller that receives true should call EndCPUExecution.
func (t *State) BeginCPUExecution() bool {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.cpu.active || t.cpu.failed || t.SecondsLimit <= 0 {
		return false
	}
	clock, err := t.cpu.worker.bind()
	if err == nil {
		wall := time.Now()
		var now time.Duration
		now, err = clock.readOwner()
		if err == nil {
			t.cpu.clock, t.cpu.started, t.cpu.active = clock, now, true
			t.cpu.wallStarted = wall
			remaining := time.Duration(t.SecondsLimit*float64(time.Second)) - t.cpu.spent
			if remaining > cpuClockSlack {
				t.cpuCheckAt.Store(int64(wall.Sub(cpuEpoch) + (remaining - cpuClockSlack)))
			}
			return true
		}
		if t.cpu.worker != nil {
			t.cpu.worker.Close()
		} else {
			releaseCPUClock(clock)
		}
	}
	t.cpu.failed = true
	slog.Error("cannot start task CPU clock", "task_id", t.ID, "err", err)
	return false
}

func (t *State) EndCPUExecution() {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if !t.cpu.active {
		return
	}
	t.cpuCheckAt.Store(0)
	now, err := t.cpu.clock.readOwner()
	if err != nil {
		t.cpu.failed = true
		slog.Error("cannot stop task CPU clock", "task_id", t.ID, "err", err)
	} else {
		t.cpu.spent += max(0, now-t.cpu.started)
	}
	t.cpu.active = false
	if t.cpu.worker == nil {
		releaseCPUClock(t.cpu.clock)
	}
}

// CPUSpent returns the CPU charged to this slice so far.
func (t *State) CPUSpent() time.Duration {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.cpu.active {
		if now, err := t.cpu.clock.read(); err == nil {
			return t.cpu.spent + max(0, now-t.cpu.started)
		}
	}
	return t.cpu.spent
}

// ReplayCPUSpent restores an earlier CPUSpent before a slice is rerun. The
// program never sees a discarded attempt, so its CPU is not the program's to
// pay for. The caller must not be between BeginCPUExecution and
// EndCPUExecution.
func (t *State) ReplayCPUSpent(spent time.Duration) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	t.cpu.spent = spent
}

// PauseCPUExecution releases the OS thread while a VM waits to be admitted.
// The returned function binds the next execution interval to its new thread.
func (t *State) PauseCPUExecution() func() {
	t.EndCPUExecution()
	if t.cpu.worker != nil {
		// The resume callback may run on another goroutine. Its interval
		// must own its pin independently of the original worker.
		t.cpu.worker.Close()
		t.cpu.worker = nil
	}
	return func() { t.BeginCPUExecution() }
}

// SecondsLeft is the language-visible integer balance used by seconds_left
// and yin. Toast reports getitimer(ITIMER_VIRTUAL)'s whole seconds, and Linux
// arms that timer one tick past the limit, so the value is the floor of the
// remaining CPU plus one tick: the full limit at the start of a slice and 0
// for the whole last second, while the task can still run.
func (t *State) SecondsLeft() float64 {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	remaining := t.cpuTimeLeftLocked()
	if remaining <= 0 {
		return 0
	}
	return math.Floor((remaining + cpuTick).Seconds())
}

// cpuClockSlack covers a thread CPU clock that advances in coarse steps
// (Windows GetThreadTimes counts whole scheduler quanta, about 15.6 ms), so
// two readings can differ by more than the wall time between them.
const cpuClockSlack = 100 * time.Millisecond

var cpuEpoch = time.Now()

// SecondsLeftAtLeast reports whether SecondsLeft() >= n. yin() asks this on
// every call; while the wall time since the slice started leaves at least n
// seconds, the CPU balance must too, and the thread CPU clock (a system call
// on Linux) is not read.
func (t *State) SecondsLeftAtLeast(n int64) bool {
	t.Mu.RLock()
	if t.cpu.active && !t.cpu.failed {
		bound := time.Duration(t.SecondsLimit*float64(time.Second)) - t.cpu.spent -
			time.Since(t.cpu.wallStarted) - cpuClockSlack
		if bound > 0 && int64(math.Floor((bound+cpuTick).Seconds())) >= n {
			t.Mu.RUnlock()
			return true
		}
	}
	t.Mu.RUnlock()
	return int64(t.SecondsLeft()) >= n
}

// SecondsExhausted reports whether the task has spent its CPU seconds limit.
func (t *State) SecondsExhausted() bool {
	// The monotonic bound can only prove there is time left. Once it
	// expires, waiting or descheduling must not count as user CPU.
	if until := t.cpuCheckAt.Load(); until > 0 && time.Since(cpuEpoch) < time.Duration(until) {
		return false
	}
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.cpuTimeLeftLocked() <= 0
}

// ExecutionBudgetUsage reports the configured limits and charged execution
// time after the interpreter has returned. An empty clock means the recorded
// duration is unavailable.
func (t *State) ExecutionBudgetUsage() (tickLimit int64, secondsLimit float64, spent time.Duration, clock string) {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	if t.SecondsLimit <= 0 || t.cpu.failed || t.cpu.active {
		return t.TicksLimit, t.SecondsLimit, 0, ""
	}
	clock = "elapsed_execution"
	if threadCPUTime {
		clock = "thread_user_cpu"
	}
	return t.TicksLimit, t.SecondsLimit, t.cpu.spent, clock
}

func (t *State) cpuTimeLeftLocked() time.Duration {
	if t.cpu.failed {
		return 0
	}
	remaining := time.Duration(t.SecondsLimit*float64(time.Second)) - t.cpu.spent
	if t.cpu.active && remaining > 0 {
		now, err := t.cpu.clock.read()
		if err != nil {
			slog.Error("cannot read task CPU clock", "task_id", t.ID, "err", err)
			return 0
		}
		remaining -= max(0, now-t.cpu.started)
	}
	return max(0, remaining)
}

// CPUContext lets native VM builtins be interrupted by the same budget even
// while the interpreter cannot check ticks. Wall time only schedules a sample.
func (t *State) CPUContext() (context.Context, context.CancelFunc) {
	t.Mu.RLock()
	active, remaining := t.cpu.active, t.cpuTimeLeftLocked()
	t.Mu.RUnlock()
	if !active || remaining <= 0 {
		return context.WithTimeout(context.Background(), remaining)
	}
	ctx, cancel := context.WithCancel(context.Background())
	check := time.AfterFunc(remaining, func() {
		for ctx.Err() == nil {
			t.Mu.RLock()
			remaining := t.cpuTimeLeftLocked()
			t.Mu.RUnlock()
			if remaining <= 0 {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(max(remaining, time.Millisecond)):
			}
		}
	})
	return ctx, func() {
		cancel()
		check.Stop()
	}
}
