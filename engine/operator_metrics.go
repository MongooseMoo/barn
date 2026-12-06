package engine

import (
	"time"

	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
)

// Recorder receives bounded observations from the runtime owners.
type Recorder interface {
	TaskStarted(metrics.TaskKind)
	TaskCompleted(metrics.TaskKind, metrics.TaskOutcome, time.Duration)
	TaskQueueWait(metrics.TaskKind, time.Duration)
	PanicRecovered()
	SweepFinished(time.Duration, bool)
}

// SetMetrics installs the recorder before the runtime registers its first task.
func (s *Runtime) SetMetrics(recorder Recorder) {
	s.metrics = recorder
	s.taskManager.metrics = recorder
}

func (s *Runtime) TaskCounts() metrics.TaskCounts {
	var counts metrics.TaskCounts
	for _, t := range s.taskManager.Unfinished() {
		counts.Live++
		state := t.ReadinessSnapshot()
		switch {
		case state.ExecutionActive:
			counts.Running++
		case state.State == task.TaskQueued.String():
			counts.Queued++
		case state.State == task.TaskSuspended.String():
			counts.Suspended++
		}
	}
	return counts
}

type taskMeasurement struct {
	kind               metrics.TaskKind
	registeredAt       time.Time
	queuedAt, activeAt time.Time
	active             time.Duration
	outcome            metrics.TaskOutcome
	terminal           bool
}

// TaskBecameQueued is called with State.Mu held. The eligibility time is
// clamped to a future fork deadline when the dispatcher claims the task.
func (t *Task) TaskBecameQueued(eligibleAt time.Time) {
	if t.measurement != nil {
		if eligibleAt.IsZero() {
			eligibleAt = time.Now()
		}
		if eligibleAt.Before(t.measurement.registeredAt) {
			eligibleAt = t.measurement.registeredAt
		}
		t.measurement.queuedAt = eligibleAt
	}
}

// TaskExecutionChanged is called under State.Mu at the physical lease boundary.
func (t *Task) TaskExecutionChanged(active bool, readier *task.State) {
	measurement := t.measurement
	if measurement == nil || t.catalog == nil {
		return
	}
	now := time.Now()
	if !active {
		if !measurement.activeAt.IsZero() {
			measurement.active += now.Sub(measurement.activeAt)
			measurement.activeAt = time.Time{}
			t.RecordExecutionHandoff(now)
		}
		if !measurement.queuedAt.IsZero() && now.After(measurement.queuedAt) {
			measurement.queuedAt = now
		}
		return
	}
	measurement.activeAt = now
	if ready := measurement.queuedAt; !ready.IsZero() {
		if t.StartTime.After(ready) && !t.StartTime.Equal(task.IndefiniteSuspendStartTime) {
			ready = t.StartTime
		}
		if t.WakeTime.After(ready) && !t.WakeTime.After(now) {
			ready = t.WakeTime
		}
		if readier != nil && readier != &t.State && readier.ID != 0 {
			if handoff := readier.ExecutionHandoff(); handoff.After(ready) {
				ready = handoff
			}
		}
		t.catalog.metrics.TaskQueueWait(measurement.kind, max(0, now.Sub(ready)))
		measurement.queuedAt = time.Time{}
	}
}

func (t *Task) setMetricOutcome(outcome metrics.TaskOutcome) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.measurement != nil {
		t.measurement.outcome = outcome
	}
}

// finishMeasuredTask runs at settlement under State.Mu.
func (t *Task) finishMeasuredTask(canceled bool) {
	m := t.measurement
	if m == nil || m.terminal {
		return
	}
	m.terminal = true
	if canceled {
		m.outcome = metrics.TaskKilled
	} else if t.Status == task.TaskCompleted {
		m.outcome = metrics.TaskOK
	}
	t.catalog.metrics.TaskCompleted(m.kind, m.outcome, m.active)
}

func (s *Runtime) noteRecoveredPanic() {
	if s.metrics != nil {
		s.metrics.PanicRecovered()
	}
}
