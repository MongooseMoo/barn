package engine

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// TestBypassAppliedAtCandidateSelectionAndAdmission verifies that under
// sustained contention where cheap principals keep the dispatcher's parked set
// full (len(parked) >= workers), heavy-service principals waiting in the
// scheduler's backlog still enter admission and run within a bounded number of
// compatible starts, rotating ties and skipping held tasks.
func TestBypassAppliedAtCandidateSelectionAndAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			workers    = 4
			cheapCount = 8
			heavyCount = 2
			steps      = 60
		)
		m := NewTaskManager()
		ctl := admission.New(admission.Options{Limit: workers})
		var (
			mu          sync.Mutex
			started     []types.ObjID
			heavyStarts = map[types.ObjID]int{}
			release     = make(chan struct{}, 256)
		)

		s := newWorkerScheduler(workers, func(*Task) bool { return true }, func(*Task, *task.CPUWorker) error { return nil })
		defer s.Stop()
		s.index = m
		s.admission = ctl
		s.backlog.grants = ctl.Grants
		s.notify = m.NotifyScheduleChange
		s.SetCatalog(func() []*Task { return m.Awake(time.Now()) })
		s.SetOrdering(func(tasks []*Task) { orderByAdmission(ctl, tasks) })
		s.runAdmitted = func(tk *Task, _ *task.CPUWorker, scope *admission.Scope, _ time.Duration) error {
			mu.Lock()
			started = append(started, tk.Programmer)
			if tk.Programmer >= 100 {
				heavyStarts[tk.Programmer]++
			}
			mu.Unlock()
			<-release
			scope.Start()
			// Charge 1ms to every completed slice.
			time.Sleep(time.Millisecond)
			scope.Finish()
			tk.SetState(task.TaskCompleted)
			return nil
		}

		// Hold one cheap anchor active so the watermark stays at 0 while we
		// charge heavy principals 100 and 101.
		anchor, err := ctl.Acquire(t.Context(), admission.Key{Principal: 1, Class: admission.Background})
		if err != nil {
			t.Fatal(err)
		}
		for i := range heavyCount {
			r, err := ctl.Acquire(t.Context(), admission.Key{Principal: int64(100 + i), Class: admission.Background})
			if err != nil {
				t.Fatal(err)
			}
			r.Finish(10*time.Second, 0)
		}
		anchor.Finish(0, 0)

		nextID := int64(1)
		addTask := func(prog types.ObjID) *Task {
			id := nextID
			nextID++
			tk := newTestTask(id, prog)
			m.RegisterTask(tk)
			s.Enqueue(tk)
			return tk
		}
		dispatch := func() {
			s.Dispatch(time.Now(), nil, (*Task).ReserveAdmission, func(schedulerResult) {})
		}

		// Queue one task per heavy principal and two per cheap principal so
		// the dispatcher fills all workers and parked slots with cheap work.
		for i := range cheapCount {
			addTask(types.ObjID(1 + i))
			addTask(types.ObjID(1 + i))
		}
		for i := range heavyCount {
			addTask(types.ObjID(100 + i))
		}
		dispatch()
		synctest.Wait()

		// Keep replenishing cheap and heavy tasks as slices finish.
		for step := range steps {
			release <- struct{}{}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			// Replenish cheap work so contention stays sustained.
			addTask(types.ObjID(1 + step%cheapCount))
			for i := range heavyCount {
				prog := types.ObjID(100 + i)
				mu.Lock()
				n := heavyStarts[prog]
				mu.Unlock()
				if n > 0 {
					// Keep at least one task queued for each heavy principal.
					addTask(prog)
				}
			}
			dispatch()
			synctest.Wait()
		}

		// Drain remaining in-flight slices.
		for range 128 {
			select {
			case release <- struct{}{}:
			default:
			}
		}
		synctest.Wait()

		mu.Lock()
		defer mu.Unlock()
		for i := range heavyCount {
			prog := types.ObjID(100 + i)
			firstIdx := -1
			maxGap := 0
			lastIdx := -1
			for idx, p := range started {
				if p == prog {
					if firstIdx < 0 {
						firstIdx = idx
					} else if gap := idx - lastIdx - 1; gap > maxGap {
						maxGap = gap
					}
					lastIdx = idx
				}
			}
			t.Logf("heavy principal #%d: starts=%d firstStart=%d maxGap=%d totalStarts=%d",
				prog, heavyStarts[prog], firstIdx, maxGap, len(started))
			if heavyStarts[prog] == 0 {
				t.Errorf("heavy principal #%d was starved in backlog (0 starts out of %d)", prog, len(started))
			}
			// With candidate-selection + admission aging (1 per width=4 grants
			// across 2 heavy principals), firstStart and maxGap must stay small.
			const bound = workers * (heavyCount + 4)
			if firstIdx > bound {
				t.Errorf("heavy principal #%d first start at %d exceeds bound %d", prog, firstIdx, bound)
			}
			if maxGap > bound {
				t.Errorf("heavy principal #%d max gap %d exceeds bound %d", prog, maxGap, bound)
			}
		}
	})
}

func newTestTask(id int64, programmer types.ObjID) *Task {
	t := &Task{
		State: task.State{
			ID:         id,
			Programmer: programmer,
			StartTime:  time.Now().Add(-time.Second),
		},
	}
	t.SetState(task.TaskQueued)
	return t
}
