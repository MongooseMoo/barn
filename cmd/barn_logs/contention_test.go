package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContentionReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capture.json")
	data := `{"Tracking":true,"Work":{"CPUs":4,"Seconds":2,"CPUSeconds":4,"VMTicks":1000,"RetryTicks":300},"Contention":{"Shared":{"Ticks":300},"Edges":[{"Reader":{"Verb":"say"},"WriterKnown":true,"Writer":{"Verb":"wake"},"Reason":"membership-changed"},{"Reader":{"Verb":"look"}}]}}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := report(options{contention: path, reader: "say"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cpu_utilization=50.00%", "non_retry_ticks_per_cpu_second=175", "shared=300", "say", "wake", "membership-changed"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %s in %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "look") {
		t.Fatal(out.String())
	}
}
