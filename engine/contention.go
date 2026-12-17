package engine

import (
	"fmt"
	"runtime"
	rtmetrics "runtime/metrics"
	"strings"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/metrics"
)

// WorkCounters are process-wide. Wait intervals overlap and are never
// subtracted from CPU time. A zero process CPU sample means unavailable.
type WorkCounters struct {
	CPUs                                                                        int
	Seconds, CPUSeconds, GCCPUSeconds                                           float64
	Collections, AllocatedBytes                                                 uint64
	VMTicks, RetryTicks, Retries                                                int64
	InputWaitNS, BackgroundWaitNS, ReadmissionNS, SharedGateNS, ExclusiveGateNS int64
}

var observationStart = time.Now()

func ReadWorkCounters() WorkCounters {
	a := []rtmetrics.Sample{{Name: "/gc/heap/allocs:bytes"}, {Name: "/cpu/classes/gc/total:cpu-seconds"}, {Name: "/gc/cycles/total:gc-cycles"}}
	rtmetrics.Read(a)
	retry := metrics.RuntimePhaseStats(metrics.RetryWaste)
	return WorkCounters{CPUs: runtime.GOMAXPROCS(0), Seconds: time.Since(observationStart).Seconds(),
		CPUSeconds: builtins.ProcessCPUSeconds(), AllocatedBytes: a[0].Value.Uint64(), GCCPUSeconds: a[1].Value.Float64(), Collections: a[2].Value.Uint64(),
		VMTicks: metrics.RuntimePhaseStats(metrics.VMAttempt).Ticks, RetryTicks: retry.Ticks, Retries: retry.Count,
		InputWaitNS: metrics.RuntimePhaseStats(metrics.InputAdmission).TotalNS, BackgroundWaitNS: metrics.RuntimePhaseStats(metrics.BackgroundAdmission).TotalNS,
		ReadmissionNS: metrics.RuntimePhaseStats(metrics.Readmission).TotalNS, SharedGateNS: metrics.RuntimePhaseStats(metrics.SharedCommitGate).TotalNS, ExclusiveGateNS: metrics.RuntimePhaseStats(metrics.CommitGate).TotalNS}
}

func (w WorkCounters) Sub(b WorkCounters) WorkCounters {
	w.Seconds -= b.Seconds
	if b.CPUSeconds > 0 && w.CPUSeconds >= b.CPUSeconds {
		w.CPUSeconds -= b.CPUSeconds
	} else {
		w.CPUSeconds = 0
	}
	w.GCCPUSeconds -= b.GCCPUSeconds
	w.Collections -= b.Collections
	w.AllocatedBytes -= b.AllocatedBytes
	w.VMTicks -= b.VMTicks
	w.RetryTicks -= b.RetryTicks
	w.Retries -= b.Retries
	w.InputWaitNS -= b.InputWaitNS
	w.BackgroundWaitNS -= b.BackgroundWaitNS
	w.ReadmissionNS -= b.ReadmissionNS
	w.SharedGateNS -= b.SharedGateNS
	w.ExclusiveGateNS -= b.ExclusiveGateNS
	return w
}

// ContentionReport is the subset shared by the live census and saved trials.
type ContentionReport struct {
	Tracking       bool
	Work           WorkCounters
	Contention     dbstore.Contention
	EarlyDetection dbstore.EarlyDetection
}

func (r ContentionReport) Lines(reader string, limit int) []string {
	w, c := r.Work, r.Contention
	lines := []string{fmt.Sprintf("workers=%d seconds=%.3f vm_ticks=%d retries=%d retry_ticks=%d tracking=%t", w.CPUs, w.Seconds, w.VMTicks, w.Retries, w.RetryTicks, r.Tracking)}
	if w.Seconds > 0 {
		cpu := "cpu=unavailable"
		if w.CPUSeconds > 0 && w.CPUs > 0 {
			cpu = fmt.Sprintf("cpu_seconds=%.3f cpu_utilization=%.2f%% non_retry_ticks_per_cpu_second=%.0f", w.CPUSeconds, 100*w.CPUSeconds/w.Seconds/float64(w.CPUs), float64(w.VMTicks-w.RetryTicks)/w.CPUSeconds)
		}
		lines = append(lines, fmt.Sprintf("%s retry_ticks_per_second=%.0f alloc_bytes=%d gc_cycles=%d gc_cpu_seconds=%.3f", cpu, float64(w.RetryTicks)/w.Seconds, w.AllocatedBytes, w.Collections, w.GCCPUSeconds))
	}
	lines = append(lines, fmt.Sprintf("overlapping waits input=%s background=%s readmission=%s shared_gate=%s exclusive_gate=%s", durStr(w.InputWaitNS), durStr(w.BackgroundWaitNS), durStr(w.ReadmissionNS), durStr(w.SharedGateNS), durStr(w.ExclusiveGateNS)))
	if !r.Tracking {
		return append(lines, "Dependency tracking disabled. Enable CONFLICT_CENSUS for a new capture.")
	}
	sql := c.SQLite
	lines = append(lines, fmt.Sprintf("SQLite calls read_only=%d write_capable=%d mixed=%d unclassified=%d epoch_advances=%d with_row_changes=%d", sql.ReadOnly, sql.WriteCapable, sql.Mixed, sql.Unclassified, sql.EpochAdvances, sql.WithRowChanges))
	lines = append(lines, fmt.Sprintf("tracked retry ticks sole=%d shared=%d unattributed=%d total=%d early_detection_potential=%d dropped_edges=%d dropped_pairs=%d", c.Sole.Ticks, c.Shared.Ticks, c.Unattributed.Ticks, c.Sole.Ticks+c.Shared.Ticks+c.Unattributed.Ticks, r.EarlyDetection.SavableTicks, c.DroppedEdges, c.DroppedPairs),
		"Reader <- publisher by root verb. Each pair counts once per retry. Pairs can overlap.")
	shown := 0
	for _, p := range c.Pairs {
		if reader != "" && !strings.EqualFold(reader, p.Reader.Verb) {
			continue
		}
		if limit > 0 && shown >= limit {
			break
		}
		publisher := "unknown"
		if p.Known {
			publisher = labelStr(p.Publisher)
		}
		lines = append(lines, fmt.Sprintf("%s <- %s attempts=%d involved_ticks=%d only_pair_ticks=%d", labelStr(p.Reader), publisher, p.Involved.Attempts, p.Involved.Ticks, p.OnlyPair.Ticks))
		shown++
	}
	lines = append(lines, "Reader <- writer by involved ticks (overlapping). Sole ticks count only single-key retries. Task IDs and ticks are examples.")
	shown = 0
	for _, e := range c.Edges {
		if reader != "" && !strings.EqualFold(reader, e.Reader.Verb) {
			continue
		}
		if limit > 0 && shown >= limit {
			break
		}
		writer := "unknown"
		if e.WriterKnown {
			writer = labelStr(e.Writer) + " at " + siteStr(e.WriteSite)
		}
		lines = append(lines, fmt.Sprintf("%s at %s <- %s | %s #%d name=%q field=%q id=%s key=%s reason=%s attempts=%d involved_ticks=%d sole_ticks=%d reader_task=%d writer_task=%d read_tick=%d loss_tick=%d",
			labelStr(e.Reader), siteStr(e.ReadSite), writer, e.Kind, e.Object, e.Name, e.Field, e.ExampleIdentity, e.ExampleKey, e.Reason,
			e.Involved.Attempts, e.Involved.Ticks, e.Sole.Ticks, e.ExampleReaderTask, e.ExampleWriterTask, e.ExampleReadTick, e.ExampleLossTick))
		shown++
	}
	return lines
}
