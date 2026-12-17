package engine

import (
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// The index must leave out exactly the tasks a scan of every unfinished task
// skips, and name the same next deadline, after any sequence of transitions.
func TestParkedIndexMatchesFullScan(t *testing.T) {
	for seed := range uint64(40) {
		rng := rand.New(rand.NewPCG(seed, 1))
		m := NewTaskManager()
		base := time.Now()
		now := base
		var tasks []*Task
		for step := range 600 {
			if len(tasks) < 5 || rng.IntN(8) == 0 {
				created := NewTask(int64(len(tasks)+1), 0, 1000, 1)
				if rng.IntN(2) == 0 {
					created.Suspend(time.Duration(rng.IntN(100)) * time.Second)
				} else {
					created.SetState(task.TaskQueued)
				}
				m.RegisterTask(created)
				tasks = append(tasks, created)
			}
			picked := tasks[rng.IntN(len(tasks))]
			switch rng.IntN(13) {
			case 0:
				picked.Suspend(time.Duration(1+rng.IntN(100)) * time.Second)
			case 1:
				picked.SuspendIndefinite()
			case 2:
				picked.Resume(types.NewInt(1))
			case 3:
				picked.SetSuspendedWakeTime(base.Add(time.Duration(rng.IntN(200)) * time.Second))
			case 4:
				picked.StartExecution()
			case 5, 6:
				picked.SetExecutionActive(false)
			case 7:
				picked.ResumeDue(now)
			case 8:
				picked.SuspendExec("x", nil)
			case 9:
				picked.CompleteExec(types.NewInt(1))
			case 10:
				picked.ResumeAndClaim(types.NewInt(1))
			case 11:
				if rng.IntN(4) == 0 {
					picked.Kill()
				} else if rng.IntN(8) == 0 {
					m.RemoveTask(picked.ID)
				}
			case 12:
				now = now.Add(time.Duration(rng.IntN(5)) * time.Second)
			}

			want := make(map[*Task]bool)
			var next time.Time
			for _, other := range m.Unfinished() {
				wake, parked := other.ParkedWake()
				if !parked || !wake.IsZero() && !wake.After(now) {
					want[other] = true
				} else if !wake.IsZero() && (next.IsZero() || wake.Before(next)) {
					next = wake
				}
			}
			awake := m.Awake(now)
			for _, other := range awake {
				if !want[other] {
					t.Fatalf("seed %d step %d: task %d is asleep or finished but was returned", seed, step, other.ID)
				}
				delete(want, other)
			}
			if len(want) != 0 {
				t.Fatalf("seed %d step %d: %d awake tasks were left out", seed, step, len(want))
			}
			if got := m.NextParkedWake(); !got.Equal(next) {
				t.Fatalf("seed %d step %d: next parked wake %v, want %v", seed, step, got, next)
			}
		}
	}
}

func BenchmarkSchedulingWithSleepingWorld(b *testing.B) {
	m := NewTaskManager()
	for i := range 5000 {
		sleeping := NewTask(int64(i+1), 0, 1000, 1)
		sleeping.Suspend(time.Hour)
		m.RegisterTask(sleeping)
	}
	s := newScheduler(2, func(*Task) bool { return true }, func(*Task) error { return nil })
	b.Cleanup(s.Stop)
	now := time.Now()
	b.Run("scan", func(b *testing.B) {
		for b.Loop() {
			s.Ready(now, m.Unfinished())
			s.NextWake(now, m.Unfinished())
		}
	})
	b.Run("index", func(b *testing.B) {
		for b.Loop() {
			s.Ready(now, m.Awake(now))
			s.NextWakeWithParked(now, m.Awake(now), m.NextParkedWake())
		}
	})
}

// A filed task must come back after any change to it or to its readier, even
// one that races the filing, or it would wait forever.
func TestFiledTasksReturnOnConcurrentChange(t *testing.T) {
	m := NewTaskManager()
	parent := NewTask(1, 0, 1000, 1)
	parent.SetState(task.TaskQueued)
	m.RegisterTask(parent)
	var children []*Task
	for i := range 8 {
		child := NewTask(int64(i+2), 0, 1000, 1)
		child.SetState(task.TaskQueued)
		child.SetReadier(&parent.State)
		m.RegisterTask(child)
		children = append(children, child)
	}

	stop := make(chan struct{})
	var changing sync.WaitGroup
	changing.Go(func() {
		for active := true; ; active = !active {
			select {
			case <-stop:
				return
			default:
				parent.SetExecutionActive(active)
				// Leave room for a filing between two changes.
				time.Sleep(time.Microsecond)
			}
		}
	})
	for _, child := range children {
		changing.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if child.ReserveAdmission() {
					child.ReleaseAdmission()
				}
				time.Sleep(time.Microsecond)
			}
		})
	}
	filings, refused := 0, 0
	for deadline := time.Now().Add(500 * time.Millisecond); time.Now().Before(deadline); {
		for _, child := range children {
			changes, parentChanges := child.filedMark.changes.Load(), parent.filedMark.changes.Load()
			now := time.Now()
			if at := child.ReadyDeadline(now); at.IsZero() || at.After(now) {
				continue
			}
			if m.File(child, changes, parent, parentChanges) {
				filings++
			} else if !child.filedMark.filedNow(m) {
				refused++
			}
		}
		m.TakeReturned()
		for _, child := range children {
			if stale := filedButNotReady(m, child, parent); stale {
				t.Fatalf("task %d is filed but was not ready when filed", child.ID)
			}
		}
	}
	close(stop)
	changing.Wait()
	t.Logf("%d filings, %d refused", filings, refused)
	if filings == 0 || refused == 0 {
		t.Fatalf("%d filings and %d refusals, want both", filings, refused)
	}

	// Everything still filed must be exactly what a fresh look calls ready.
	parent.SetExecutionActive(false)
	awake := make(map[*Task]bool)
	for _, other := range m.Awake(time.Now()) {
		awake[other] = true
	}
	for _, child := range children {
		if awake[child] == child.filedMark.filed {
			t.Errorf("task %d: awake %v, filed %v", child.ID, awake[child], child.filedMark.filed)
		}
		changes := child.filedMark.changes.Load()
		if !child.filedMark.filed && !m.File(child, changes, parent, parent.filedMark.changes.Load()) {
			t.Errorf("task %d could not be filed at rest", child.ID)
		}
	}
	m.TakeReturned()
	parent.SetExecutionActive(true)
	if got := len(m.TakeReturned()); got != len(children) {
		t.Errorf("%d tasks returned when their readier started, want %d", got, len(children))
	}
	children[0].Kill()
	for _, other := range m.Awake(time.Now()) {
		if other == children[0] {
			t.Error("a killed task is still awake")
		}
	}
}

func (f *filedMark) filedNow(m *TaskManager) bool {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	return f.filed
}

// filedButNotReady holds both tasks still while comparing the index with them.
func filedButNotReady(m *TaskManager, child, parent *Task) bool {
	parent.Mu.RLock()
	defer parent.Mu.RUnlock()
	child.Mu.RLock()
	defer child.Mu.RUnlock()
	ready := child.Status == task.TaskQueued && !child.ReadinessSnapshotLocked().AdmissionPending && !parent.ExecutionActiveLocked()
	return child.filedMark.filedNow(m) && !ready
}
