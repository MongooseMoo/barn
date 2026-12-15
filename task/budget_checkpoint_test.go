package task

import (
	"testing"
	"time"
)

func TestBudgetCheckpoint(t *testing.T) {
	s := NewState(1, 0, 140000, 5)
	if !s.BeginCPUExecution() {
		t.Fatal("failed to start CPU accounting")
	}
	defer s.EndCPUExecution()
	if s.cpuCheckAt.Load() <= 0 {
		t.Fatal("no bound for a fresh slice")
	}
	if s.SecondsExhausted() {
		t.Fatal("fresh budget exhausted")
	}
	s.cpuCheckAt.Store(1)
	if s.SecondsExhausted() {
		t.Fatal("elapsed wall deadline charged as CPU")
	}
	s.EndCPUExecution()
	if s.cpuCheckAt.Load() != 0 {
		t.Fatal("bound leaked past stop")
	}
	s.ResetExecutionBudget(140000, 0, time.Now())
	if !s.SecondsExhausted() {
		t.Fatal("stale wall bound after reset")
	}
}

func BenchmarkBudgetCheckpoint(b *testing.B) {
	s := NewState(1, 0, 140000, 60)
	if !s.BeginCPUExecution() {
		b.Fatal("failed to start CPU accounting")
	}
	defer s.EndCPUExecution()
	for b.Loop() {
		if s.SecondsExhausted() {
			b.Fatal("budget exhausted")
		}
	}
}
