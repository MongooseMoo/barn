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
