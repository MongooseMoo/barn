package engine

import (
	"cmp"
	"maps"
	"math/bits"
	"slices"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
)

// turnLedger follows each ready task's turn from the scan that found it ready
// to its start, across grants that did not become a start. It is off (nil)
// unless TrackTurns was called. The scheduler's mutex guards it.
type turnLedger struct {
	open  map[int64]*openTurn // by backlogMark.sequence
	kinds map[TurnKind]*TurnStats
	waits [2]TurnWaits // of started turns: background, then a player's command
	ended int64
}

// TurnWaits counts how long turns waited from ready to started. Buckets[n]
// counts the waits below 1<<n microseconds that no earlier bucket counts.
type TurnWaits struct {
	Count   int64
	Max     time.Duration
	Buckets [40]int64
}

func (w *TurnWaits) add(d time.Duration) {
	w.Count++
	w.Max = max(w.Max, d)
	w.Buckets[min(bits.Len64(uint64(max(d, 0)/time.Microsecond)), len(w.Buckets)-1)]++
}

// AtMost returns a bound that the given share of the waits did not exceed.
func (w TurnWaits) AtMost(share float64) time.Duration {
	need, seen := int64(float64(w.Count)*share), int64(0)
	for n, count := range w.Buckets {
		if seen += count; seen > need || seen == w.Count {
			return min(time.Microsecond<<n, w.Max)
		}
	}
	return w.Max
}

// TurnWaits returns the ready-to-start waits of background turns and of the
// turns a player's command waited for.
func (s *Runtime) TurnWaits() (background, command TurnWaits) {
	s.scheduler.mu.Lock()
	defer s.scheduler.mu.Unlock()
	if l := s.scheduler.turns; l != nil {
		return l.waits[0], l.waits[1]
	}
	return
}

type openTurn struct {
	task       *Task
	kind       TurnKind
	bypassed   int64
	lastWinner admission.Key // whose task last started ahead of it
}

// TurnKind is what the ledger counts by. Verbs past maxTurnKinds share the
// empty name.
type TurnKind struct {
	Command bool // a player's command waits for it
	Verb    string
}

const maxTurnKinds = 128

// TurnStats counts the turns of one kind. Every turn that became ready has
// started, was canceled or is still open.
type TurnStats struct {
	Ready, Asked, Started, Returned, Canceled int64
	// Open turns, and the most younger turns that started ahead of one. Both
	// cover open turns when read.
	Open, MaxBypass int64
	// Where the started turns waited: from due until a scan found them, then by
	// the last reason a scan left them, then for a permit asked for.
	Due, Capacity, Permit, Held, Grant time.Duration
	Longest                            TurnDecision
}

// TurnDecision is the state in which a turn started.
type TurnDecision struct {
	TaskID   int64
	Waited   time.Duration
	Bypassed int64
	// Dispatched slices, those of them lending their permit, permits out,
	// requests waiting for one, and turns open.
	Workers, Lending, Permits, Waiting, Open int
	// Service charged to the task's principal, and to that of the last task
	// that started ahead of it.
	Service, WinnerService time.Duration
}

// TrackTurns starts the turn ledger. It follows the tasks found ready from now on.
func (s *Runtime) TrackTurns() {
	s.scheduler.mu.Lock()
	defer s.scheduler.mu.Unlock()
	s.scheduler.turns = &turnLedger{open: make(map[int64]*openTurn), kinds: make(map[TurnKind]*TurnStats)}
	s.scheduler.backlog.numbered = s.scheduler.turns.ready
}

// Turns returns the ledger's counts and how many dispatched slices have ended.
func (s *Runtime) Turns() (kinds map[TurnKind]TurnStats, ended int64) {
	s.scheduler.mu.Lock()
	defer s.scheduler.mu.Unlock()
	l := s.scheduler.turns
	if l == nil {
		return nil, 0
	}
	kinds = make(map[TurnKind]TurnStats, len(l.kinds))
	for sequence, turn := range l.open {
		// A task killed while it waited leaves no event here.
		if state := turn.task.GetState(); state == task.TaskKilled || state == task.TaskCompleted {
			l.canceled(sequence)
		}
	}
	for kind, stats := range l.kinds {
		kinds[kind] = *stats
	}
	for _, turn := range l.open {
		stats := kinds[turn.kind]
		stats.Open++
		stats.MaxBypass = max(stats.MaxBypass, turn.bypassed)
		kinds[turn.kind] = stats
	}
	return kinds, l.ended
}

func (l *turnLedger) ready(t *Task) {
	kind := TurnKind{Command: t.FromCommand, Verb: taskRuntimeIdentity(t).Verb}
	if l.kinds[kind] == nil {
		if len(l.kinds) >= maxTurnKinds {
			kind.Verb = ""
		}
		if l.kinds[kind] == nil {
			l.kinds[kind] = &TurnStats{}
		}
	}
	l.kinds[kind].Ready++
	l.open[t.backlogMark.sequence] = &openTurn{task: t, kind: kind}
}

func (l *turnLedger) asked(sequence int64) {
	if l != nil && l.open[sequence] != nil {
		l.kinds[l.open[sequence].kind].Asked++
	}
}

func (l *turnLedger) returned(sequence int64) {
	if l != nil && l.open[sequence] != nil {
		l.kinds[l.open[sequence].kind].Returned++
	}
}

func (l *turnLedger) canceled(sequence int64) {
	if l != nil && l.open[sequence] != nil {
		l.kinds[l.open[sequence].kind].Canceled++
		delete(l.open, sequence)
	}
}

func (l *turnLedger) sliceEnded() {
	if l != nil {
		l.ended++
	}
}

// started closes the turn. delays is nil for a task run by a synchronous batch.
func (l *turnLedger) started(s *scheduler, sequence int64, delays *dispatchWait, grant time.Duration) {
	if l == nil || l.open[sequence] == nil {
		return
	}
	turn := l.open[sequence]
	delete(l.open, sequence)
	key := backgroundAdmissionKey(turn.task)
	for other, waiting := range l.open {
		if other < sequence {
			waiting.bypassed++
			waiting.lastWinner = key
		}
	}
	stats := l.kinds[turn.kind]
	stats.Started++
	stats.MaxBypass = max(stats.MaxBypass, turn.bypassed)
	stats.Grant += grant
	waited := grant
	if delays != nil {
		stats.Due += delays.elapsed[dispatchDue]
		stats.Capacity += delays.elapsed[dispatchCapacity]
		stats.Permit += delays.elapsed[dispatchAdmission]
		stats.Held += delays.elapsed[dispatchHeld]
		for _, d := range delays.elapsed {
			waited += d
		}
	}
	if turn.kind.Command {
		l.waits[1].add(waited)
	} else {
		l.waits[0].add(waited)
	}
	if waited <= stats.Longest.Waited {
		return
	}
	stats.Longest = TurnDecision{TaskID: turn.task.ID, Waited: waited, Bypassed: turn.bypassed, Workers: s.inFlight, Open: len(l.open)}
	if s.admission != nil {
		now := s.admission.Snapshot()
		stats.Longest.Permits, stats.Longest.Waiting, stats.Longest.Lending = now.Active, now.Queued, now.Preempted
		stats.Longest.Service = s.admission.PrincipalService(key)
		if turn.bypassed != 0 {
			stats.Longest.WinnerService = s.admission.PrincipalService(turn.lastWinner)
		}
	}
}

// slowestTurns orders kinds by the total time their started turns waited.
func slowestTurns(kinds map[TurnKind]TurnStats) []TurnKind {
	return slices.SortedFunc(maps.Keys(kinds), func(a, b TurnKind) int {
		return cmp.Or(cmp.Compare(kinds[b].waited(), kinds[a].waited()), cmp.Compare(a.Verb, b.Verb))
	})
}

func (t TurnStats) waited() time.Duration {
	return t.Due + t.Capacity + t.Permit + t.Held + t.Grant
}
