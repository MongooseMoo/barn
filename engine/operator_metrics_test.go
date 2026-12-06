package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

type forkMetricRecorder struct {
	started, completed int
	outcome            metrics.TaskOutcome
	run                time.Duration
	waits              []time.Duration
}

func (r *forkMetricRecorder) TaskStarted(kind metrics.TaskKind) {
	if kind == metrics.ForkTask {
		r.started++
	}
}
func (r *forkMetricRecorder) TaskCompleted(kind metrics.TaskKind, outcome metrics.TaskOutcome, active time.Duration) {
	if kind == metrics.ForkTask {
		r.completed++
		r.outcome, r.run = outcome, active
	}
}
func (r *forkMetricRecorder) TaskQueueWait(kind metrics.TaskKind, elapsed time.Duration) {
	if kind == metrics.ForkTask {
		r.waits = append(r.waits, elapsed)
	}
}
func (r *forkMetricRecorder) PanicRecovered()                   {}
func (r *forkMetricRecorder) SweepFinished(time.Duration, bool) {}

func TestOperatorForkLifecycleSeparatesActiveQueueAndSuspension(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	t.Cleanup(rt.Stop)
	recorder := &forkMetricRecorder{}
	rt.SetMetrics(recorder)
	out := rt.Eval(0, []string{"fork child (0) suspend(); return 5; endfork", "return child;"})
	if out.Panic != nil || out.Result.Flow != types.FlowReturn {
		t.Fatalf("create fork: %+v", out)
	}
	child := rt.GetTask(out.Result.Val.Int())
	if child == nil || child.GetState() != task.TaskQueued {
		t.Fatalf("created fork = %v, want queued", child)
	}
	if rt.ProcessReadyTasks() != 1 || child.GetState() != task.TaskSuspended {
		t.Fatalf("first dispatch left the fork %v, want suspended", child.GetState())
	}
	if counts := rt.TaskCounts(); counts.Suspended != 1 || counts.Live != 1 || counts.Running != 0 {
		t.Fatalf("suspended counts = %+v", counts)
	}
	suspended := time.Now()
	time.Sleep(30 * time.Millisecond)
	if recorder.completed != 0 || len(recorder.waits) != 1 {
		t.Fatalf("observations before resume = %+v", recorder)
	}
	if err := rt.ResumeTask(child.ID, types.NewInt(9)); err != nil {
		t.Fatal(err)
	}
	resumed := time.Now()
	if counts := rt.TaskCounts(); counts.Queued != 1 || counts.Suspended != 0 {
		t.Fatalf("resumed counts = %+v", counts)
	}
	if rt.ProcessReadyTasks() != 1 || child.GetState() != task.TaskCompleted {
		t.Fatalf("second dispatch left the fork %v, want completed", child.GetState())
	}
	if recorder.started != 1 || recorder.completed != 1 || recorder.outcome != metrics.TaskOK || len(recorder.waits) != 2 {
		t.Fatalf("terminal observations = %+v", recorder)
	}
	// Measure the two physical slices directly from their settled lease totals.
	// The second queue interval starts at resume, never at suspension.
	child.Mu.RLock()
	active := child.measurement.active
	child.Mu.RUnlock()
	if recorder.run != active || recorder.run >= resumed.Sub(suspended) || recorder.waits[1] > time.Since(resumed)+time.Millisecond {
		t.Fatalf("unexpected clock accounting: %+v; lease total %v", recorder, active)
	}
}

func TestOperatorForkTerminalOutcomesAreExclusive(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		kill         bool
		want         metrics.TaskOutcome
	}{
		{"normal", "fork child (0) return 5; endfork", false, metrics.TaskOK},
		{"moo error", "fork child (0) raise(E_INVARG); endfork", false, metrics.TaskMOOError},
		{"explicit kill", "fork child (60) return 5; endfork", true, metrics.TaskKilled},
		{"panic", "fork child (0) metrics_panic_control(); endfork", false, metrics.TaskPanic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			panicControl := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
				panic("metrics panic control")
			})
			rt := newTestRuntimeWithBuiltins(t, newBoundaryTestStore(t), testBuiltinSlot("metrics_panic_control", 0, 0, nil, &panicControl))
			observations := &forkMetricRecorder{}
			rt.SetMetrics(observations)
			out := rt.Eval(0, []string{tc.source, "return child;"})
			if out.Panic != nil || out.Result.Flow != types.FlowReturn {
				t.Fatalf("create fork: %+v", out)
			}
			if tc.kill {
				for range 2 {
					if err := rt.KillTask(out.Result.Val.Int(), 0); err != nil {
						t.Fatal(err)
					}
				}
			} else if ran := rt.ProcessReadyTasks(); ran != 1 {
				t.Fatalf("ran %d tasks, want 1", ran)
			}
			rt.CleanupFinishedTasks()
			if observations.started != 1 || observations.completed != 1 || observations.outcome != tc.want {
				t.Fatalf("observations = %+v, want one outcome %v", observations, tc.want)
			}
			if tc.kill && (len(observations.waits) != 0 || observations.run != 0) {
				t.Fatalf("killed before deadline contributed execution or queue time: %+v", observations)
			}
		})
	}
}

func BenchmarkOperatorTaskLifecycle(b *testing.B) {
	for _, tc := range []struct {
		name    string
		enabled bool
	}{{"without_recorder", false}, {"with_recorder", true}} {
		b.Run(tc.name, func(b *testing.B) {
			rt := NewRuntime(dbstore.NewStore())
			b.Cleanup(rt.Stop)
			if tc.enabled {
				rt.SetMetrics(metrics.NewOperator("bench", "bench", rt.TaskCounts, func() (int, int) { return 0, 0 }))
			}
			source := []string{"suspend(0); return 7;"}
			b.ReportAllocs()
			for b.Loop() {
				out := rt.Eval(types.ObjNothing, source)
				if out.Panic != nil || out.Result.Flow != types.FlowReturn || out.Result.Val.Int() != 7 {
					b.Fatalf("eval outcome = %+v", out)
				}
			}
		})
	}
}
