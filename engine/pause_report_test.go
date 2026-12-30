package engine

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/engine/internal/finalization"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func lastPause(t *testing.T, rt *Runtime, kind PauseKind) Pause {
	t.Helper()
	recent := rt.PauseReport().Recent
	for _, p := range slices.Backward(recent) {
		if p.Kind == kind {
			return p
		}
	}
	t.Fatalf("no %s pause in %+v", kind, recent)
	return Pause{}
}

// A sweep reports how many entries it took, how many WAIFs they name, how long
// they had waited and where its time went.
func TestPauseReportDescribesASweep(t *testing.T) {
	rt := discardRuntime(t)
	settledHits(t, rt)
	waif := types.NewWaif(mustObjectProperty(t, rt, "c"), 0)
	ctx := task.NewContext()
	ctx.Store = rt.store
	rt.lifecycle.Mu.Lock()
	for range 3 {
		rt.lifecycle.PendingWaifs = append(rt.lifecycle.PendingWaifs, finalization.PendingWaif{Waif: waif, Ctx: ctx})
	}
	rt.noteDeferredGCQueuedLocked()
	rt.lifecycle.PendingSince = time.Now().Add(-time.Minute)
	rt.lifecycle.LastGCCost = 0
	rt.lifecycle.Mu.Unlock()
	if queue := rt.PauseReport().Queue; queue.Waifs != 3 || queue.QueuedNS < int64(time.Minute) {
		t.Fatalf("queue = %+v, want 3 WAIF entries a minute old", queue)
	}
	rt.flushDeferredGCBarrier(time.Second, false)

	report := rt.PauseReport()
	at := slices.IndexFunc(report.Recent, func(p Pause) bool { return p.Sweep != nil && p.Sweep.Waifs == 3 })
	if at < 0 {
		t.Fatalf("no sweep of three entries in %+v", report.Recent)
	}
	p := report.Recent[at]
	if p.GaveUp || p.Sweep.Distinct != 1 || p.Sweep.Recycled != 1 || p.Sweep.QueuedNS < int64(time.Minute) {
		t.Fatalf("sweep = %+v %+v, want one WAIF recycled after a minute", p, *p.Sweep)
	}
	var names []string
	var sum int64
	for _, part := range p.Parts {
		names = append(names, part.Name)
		sum += part.NS
	}
	want := "retained history, collect roots, find live WAIFs, order dead WAIFs, recycle WAIFs, recycle anonymous objects"
	if got := strings.Join(names, ", "); got != want {
		t.Fatalf("parts = %s, want %s", got, want)
	}
	if sum > p.StoppedNS {
		t.Fatalf("parts take %d ns of the %d stopped", sum, p.StoppedNS)
	}
	if len(report.Current) != 0 {
		t.Fatalf("%+v still current", report.Current)
	}
}

// A sweep that a task keeps from running names the task and what it does.
func TestPauseReportNamesTheTaskThatDidNotStop(t *testing.T) {
	entered, leave := make(chan struct{}), make(chan struct{})
	var block builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
		close(entered)
		<-leave
		return types.Ok(types.NewInt(0))
	}
	rt := newTestRuntimeWithWorkersAndBuiltins(t, newConflictTestStore(t), config.DefaultOptions(), 4,
		testBuiltinSlot("block", 0, 0, nil, &block))
	ticks, seconds := foregroundTaskLimits(nil)
	tk := NewTaskFull(7777, 0, compileTestProgram(t, rt.registry, `block(); return 0;`), ticks, seconds)
	tk.VerbName = "stuck"
	makeTestWizard(tk.Context, rt.store)
	done := make(chan error, 1)
	go func() { done <- rt.runTask(tk) }()
	<-entered
	rt.AdoptPendingFinalizations([]types.Value{types.NewWaif(0, 0)})
	rt.flushDeferredGCBarrier(20*time.Millisecond, true)
	p := lastPause(t, rt, PauseSweep)
	close(leave)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !p.GaveUp || p.ReachNS < int64(20*time.Millisecond) || p.StoppedNS != 0 {
		t.Fatalf("pause = %+v, want one given up while the tasks were still stopping", p)
	}
	if len(p.Running) != 1 || p.Running[0].TaskID != 7777 || p.Running[0].Verb != "stuck" || p.Running[0].Doing != "running" {
		t.Fatalf("running = %+v, want task 7777 running stuck", p.Running)
	}
	for _, sum := range rt.PauseReport().Totals {
		if sum.Kind == PauseSweep && sum.GaveUp == 0 {
			t.Fatalf("totals = %+v count no sweep given up", sum)
		}
	}
}

func TestPauseReportSeparatesACheckpoint(t *testing.T) {
	rt := newTestRuntimeWithWorkersAndBuiltins(t, newConflictTestStore(t), config.DefaultOptions(), 1)
	fail := errors.New("capture failed")
	err := rt.WithCheckpointBarrier(func() error {
		time.Sleep(10 * time.Millisecond)
		current := rt.PauseReport().Current
		if len(current) != 1 || current[0].Kind != PauseCheckpoint || current[0].StoppedNS < int64(10*time.Millisecond) {
			t.Errorf("current = %+v during a checkpoint, want one stopped for 10 ms", current)
		}
		return fail
	})
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
	if p := lastPause(t, rt, PauseCheckpoint); p.StoppedNS < int64(10*time.Millisecond) || p.GaveUp {
		t.Fatalf("pause = %+v, want at least 10 ms stopped", p)
	}
}

// The log keeps the longest pauses however many short ones follow, and warns
// about a long one.
func TestPauseLogKeepsTheLongest(t *testing.T) {
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(previous)
	rt := &Runtime{}
	l := &rt.pauses
	add := func(d time.Duration) {
		p := rt.beginPause(PauseSweep, time.Now().Add(-d))
		p.reached()
		p.finish()
	}
	add(5 * time.Second)
	for i := range recentPauses + longestPauses {
		add(time.Duration(i) * time.Millisecond)
	}
	if len(l.recent) != recentPauses || len(l.longest) != longestPauses {
		t.Fatalf("kept %d recent and %d longest", len(l.recent), len(l.longest))
	}
	if first := time.Duration(l.longest[0].total()); first < 5*time.Second {
		t.Fatalf("the longest kept is %v, want the 5 s one", first)
	}
	if !slices.IsSortedFunc(l.longest, func(a, b Pause) int { return int(b.total() - a.total()) }) {
		t.Fatal("the longest pauses are not in order")
	}
	if sum := l.totals[PauseSweep]; sum.Count != recentPauses+longestPauses+1 || sum.LongestNS < int64(5*time.Second) {
		t.Fatalf("totals = %+v", sum)
	}
	if n := strings.Count(out.String(), "tasks paused"); n != 1 {
		t.Fatalf("%d warnings, want one for the 5 s pause:\n%s", n, out.String())
	}
}

// A checkpoint that waits long for a task is logged while it waits, and names
// the task.
func TestLongPauseIsLoggedWhileItLasts(t *testing.T) {
	entered, leave := make(chan struct{}), make(chan struct{})
	var block builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
		close(entered)
		<-leave
		return types.Ok(types.NewInt(0))
	}
	rt := newTestRuntimeWithWorkersAndBuiltins(t, newConflictTestStore(t), config.DefaultOptions(), 4,
		testBuiltinSlot("block", 0, 0, nil, &block))
	records := make(chan string, 16)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(sendWriter(records), nil)))
	defer slog.SetDefault(previous)
	ticks, seconds := foregroundTaskLimits(nil)
	tk := NewTaskFull(7778, 0, compileTestProgram(t, rt.registry, `block(); return 0;`), ticks, seconds)
	tk.VerbName = "stuck"
	makeTestWizard(tk.Context, rt.store)
	ran, wrote := make(chan error, 1), make(chan error, 1)
	go func() { ran <- rt.runTask(tk) }()
	<-entered
	go func() { wrote <- rt.WithCheckpointBarrier(func() error { return nil }) }()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case line := <-records:
			if !strings.Contains(line, "tasks still paused") {
				continue
			}
			if !strings.Contains(line, "kind=checkpoint") || !strings.Contains(line, "stuck") {
				t.Errorf("record %q does not name the checkpoint and the task", line)
			}
		case <-deadline:
			t.Error("no record of a checkpoint that waits")
		}
		break
	}
	current := rt.PauseReport().Current
	close(leave)
	if err := errors.Join(<-ran, <-wrote); err != nil {
		t.Fatal(err)
	}
	if len(current) != 1 || current[0].ReachNS < int64(longPause) || current[0].StoppedNS != 0 ||
		len(current[0].Running) != 1 || current[0].Running[0].TaskID != 7778 {
		t.Fatalf("current = %+v, want a checkpoint waiting for task 7778", current)
	}
}

type sendWriter chan string

func (w sendWriter) Write(b []byte) (int, error) {
	select {
	case w <- string(b):
	default:
	}
	return len(b), nil
}
