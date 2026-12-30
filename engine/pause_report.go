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
	// GaveUp marks a pause that ended because Running did not stop in time.
	GaveUp  bool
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
// Waifs entries name, QueuedNS how long the oldest entry had waited, and
// Recycled how many WAIFs the sweep recycled.
type SweepSize struct {
	Waifs, Distinct, Anonymous, Recycled int
	QueuedNS                             int64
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
	Current       *Pause `json:",omitempty"`
	CurrentNS     int64  `json:",omitempty"`
	Totals        []PauseTotals
	SkippedSweeps int64
	Queue         SweepSize
	Longest       []Pause
	Recent        []Pause // newest last
}

type pauseLog struct {
	mu      sync.Mutex
	current *activePause
	totals  map[PauseKind]*PauseTotals
	longest []Pause
	recent  []Pause
	skipped atomic.Int64
}

// activePause is a pause under way. Only the goroutine that stops the tasks
// uses it; pauseLog.current lets a report read what never changes in it.
type activePause struct {
	Pause
	log      *pauseLog
	step     time.Time // the end of the last part
	released bool
	batch    []finalization.PendingWaif
}

// begin starts a pause that asked the tasks to stop at start.
func (l *pauseLog) begin(kind PauseKind, start time.Time) *activePause {
	p := &activePause{Pause: Pause{Kind: kind, At: start}, log: l}
	l.mu.Lock()
	l.current = p
	l.mu.Unlock()
	return p
}

// reached marks the moment no task runs any more.
func (p *activePause) reached() {
	p.step = time.Now()
	p.ReachNS = int64(p.step.Sub(p.At))
}

// part ends a step of the work that began where the last one ended.
func (p *activePause) part(name string) {
	now := time.Now()
	p.Parts = append(p.Parts, PausePart{Name: name, NS: int64(now.Sub(p.step))})
	p.step = now
}

// giveUp marks a pause that the running tasks did not let happen.
func (p *activePause) giveUp(running []RunningTask) {
	p.GaveUp, p.Running = true, running
}

// release marks the moment tasks may run again.
func (p *activePause) release() {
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
	if p.Sweep != nil {
		distinct := make(map[types.WaifIdentity]struct{})
		for _, entry := range p.batch {
			distinct[entry.Waif.WaifIdentity()] = struct{}{}
		}
		p.Sweep.Waifs, p.Sweep.Distinct = len(p.batch), len(distinct)
		p.batch = nil
	}
	l := p.log
	l.mu.Lock()
	if l.current == p {
		l.current = nil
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
		p.log.warn(&p.Pause)
	}
}

func (l *pauseLog) warn(p *Pause) {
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
	slog.LogAttrs(context.Background(), slog.LevelWarn, "tasks paused", attrs...)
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
	if p := l.current; p != nil {
		report.Current = &Pause{Kind: p.Kind, At: p.At}
		report.CurrentNS = int64(time.Since(p.At))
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
