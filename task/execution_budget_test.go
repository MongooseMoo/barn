package task

import (
	"testing"
	"time"
)

func TestExecutionBudgetChargesOnlyRunningThread(t *testing.T) {
	if !threadCPUTime {
		t.Skip("requires a thread CPU clock")
	}
	state := NewState(1, 0, 1000, 0.1)
	if !state.BeginCPUExecution() {
		t.Fatal("could not start the CPU clock")
	}
	defer state.EndCPUExecution()
	if state.BeginCPUExecution() {
		t.Fatal("nested interpreter acquired another clock")
	}
	ctx, cancel := state.CPUContext()
	defer cancel()
	// A different goroutine uses CPU while the task waits longer than its limit.
	done := make(chan struct{})
	go func() {
		until := time.Now().Add(150 * time.Millisecond)
		for time.Now().Before(until) {
		}
		close(done)
	}()
	<-done
	if ctx.Err() != nil || state.SecondsExhausted() {
		t.Fatalf("waiting consumed task CPU: context %v, balance %v", ctx.Err(), state.SecondsLeft())
	}
	until := time.Now().Add(3 * time.Second)
	for ctx.Err() == nil && time.Now().Before(until) {
	}
	if ctx.Err() == nil || state.SecondsLeft() != 0 {
		t.Fatalf("task CPU was not charged: context %v, balance %v", ctx.Err(), state.SecondsLeft())
	}
	state.EndCPUExecution()
	if !state.BeginCPUExecution() || state.SecondsLeft() != 0 {
		t.Fatal("another interpreter entry must retain the exhausted budget")
	}
	state.EndCPUExecution()
	state.ResetExecutionBudget(1000, 5, time.Now())
	if got := state.SecondsLeft(); got != 5 {
		t.Fatalf("fresh slice seconds = %v, want 5", got)
	}
}

// Toast's seconds_left() is getitimer(ITIMER_VIRTUAL)'s whole seconds, and
// Linux arms that timer one tick past the limit.
func TestSecondsLeftIsWholeSecondsOfItimer(t *testing.T) {
	cases := []struct {
		spent time.Duration
		want  float64
	}{
		{0, 3},
		{cpuTick, 3},
		{cpuTick + time.Nanosecond, 2},
		{time.Second + cpuTick, 2},
		{time.Second + cpuTick + time.Nanosecond, 1},
		{2*time.Second + cpuTick + time.Nanosecond, 0},
		{3*time.Second - time.Nanosecond, 0},
		{3 * time.Second, 0},
	}
	for _, c := range cases {
		state := NewState(1, 0, 1000, 3)
		state.cpu.spent = c.spent
		if got := state.SecondsLeft(); got != c.want {
			t.Errorf("spent %v: seconds_left = %v, want %v", c.spent, got, c.want)
		}
		if got, want := state.SecondsExhausted(), c.spent >= 3*time.Second; got != want {
			t.Errorf("spent %v: exhausted = %v, want %v", c.spent, got, want)
		}
	}
}

// yin's check, SecondsLeftAtLeast(n), answers exactly as SecondsLeft() >= n,
// both from the wall-clock bound early in a slice and from the CPU clock
// when the bound is too close to n.
func TestSecondsLeftAtLeastMatchesSecondsLeft(t *testing.T) {
	cases := []time.Duration{0, cpuTick, cpuTick + time.Nanosecond, time.Second + cpuTick + time.Nanosecond,
		2*time.Second + cpuTick + time.Nanosecond, 3 * time.Second}
	for _, spent := range cases {
		state := NewState(1, 0, 1000, 3)
		state.cpu.spent = spent
		for n := int64(0); n <= 4; n++ {
			if got, want := state.SecondsLeftAtLeast(n), int64(state.SecondsLeft()) >= n; got != want {
				t.Errorf("spent %v, n %d: SecondsLeftAtLeast = %v, want %v", spent, n, got, want)
			}
		}
	}
	state := NewState(1, 0, 1000, 3)
	if !state.BeginCPUExecution() {
		t.Fatal("could not start the CPU clock")
	}
	defer state.EndCPUExecution()
	// A fresh 3-second slice has 2 whole seconds left whatever the clock's
	// tick, and never 4.
	for n, want := range map[int64]bool{0: true, 1: true, 2: true, 4: false} {
		if got := state.SecondsLeftAtLeast(n); got != want {
			t.Errorf("fresh slice, n %d: SecondsLeftAtLeast = %v, want %v", n, got, want)
		}
	}
}
