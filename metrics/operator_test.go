package metrics

import (
	"testing"
	"time"
)

func TestOperatorMetricContract(t *testing.T) {
	m := NewOperator("1.0.0", "revision", func() TaskCounts { return TaskCounts{} }, func() (int, int) { return 0, 0 })
	want := map[string]string{
		"barn_build_info":                                "GAUGE",
		"barn_tasks":                                     "GAUGE",
		"barn_tasks_started_total":                       "COUNTER",
		"barn_tasks_completed_total":                     "COUNTER",
		"barn_task_run_duration_seconds":                 "HISTOGRAM",
		"barn_task_queue_wait_duration_seconds":          "HISTOGRAM",
		"barn_connections":                               "GAUGE",
		"barn_connected_players":                         "GAUGE",
		"barn_connections_accepted_total":                "COUNTER",
		"barn_checkpoints_total":                         "COUNTER",
		"barn_checkpoint_duration_seconds":               "HISTOGRAM",
		"barn_checkpoint_last_success_timestamp_seconds": "GAUGE",
		"barn_gc_sweeps_total":                           "COUNTER",
		"barn_gc_sweep_duration_seconds":                 "HISTOGRAM",
		"barn_panics_recovered_total":                    "COUNTER",
		"go_goroutines":                                  "GAUGE",
		"process_cpu_seconds_total":                      "COUNTER",
	}
	families, err := m.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		name := family.GetName()
		kind, expected := want[name]
		if !expected {
			continue
		}
		delete(want, name)
		if family.GetHelp() == "" || family.GetType().String() != kind {
			t.Errorf("%s metadata = %s %q, want %s with HELP", name, family.GetType(), family.GetHelp(), kind)
		}
		for _, sample := range family.GetMetric() {
			for _, label := range sample.GetLabel() {
				switch label.GetName() + "=" + label.GetValue() {
				case "version=1.0.0", "revision=revision", "state=live", "state=queued", "state=suspended", "state=running",
					"kind=command", "kind=fork", "kind=system", "kind=restored", "protocol=tcp", "protocol=tls", "protocol=ws", "protocol=wss",
					"outcome=ok", "outcome=moo_error", "outcome=killed", "outcome=panic", "outcome=aborted", "outcome=error":
				default:
					t.Errorf("%s unexpected label %s=%s", name, label.GetName(), label.GetValue())
				}
			}
			if name != "process_cpu_seconds_total" && (sample.GetCounter().GetValue() != 0 || sample.GetHistogram().GetSampleCount() != 0) {
				t.Errorf("%s initial observations are nonzero", name)
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing families: %v", want)
	}
}

func TestOperatorCheckpointAndSweepAttempts(t *testing.T) {
	m := NewOperator("test", "test", func() TaskCounts { return TaskCounts{} }, func() (int, int) { return 0, 0 })
	start := time.Unix(50, 0)
	m.CheckpointFinished(start, start.Add(250*time.Millisecond), false)
	m.CheckpointFinished(start, start.Add(2*time.Second), true)
	m.CheckpointFinished(start, start.Add(3*time.Second), false)
	m.SweepFinished(50*time.Millisecond, false)
	m.SweepFinished(200*time.Millisecond, true)
	families, err := m.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		sample := family.GetMetric()[0]
		switch family.GetName() {
		case "barn_checkpoint_last_success_timestamp_seconds":
			if value := sample.GetGauge().GetValue(); value != 52 {
				t.Errorf("last successful checkpoint = %v, want 52", value)
			}
		case "barn_checkpoint_duration_seconds":
			histogram := sample.GetHistogram()
			if histogram.GetSampleCount() != 3 || histogram.GetSampleSum() != 5.25 {
				t.Errorf("checkpoint duration = %s", histogram)
			}
		case "barn_gc_sweep_duration_seconds":
			histogram := sample.GetHistogram()
			if histogram.GetSampleCount() != 2 || histogram.GetSampleSum() != .25 {
				t.Errorf("sweep duration = %s", histogram)
			}
		}
	}
}
