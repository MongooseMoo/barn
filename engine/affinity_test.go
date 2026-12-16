package engine

import (
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestAffinityRechecksLocationAtResume(t *testing.T) {
	store := dbstore.NewStore()
	for _, id := range []types.ObjID{2, 3, 4, 5, 7} {
		if err := store.Add(dbstore.NewObjectBuilder(id).Build()); err != nil {
			t.Fatal(err)
		}
	}
	move := func(obj, dest types.ObjID) {
		t.Helper()
		if ec := store.DirectTxn().MoveObject(obj, dest, 0); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	rt := newRuntimeWithWorkerCount(store, config.Options{}, 3)
	defer rt.Stop()
	command := NewTask(101, 2, 1000, 1)
	command.FromCommand = true
	if got := rt.scheduler.keyOf(command); got != (AffinityKey{AffinityPlayer, 2}) {
		t.Fatalf("player without room = %v", got)
	}
	move(2, 3)
	if got := rt.scheduler.keyOf(command); got != (AffinityKey{AffinityRoom, 3}) {
		t.Fatalf("player in room = %v", got)
	}
	move(3, 4)
	move(7, 3)
	background, _ := newSiblingForks(t, rt, 1, false)
	delivery, _ := newSiblingForks(t, rt, 1, true)
	for _, item := range []*Task{command, background[0]} {
		if got := rt.scheduler.keyOf(item); got != (AffinityKey{AffinityZone, 4}) {
			t.Fatalf("ship affinity = %v", got)
		}
	}
	if got := rt.scheduler.keyOf(delivery[0]); got.Kind != AffinityNone {
		t.Fatalf("command delivery shared a lane: %v", got)
	}
	move(2, 5)
	if got := rt.scheduler.keyOf(command); got != (AffinityKey{AffinityRoom, 5}) {
		t.Fatalf("moved command = %v", got)
	}
}

func TestAffinitySinglePermitBackgroundForks(t *testing.T) {
	store := dbstore.NewStore()
	for _, id := range []types.ObjID{7, 8, 9} {
		if err := store.Add(dbstore.NewObjectBuilder(id).Build()); err != nil {
			t.Fatal(err)
		}
	}
	rt := newRuntimeWithWorkerCount(store, config.Options{AdmissionPrincipalLimit: 1}, 8)
	defer rt.Stop()
	a, b := NewTask(101, 36, 1000, 1), NewTask(102, 36, 1000, 1)
	a.This, b.This = 7, 8
	a.IsForked, b.IsForked = true, true
	a.Programmer, b.Programmer = 36, 36
	first := rt.scheduler.keyOf(a)
	if second := rt.scheduler.keyOf(b); first.Kind == AffinityNone || first != second {
		t.Fatalf("two unlocated forks under a single permit: %v and %v", first, second)
	}
	b.Programmer = 37
	if rt.scheduler.keyOf(b) == first {
		t.Fatal("different principals shared an unlocated lane")
	}
	if ec := store.DirectTxn().MoveObject(7, 9, 0); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := rt.scheduler.keyOf(a); got != (AffinityKey{AffinityRoom, 9}) {
		t.Fatalf("lost real room after move: %v", got)
	}
}

func TestAffinityDispatchFairOverflow(t *testing.T) {
	for _, tc := range []struct {
		name        string
		count, want int
	}{
		{"short", 2, 1},
		{"crowded", 12, crowdMaxWidth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			release := make(chan struct{})
			s := newScheduler(6, func(*Task) bool { return true }, func(*Task) error {
				<-release
				return nil
			})
			defer s.Stop()
			defer close(release)
			s.affinity = func(t *Task) AffinityKey { return AffinityKey{AffinityRoom, t.This} }
			for i := 1; i <= tc.count+1; i++ {
				job := testTask(int64(i), now)
				job.This = 1
				if i > tc.count {
					job.This = 7 // same home worker as room 1
				}
				s.Enqueue(job)
			}
			var order []int64
			dispatch := func(at time.Time) int {
				return s.Dispatch(at, nil, func(job *Task) bool {
					order = append(order, job.ID)
					return true
				}, func(schedulerResult) {})
			}
			if n := dispatch(now); n != tc.want+1 || order[0] != 1 || order[1] != int64(tc.count+1) {
				t.Fatalf("first dispatch = %d, order %v", n, order)
			}
			due := now.Add(crowdShedWait)
			wake := s.NextWake(now, nil)
			if tc.want == crowdMaxWidth {
				if !wake.IsZero() || dispatch(due) != 0 {
					t.Fatalf("width cap did not hold: wake=%v order=%v", wake, order)
				}
				return
			}
			if !wake.Equal(due) || dispatch(due.Add(-time.Nanosecond)) != 0 || dispatch(due) != 1 || order[2] != 2 {
				t.Fatalf("deadline=%v want %v, order %v", wake, due, order)
			}
		})
	}
}

func TestAffinityCommandAndDispatchReuseWorker(t *testing.T) {
	key := AffinityKey{AffinityRoom, 10}
	dispatched := make(chan *task.CPUWorker, 1)
	s := newWorkerScheduler(2, func(*Task) bool { return true }, func(_ *Task, cpu *task.CPUWorker) error {
		dispatched <- cpu
		return nil
	})
	defer s.Stop()
	s.affinity = func(*Task) AffinityKey { return key }
	done := make(chan struct{}, 1)
	now := time.Now()
	s.Enqueue(testTask(1, now))
	s.Dispatch(now, nil, func(*Task) bool { return true }, func(schedulerResult) { done <- struct{}{} })
	<-done
	want := <-dispatched
	_, _ = s.runInput(key, func(cpu *task.CPUWorker) (types.Result, error) {
		if cpu != want {
			t.Error("foreground did not reuse the room's worker")
		}
		return types.Result{}, nil
	})
}

func TestAffinityAdmittedInputCanReleaseSaturatedPool(t *testing.T) {
	// Model two reserved workers in enterBackground waiting for the
	// admission token currently held by a connection's input slice.
	release := make(chan struct{})
	s := newScheduler(2, func(*Task) bool { return true }, func(*Task) error {
		<-release
		return nil
	})
	defer s.Stop()
	defer close(release)
	now := time.Now()
	s.Enqueue(testTask(1, now))
	s.Enqueue(testTask(2, now))
	if n := s.Dispatch(now, nil, func(*Task) bool { return true }, func(schedulerResult) {}); n != 2 {
		t.Fatalf("workers reserved = %d, want 2", n)
	}
	done := make(chan *task.CPUWorker, 1)
	go func() {
		_, _ = s.runInput(AffinityKey{AffinityRoom, 7}, func(cpu *task.CPUWorker) (types.Result, error) {
			done <- cpu
			return types.Result{}, nil
		})
	}()
	select {
	case cpu := <-done:
		if cpu != nil {
			t.Fatal("saturated input reused another worker's thread clock")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("admitted input waited for a reserved worker")
	}
}

func TestAffinityMixedCommandsSettle(t *testing.T) {
	s := newScheduler(6, func(*Task) bool { return true }, nil)
	defer s.Stop()
	var wg sync.WaitGroup
	for i := range 48 {
		wg.Go(func() {
			result, err := s.runInput(AffinityKey{AffinityRoom, 1}, func(*task.CPUWorker) (types.Result, error) {
				time.Sleep(time.Millisecond)
				return types.Result{Val: types.NewInt(int64(i))}, nil
			})
			if err != nil || result.Val != types.NewInt(int64(i)) {
				t.Errorf("request %d got %v, %v", i, result, err)
			}
		})
	}
	wg.Wait()
}

// Each connection executes real MOO commands, with the read far enough
// ahead of the write for concurrent room updates to conflict. Assert every
// increment survived in both arms, independent of timings and retry counts.
func TestAffinityRoomCommands(t *testing.T) {
	const players, commands = 4, 40
	for _, sameRoom := range []bool{true, false} {
		for _, routed := range []bool{false, true} {
			store, rooms, shared := buildWriteStore(t, players)
			for i := range players {
				player := types.ObjID(20 + i)
				addServerVerbTestObject(t, store, player, dbstore.FlagUser)
				if sameRoom {
					rooms[i] = shared
				}
				if ec := store.DirectTxn().MoveObject(player, rooms[i], 0); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			_, ec := store.AddVerb(3, dbstore.NewVerb([]string{"do_command"}, 3,
				dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
				dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
				[]string{"r = player.location; c = r.counter; x = 0; for i in [1..500]; x = x + i; endfor; r.counter = c + 1; return x;"}))
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			rt := newRuntimeWithWorkerCount(store, config.Options{}, players)
			if !routed {
				rt.scheduler.affinity = nil
			}
			var wg sync.WaitGroup
			start := time.Now()
			for i := range players {
				wg.Go(func() {
					w := rt.NewCommandWorker()
					defer w.Close()
					for range commands {
						result, err := w.RunDoCommand(3, nil, types.ObjID(20+i), "count", nil)
						if err != nil || result.Val != types.NewInt(125250) {
							t.Errorf("command failed: %+v, %v", result, err)
							return
						}
					}
				})
			}
			wg.Wait()
			elapsed := time.Since(start)
			rt.Stop()
			want := int64(commands)
			if sameRoom {
				want *= players
			}
			for _, room := range rooms {
				if v, ec := store.DirectTxn().PropertyValue(room, "counter"); ec != types.E_NONE || v != types.NewInt(want) {
					t.Fatalf("room %d got %v (%v), want %d", room, v, ec, want)
				}
			}
			t.Logf("sameRoom=%v routed=%v commands=%d conflicts=%d time=%v", sameRoom, routed, players*commands, store.CommitConflicts(), elapsed)
		}
	}
}

func BenchmarkAffinityDispatch(b *testing.B) {
	s := newWorkerScheduler(1, func(*Task) bool { return true }, func(t *Task, cpu *task.CPUWorker) error {
		t.SetCPUWorker(cpu)
		defer t.SetCPUWorker(nil)
		if !t.BeginCPUExecution() {
			b.Error("could not start task clock")
		}
		t.EndCPUExecution()
		return nil
	})
	defer s.Stop()
	now := time.Now()
	item := testTask(1, now)
	done := make(chan struct{}, 1)
	complete := func(schedulerResult) { done <- struct{}{} }
	b.ReportAllocs()
	for b.Loop() {
		s.Enqueue(item)
		if n := s.Dispatch(now, nil, func(*Task) bool { return true }, complete); n != 1 {
			b.Fatalf("started %d", n)
		}
		<-done
	}
}
