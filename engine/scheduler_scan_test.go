package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

func TestDispatchStopsClassifyingAtCapacity(t *testing.T) {
	for _, crowded := range []bool{false, true} {
		t.Run(map[bool]string{false: "independent", true: "crowded"}[crowded], func(t *testing.T) {
			now := time.Now()
			release := make(chan struct{})
			var probes int
			s := newScheduler(2, func(*Task) bool {
				probes++
				return true
			}, func(*Task) error { <-release; return nil })
			defer s.Stop()
			defer close(release)
			if crowded {
				s.affinity = func(*Task) AffinityKey { return AffinityKey{AffinityRoom, 1} }
			}
			var tasks []*Task
			for i := 1; i <= 10; i++ {
				job := testTask(int64(i), now)
				s.Enqueue(job)
				tasks = append(tasks, job)
			}
			claim := func(*Task) bool { return true }
			done := func(schedulerResult) {}
			if n := s.Dispatch(now, tasks, claim, done); n != 2 {
				t.Fatalf("started %d, want 2", n)
			}
			want := 2
			if crowded {
				want = len(tasks) + 1 // initial room scan, then one spare slot
			}
			if probes != want {
				t.Errorf("classified %d tasks, want %d", probes, want)
			}
			probes = 0
			if n := s.Dispatch(now, tasks, claim, done); n != 0 || probes != 0 {
				t.Errorf("full pool started %d and classified %d", n, probes)
			}
			if pending := s.Ready(now, tasks); !slices.Equal(pending, tasks[2:]) {
				t.Fatal("retained work changed order or membership")
			}
		})
	}
}

func BenchmarkDispatchFullPool(b *testing.B) {
	release := make(chan struct{})
	s := newScheduler(32, taskIsConflictRetryable, func(*Task) error { <-release; return nil })
	defer s.Stop()
	defer close(release)
	s.SetLane(forkFirstRunLane)
	now := time.Now()
	catalog := make([]*Task, 5000)
	for i := range catalog {
		job := testTask(int64(i+1), now)
		job.IsForked = true
		job.ForkInfo = &types.ForkInfo{ThisObj: types.ObjID(i + 1), Verb: "set_wakeup"}
		job.SetVM(&vm.VM{})
		catalog[i] = job
		s.Enqueue(job)
	}
	claim := (*Task).ReserveAdmission
	done := func(schedulerResult) {}
	if n := s.Dispatch(now, catalog, claim, done); n != s.workers {
		b.Fatalf("started %d, want full pool", n)
	}
	b.ReportAllocs()
	for b.Loop() {
		if n := s.Dispatch(now, catalog, claim, done); n != 0 {
			b.Fatalf("started %d", n)
		}
	}
}

// The runtime's own ordering, over a backlog shared by several programmers.
func BenchmarkDispatchFullPoolOrdered(b *testing.B) {
	release := make(chan struct{})
	s := newScheduler(32, taskIsConflictRetryable, func(*Task) error { <-release; return nil })
	defer s.Stop()
	defer close(release)
	s.SetLane(forkFirstRunLane)
	controller := admission.New(admission.Options{Limit: 32})
	s.SetOrdering(func(tasks []*Task) { orderByAdmission(controller, tasks) })
	now := time.Now()
	catalog := make([]*Task, 5000)
	for i := range catalog {
		job := testTask(int64(i+1), now)
		job.IsForked = true
		job.Programmer = types.ObjID(i%8 + 10)
		job.ForkInfo = &types.ForkInfo{ThisObj: types.ObjID(i + 1), Verb: "set_wakeup"}
		job.SetVM(&vm.VM{})
		catalog[i] = job
		s.Enqueue(job)
	}
	claim := (*Task).ReserveAdmission
	done := func(schedulerResult) {}
	if n := s.Dispatch(now, catalog, claim, done); n != s.workers {
		b.Fatalf("started %d, want full pool", n)
	}
	b.ReportAllocs()
	for b.Loop() {
		if n := s.Dispatch(now, catalog, claim, done); n != 0 {
			b.Fatalf("started %d", n)
		}
	}
}

func BenchmarkSchedulingScansWithParkedTasks(b *testing.B) {
	s := newScheduler(2, func(*Task) bool { return true }, func(*Task) error { return nil })
	b.Cleanup(s.Stop)
	now := time.Now()
	catalog := make([]*Task, 5000)
	for i := range catalog {
		candidate := testTask(int64(i+1), now)
		candidate.Suspend(time.Hour)
		catalog[i] = candidate
	}
	want := catalog[0].WakeTime
	b.ReportAllocs()
	for b.Loop() {
		if ready := s.Ready(now, catalog); len(ready) != 0 {
			b.Fatalf("selected %d parked tasks", len(ready))
		}
		if wake := s.NextWake(now, catalog); !wake.Equal(want) {
			b.Fatalf("next wake = %v, want %v", wake, want)
		}
	}
}

func TestParkedSuspensionScansRespectTimerUpdatesAndExistingOrder(t *testing.T) {
	s := newScheduler(2, func(*Task) bool { return true }, func(*Task) error { return nil })
	t.Cleanup(s.Stop)
	now := time.Now()
	earliest := testTask(1, now)
	earliest.Suspend(time.Hour)
	later := testTask(2, now)
	later.Suspend(2 * time.Hour)
	reader := testTask(3, now)
	reader.SetReadingPlayer(7)
	reader.SuspendIndefinite()
	catalog := []*Task{earliest, later, reader}
	want := earliest.WakeTime

	later.Mu.Lock()
	reader.Mu.Lock()
	done := make(chan time.Time, 1)
	go func() {
		s.Ready(now, catalog)
		done <- s.NextWake(now, catalog)
	}()
	select {
	case got := <-done:
		reader.Mu.Unlock()
		later.Mu.Unlock()
		if !got.Equal(want) {
			t.Fatalf("next wake = %v, want %v", got, want)
		}
	case <-time.After(5 * time.Second):
		reader.Mu.Unlock()
		later.Mu.Unlock()
		<-done
		t.Fatal("readiness scan locked a later timer or indefinite reader")
	}

	queued := testTask(4, now)
	s.Enqueue(queued)
	if !later.SetSuspendedWakeTime(now.Add(-time.Second)) {
		t.Fatal("could not update the suspended timer")
	}
	earliest.Kill()
	catalog = append(catalog, queued)
	ready := s.Ready(now, catalog)
	if len(ready) != 2 || ready[0] != queued || ready[1] != later {
		t.Fatalf("ready = %v, want queued work followed by the due suspension", ready)
	}
	if !reader.ResumeReadingAndClaim(7, types.NewStr("input")) {
		t.Fatal("indefinite reader did not wake for its explicit input")
	}
}

// A world can hold hundreds of delayed forks. A scheduling scan runs under the
// scheduler's lock on every dispatch and every wake computation, so it must not
// take the lock of a task that is in the ready-time heap and not yet due.
// The test holds two such tasks' locks: a scan that visits them cannot finish.
func TestSchedulingScansDoNotLockDelayedForksThatAreNotDue(t *testing.T) {
	s := newScheduler(2, func(*Task) bool { return true }, func(*Task) error { return nil })
	t.Cleanup(s.Stop)
	now := time.Now()
	first := testTask(1, now.Add(time.Hour))
	second := testTask(2, now.Add(2*time.Hour))
	third := testTask(3, now.Add(3*time.Hour))
	catalog := []*Task{first, second, third}
	for _, queued := range catalog {
		s.Enqueue(queued)
	}
	received(s) // a pass takes an arrival's lock once, to read its deadline

	second.Mu.Lock()
	third.Mu.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			second.Mu.Unlock()
			third.Mu.Unlock()
		}
	}
	defer unlock()

	type scan struct {
		started int
		wake    time.Time
	}
	done := make(chan scan, 1)
	go func() {
		started := s.Dispatch(now, catalog, func(*Task) bool { return true }, func(schedulerResult) {})
		done <- scan{started: started, wake: s.NextWake(now, catalog)}
	}()
	select {
	case got := <-done:
		if got.started != 0 {
			t.Fatalf("Dispatch started %d tasks, want none before any is due", got.started)
		}
		if !got.wake.Equal(first.StartTime) {
			t.Fatalf("NextWake = %v, want the earliest delayed fork at %v", got.wake, first.StartTime)
		}
	case <-time.After(10 * time.Second):
		unlock()
		<-done
		t.Fatal("a scheduling scan waited on the lock of a delayed fork that is not due")
	}

	// The skipped tasks are still scheduled: each runs once it is due.
	unlock()
	ran := make(chan int64, len(catalog))
	later := now.Add(4 * time.Hour)
	started := s.Dispatch(later, catalog, func(*Task) bool { return true }, func(result schedulerResult) { ran <- result.Task.ID })
	if started != 2 {
		t.Fatalf("Dispatch at the later time started %d tasks, want the 2 the workers allow", started)
	}
	for range started {
		select {
		case <-ran:
		case <-time.After(10 * time.Second):
			t.Fatal("a due delayed fork did not run")
		}
	}
}
