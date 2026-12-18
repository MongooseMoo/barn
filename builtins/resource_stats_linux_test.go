//go:build linux

package builtins

import (
	"errors"
	"testing"
	"time"
)

func TestProcessUsageMeasuresCPUActivity(t *testing.T) {
	before := readProcessUsage()
	deadline := time.Now().Add(20 * time.Millisecond)
	for time.Now().Before(deadline) {
	}
	after := readProcessUsage()
	if after.userSeconds+after.systemSeconds <= before.userSeconds+before.systemSeconds {
		t.Fatalf("CPU time did not increase: before=%+v after=%+v", before, after)
	}
}

func TestProcessMemoryReportsKernelPageCounts(t *testing.T) {
	stats, err := readProcessMemory()
	if err != nil {
		t.Fatal(err)
	}
	if stats.total == 0 || stats.resident == 0 || stats.data == 0 {
		t.Fatalf("expected measured nonzero process memory fields, got %+v", stats)
	}
}

func TestParseStatmNeedsSevenFields(t *testing.T) {
	got, err := parseStatm([]byte("10 20 30 40 0 60 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := (processMemory{total: 10, resident: 20, shared: 30, text: 40, data: 60}); got != want {
		t.Fatalf("parseStatm = %+v, want %+v", got, want)
	}
	// Toast's fscanf must convert all seven fields or memory_usage() raises E_NACC.
	for _, text := range []string{"", "10 20 30 40 0 60", "10 20 x 40 0 60 0"} {
		if _, err := parseStatm([]byte(text)); !errors.Is(err, errProcessMemoryMalformed) {
			t.Errorf("parseStatm(%q) error = %v, want malformed", text, err)
		}
	}
}

func BenchmarkReadProcessMemory(b *testing.B) {
	for b.Loop() {
		if _, err := readProcessMemory(); err != nil {
			b.Fatal(err)
		}
	}
}
