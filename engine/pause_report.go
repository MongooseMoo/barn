package engine

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/engine/internal/finalization"
	"github.com/MongooseMoo/barn/types"
)

// Everything that keeps every task from running reports to pauseLog: a sweep of
// deferred finalizations, run_gc(), a checkpoint's capture and a hand-over.
// GET /debug/pauses serves it, and a pause of longPause or more is logged.

// PauseKind names what stopped the tasks.
type PauseKind string

const (
	PauseSweep      PauseKind = "sweep"
	PauseRunGC      PauseKind = "run_gc"
	PauseCheckpoint PauseKind = "checkpoint"
	PauseHandOver   PauseKind = "hand over"
)

const (
	longPause     = time.Second
	recentPauses  = 32
	longestPauses = 16
)

// Pause is one time the tasks were stopped, or asked to stop in vain.
type Pause struct {
	Kind PauseKind
	At   time.Time
	// ReachNS is the time from asking the tasks to stop until they all had.
	// Those that stop first wait it out, so it is part of the pause.
	ReachNS int64
	// StoppedNS is the time no task could run after that.
	StoppedNS int64
	// GaveUp marks a pause that ended because the tasks did not stop in time.
	GaveUp bool
	// Running names the tasks that had not stopped when it gave up or, for
	// one that went on, after longPause.
	Running []RunningTask `json:",omitempty"`
	Parts   []PausePart   `json:",omitempty"`
	Sweep   *SweepSize    `json:",omitempty"`
}

func (p *Pause) total() int64 { return p.ReachNS + p.StoppedNS }

// PausePart is one step of the work done while the tasks were stopped.
type PausePart struct {
	Name string
	NS   int64
}

// SweepSize is what a sweep took from the queue. Distinct is how many WAIFs the
// Waifs entries name, counted once the tasks run again, QueuedNS how long the oldest entry had waited, and
// Recycled how many WAIFs the sweep recycled.
type SweepSize struct {
	Waifs     int
	Distinct  int `json:",omitempty"`
	Anonymous int
	Recycled  int
	QueuedNS  int64
}

// RunningTask is a task that did not stop, and what it was doing instead.
type RunningTask struct {
	TaskID int64
	This   types.ObjID
	Verb   string
	Doing  string
}

// PauseTotals sums the pauses of one kind. GaveUp of them ended in vain.
type PauseTotals struct {
	Kind             PauseKind
	Count, GaveUp    int64
	TotalNS, ReachNS int64
	LongestNS        int64
}

// PauseReport is what stopped the tasks since the server started. Queue is what
// waits for the next sweep, and SkippedSweeps counts the times a task that
// ended would have swept but others were running; both grow while no sweep can
// run, and a long queue makes a long pause.
type PauseReport struct {
	Current       []Pause `json:",omitempty"` // under way, their times so far
	Totals        []PauseTotals
	SkippedSweeps int64
	Queue         SweepSize
	Longest       []Pause
	Recent        []Pause // newest last
}

type pauseLog struct {
	mu      sync.Mutex
	current []*activePause // a checkpoint can wait while a sweep runs
	timer   *time.Timer    // fires when a pause under way gets long
	totals  map[PauseKind]*PauseTotals
	longest []Pause
	recent  []Pause
	skipped atomic.Int64
}

// activePause is a pause under way. The goroutine that stops the tasks changes
// the embedded Pause under pauseLog.mu, for the reports that read it.
type activePause struct {
	Pause
	runtime  *Runtime
	parts    [6]PausePart // backs Parts
	sweep    SweepSize    // backs Sweep
	recycled int
	step     time.Time // the end of the last part
	warned   bool
	released bool
	batch    []finalization.PendingWaif
}

// beginPause starts a pause that asked the tasks to stop at start.
func (s *Runtime) beginPause(kind PauseKind, start time.Time) *activePause {
	p := &activePause{Pause: Pause{Kind: kind, At: start}, runtime: s}
	l := &s.pauses
	l.mu.Lock()
	defer l.mu.Unlock()
	l.current = append(l.current, p)
	if len(l.current) == 1 {
		if l.timer == nil {
			l.timer = time.AfterFunc(longPause, s.warnLongPauses)
		} else {
			l.timer.Reset(longPause)
		}
	}
	return p
}

// warnLongPauses logs each pause that is still under way after longPause, so
// that a server stopped during one leaves a trace.
func (s *Runtime) warnLongPauses() {
	running := s.runningTasks()
	l := &s.pauses
	var long []Pause
	l.mu.Lock()
	next := time.Duration(-1)
	for _, p := range l.current {
		if p.warned {
			continue
		}
		if left := longPause - time.Since(p.At); left > 0 {
			if next < 0 || left < next {
				next = left
			}
			continue
		}
		p.warned = true
		if p.step.IsZero() {
			p.Running = running
		}
		long = append(long, p.snapshot())
	}
	if next >= 0 {
		l.timer.Reset(next)
	}
	l.mu.Unlock()
	for i := range long {
		long[i].warn("tasks still paused")
	}
}

// snapshot copies a pause under way. The caller holds pauseLog.mu.
func (p *activePause) snapshot() Pause {
	c := p.Pause
	c.Parts = slices.Clone(p.Parts)
	if p.Sweep != nil {
		sweep := *p.Sweep
		c.Sweep = &sweep
	}
	if !p.released {
		total := int64(time.Since(p.At))
		if p.step.IsZero() {
			c.ReachNS = total
		}
		c.StoppedNS = total - c.ReachNS
	}
	return c
}

// reached marks the moment no task runs any more.
func (p *activePause) reached() {
	l := &p.runtime.pauses
	l.mu.Lock()
	defer l.mu.Unlock()
	p.step = time.Now()
	p.ReachNS = int64(p.step.Sub(p.At))
}

// took notes the batch a sweep took from the queue.
func (p *activePause) took(waifs []finalization.PendingWaif, anonymous int, since time.Time) {
	l := &p.runtime.pauses
	l.mu.Lock()
	defer l.mu.Unlock()
	p.batch = waifs
	p.sweep = SweepSize{Waifs: len(waifs), Anonymous: anonymous}
	if !since.IsZero() {
		p.sweep.QueuedNS = int64(time.Since(since))
	}
	p.Sweep = &p.sweep
}

// part ends a step of the work that began where the last one ended.
func (p *activePause) part(name string) {
	l := &p.runtime.pauses
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if p.Parts == nil {
		p.Parts = p.parts[:0]
	}
	p.Parts = append(p.Parts, PausePart{Name: name, NS: int64(now.Sub(p.step))})
	p.step = now
	p.sweep.Recycled = p.recycled
}

// giveUp marks a pause that the running tasks did not let happen.
func (p *activePause) giveUp() {
	running := p.runtime.runningTasks()
	l := &p.runtime.pauses
	l.mu.Lock()
	defer l.mu.Unlock()
	p.GaveUp, p.Running = true, running
}

// release marks the moment tasks may run again.
func (p *activePause) release() {
	l := &p.runtime.pauses
	l.mu.Lock()
	defer l.mu.Unlock()
	if p.released {
		return
	}
	p.released = true
	total := time.Since(p.At)
	if p.step.IsZero() {
		p.ReachNS = int64(total)
	}
	p.StoppedNS = int64(total) - p.ReachNS
}

// finish files the pause. Call it once tasks run again: counting a large batch
// takes time.
func (p *activePause) finish() {
	p.release()
	distinct := make(map[types.WaifIdentity]struct{})
	for _, entry := range p.batch {
		distinct[entry.Waif.WaifIdentity()] = struct{}{}
	}
	l := &p.runtime.pauses
	l.mu.Lock()
	p.batch = nil
	p.sweep.Distinct = len(distinct)
	l.current = slices.DeleteFunc(l.current, func(q *activePause) bool { return q == p })
	if len(l.current) == 0 {
		l.timer.Stop()
	}
	if l.totals == nil {
		l.totals = make(map[PauseKind]*PauseTotals)
	}
	sum := l.totals[p.Kind]
	if sum == nil {
		sum = &PauseTotals{Kind: p.Kind}
		l.totals[p.Kind] = sum
	}
	sum.Count++
	if p.GaveUp {
		sum.GaveUp++
	}
	sum.TotalNS += p.total()
	sum.ReachNS += p.ReachNS
	sum.LongestNS = max(sum.LongestNS, p.total())
	if len(l.recent) == recentPauses {
		l.recent = slices.Delete(l.recent, 0, 1)
	}
	l.recent = append(l.recent, p.Pause)
	at, _ := slices.BinarySearchFunc(l.longest, p.total(), func(q Pause, total int64) int { return cmp.Compare(total, q.total()) })
	if at < longestPauses {
		l.longest = slices.Insert(l.longest, at, p.Pause)
		l.longest = l.longest[:min(len(l.longest), longestPauses)]
	}
	l.mu.Unlock()
	if time.Duration(p.total()) >= longPause {
		p.warn("tasks paused")
	}
}

func (p *Pause) warn(msg string) {
	attrs := []slog.Attr{
		slog.String("kind", string(p.Kind)),
		slog.Duration("total", time.Duration(p.total())),
		slog.Duration("reach", time.Duration(p.ReachNS)),
		slog.Duration("stopped", time.Duration(p.StoppedNS)),
		slog.Bool("gave_up", p.GaveUp),
	}
	if len(p.Parts) != 0 {
		parts := make([]any, 0, len(p.Parts))
		for _, part := range p.Parts {
			parts = append(parts, slog.Duration(part.Name, time.Duration(part.NS)))
		}
		attrs = append(attrs, slog.Group("parts", parts...))
	}
	if p.Sweep != nil {
		attrs = append(attrs, slog.Any("sweep", p.Sweep))
	}
	if len(p.Running) != 0 {
		attrs = append(attrs, slog.Any("running", p.Running))
	}
	slog.LogAttrs(context.Background(), slog.LevelWarn, msg, attrs...)
}

// PauseReport reads the pause report.
func (s *Runtime) PauseReport() PauseReport {
	var report PauseReport
	s.lifecycle.Mu.Lock()
	report.Queue = SweepSize{Waifs: len(s.lifecycle.PendingWaifs), Anonymous: len(s.lifecycle.PendingAnonGC)}
	if since := s.lifecycle.PendingSince; !since.IsZero() {
		report.Queue.QueuedNS = int64(time.Since(since))
	}
	s.lifecycle.Mu.Unlock()
	l := &s.pauses
	report.SkippedSweeps = l.skipped.Load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.current {
		report.Current = append(report.Current, p.snapshot())
	}
	for _, sum := range l.totals {
		report.Totals = append(report.Totals, *sum)
	}
	slices.SortFunc(report.Totals, func(a, b PauseTotals) int { return cmp.Compare(b.TotalNS, a.TotalNS) })
	report.Longest = slices.Clone(l.longest)
	report.Recent = slices.Clone(l.recent)
	return report
}

// What a task holding an execution lease is doing, for a report on why it did
// not stop. A task writes its own.
const (
	doingRun int32 = iota
	doingWaitTurn
	doingWaitGate
	doingCommit
	doingWaitRetry
)

var doingNames = [...]string{
	doingRun:       "running",
	doingWaitTurn:  "waiting for a turn",
	doingWaitGate:  "waiting for the exclusive commit gate",
	doingCommit:    "committing",
	doingWaitRetry: "waiting for another task's retry",
}

// runningTasks lists the leases that are not parked for the sweep.
func (s *Runtime) runningTasks() []RunningTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	var running []RunningTask
	for id, count := range s.lifecycle.ExecutingTasks {
		if count == 1 && s.gcParked[id] != nil {
			continue
		}
		task := RunningTask{TaskID: id, This: types.ObjNothing}
		if t := s.leasedTasks[id]; t != nil {
			task.This, task.Verb = t.This, t.VerbName
			task.Doing = doingNames[t.doing.Load()]
			if count > 1 {
				task.Doing = "inside a nested call, " + task.Doing
			}
		}
		running = append(running, task)
	}
	slices.SortFunc(running, func(a, b RunningTask) int { return cmp.Compare(a.TaskID, b.TaskID) })
	return running
}
