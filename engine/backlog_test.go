package engine

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// dispatchWorld is one scheduler with its own catalog and copies of the tasks.
type dispatchWorld struct {
	m       *TaskManager
	s       *scheduler
	ctl     *admission.Controller
	tasks   map[int64]*Task
	release map[int64]chan struct{}
	holds   map[int64]chan struct{}
	started []int64
	rooms   map[int64]types.ObjID
}

func newDispatchWorld(indexed bool, workers int) *dispatchWorld {
	w := &dispatchWorld{m: NewTaskManager(), tasks: make(map[int64]*Task), release: make(map[int64]chan struct{}),
		holds: make(map[int64]chan struct{}), rooms: make(map[int64]types.ObjID)}
	// Permits never run out, so charging a principal below cannot block.
	w.ctl = admission.New(admission.Options{Limit: 1000})
	w.s = newScheduler(workers, func(*Task) bool { return true }, func(t *Task) error {
		<-w.release[t.ID]
		return nil
	})
	w.s.SetOrdering(func(tasks []*Task) { orderByAdmission(w.ctl, tasks) })
	w.s.admission = w.ctl
	w.s.notify = w.m.NotifyScheduleChange
	w.s.runAdmitted = func(t *Task, _ *task.CPUWorker, scope *admission.Scope, _ time.Duration) error {
		<-w.release[t.ID]
		scope.Finish()
		return nil
	}
	w.s.affinity = func(t *Task) AffinityKey {
		if room := w.rooms[t.ID]; room != 0 {
			return AffinityKey{AffinityRoom, room}
		}
		return AffinityKey{}
	}
	w.s.SetCatalog(func() []*Task { return w.m.Awake(time.Now()) })
	if indexed {
		w.s.index = w.m
	}
	return w
}

func (w *dispatchWorld) dispatch() {
	now := time.Now()
	claim := func(t *Task) bool {
		if !t.ReserveAdmission() {
			return false
		}
		w.started = append(w.started, t.ID)
		return true
	}
	w.s.Dispatch(now, w.m.Unfinished(), claim, func(schedulerResult) {})
}

// describe lists the waiting tasks in the order this world holds them.
func (w *dispatchWorld) describe() string {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	var out strings.Builder
	now := time.Now()
	blocked := w.s.blockedReadiersLocked(now, w.m.Awake(now))
	show := func(t *Task) {
		key := backgroundAdmissionKey(t)
		fmt.Fprintf(&out, " %d(#%d", t.ID, key.Principal)
		for _, flag := range []struct {
			on   bool
			name string
		}{{key.Command, "command"}, {blocked[&t.State], "blocked"}, {t.Held(), "held"}, {w.rooms[t.ID] != 0, fmt.Sprint("room ", w.rooms[t.ID])}} {
			if flag.on {
				out.WriteString(" " + flag.name)
			}
		}
		if readier := t.Readier(); readier != nil {
			fmt.Fprintf(&out, " after %d", readier.ID)
		}
		out.WriteString(")")
	}
	for _, t := range w.s.pending {
		show(t)
	}
	for _, lane := range w.s.backlog.lanes {
		out.WriteString("\n  lane")
		for _, t := range lane.tasks {
			show(t)
		}
	}
	return out.String()
}

// Both dispatchers must start the same tasks in the same order and ask to be
// woken at the same time, whatever happens to the tasks in between.
func TestBacklogDispatchMatchesFullScan(t *testing.T) {
	total, contended := 0, 0
	for seed := range uint64(150) {
		synctest.Test(t, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 2))
			workers := 1 + rng.IntN(4)
			worlds := []*dispatchWorld{newDispatchWorld(false, workers), newDispatchWorld(true, workers)}
			both := func(f func(w *dispatchWorld)) {
				for _, w := range worlds {
					f(w)
				}
			}
			defer both(func(w *dispatchWorld) {
				for id, ch := range w.release {
					if tk := w.tasks[id]; tk != nil && ch != nil {
						close(ch)
					}
				}
				for _, hold := range w.holds {
					close(hold)
				}
				w.s.Stop()
			})
			// Two principals with no service on record tie, and the scan then
			// follows whatever its earlier sorts left behind. Give each a
			// different service, and keep the controller from forgetting it by
			// leaving one principal active at zero. TestBacklogTieOrder covers ties.
			both(func(w *dispatchWorld) {
				if _, err := w.ctl.Acquire(t.Context(), admission.Key{Principal: 99, Class: admission.Background}); err != nil {
					t.Fatal(err)
				}
				for i := range 4 {
					r, err := w.ctl.Acquire(t.Context(), admission.Key{Principal: int64(10 + i), Class: admission.Background})
					if err != nil {
						t.Fatal(err)
					}
					r.Finish(time.Duration(i+1)*time.Microsecond, 0)
				}
			})
			nextID := int64(0)
			var history []string
			for step := range 250 {
				time.Sleep(time.Millisecond)
				var op string
				pick := int64(0)
				if nextID > 0 {
					pick = 1 + rng.Int64N(nextID)
				}
				switch choice := rng.IntN(14); {
				case choice < 6 || nextID == 0:
					nextID++
					id, programmer := nextID, types.ObjID(10+rng.IntN(4))
					command, delay := rng.IntN(5) == 0, time.Duration(rng.IntN(3))*5*time.Millisecond
					room := types.ObjID(0)
					if rng.IntN(3) == 0 {
						room = types.ObjID(100 + rng.IntN(2))
					}
					parent := int64(0)
					if rng.IntN(3) == 0 {
						parent = pick
					}
					op = fmt.Sprintf("create %d by #%d command %v delay %v room %d parent %d", id, programmer, command, delay, room, parent)
					both(func(w *dispatchWorld) {
						tk := testTask(id, time.Now().Add(delay))
						tk.Programmer, tk.FromCommand = programmer, command
						tk.SetVM(&vm.VM{})
						w.tasks[id], w.release[id], w.rooms[id] = tk, make(chan struct{}), room
						if p := w.tasks[parent]; p != nil {
							tk.SetReadier(&p.State)
						}
						w.m.RegisterTask(tk)
						w.s.Enqueue(tk)
					})
				case choice < 9:
					// Finish the oldest running slice.
					running := slices.IndexFunc(worlds[0].started, func(id int64) bool { return worlds[0].release[id] != nil })
					if running >= 0 {
						id := worlds[0].started[running]
						op = fmt.Sprintf("finish %d", id)
						both(func(w *dispatchWorld) {
							if w.release[id] == nil {
								return
							}
							tk := w.tasks[id]
							close(w.release[id])
							w.release[id] = nil
							synctest.Wait()
							tk.SetExecutionActive(true)
							tk.SetState(task.TaskCompleted)
							w.s.ReleaseExecution(tk)
							delete(w.tasks, id)
						})
					}
				case choice == 9:
					op = fmt.Sprintf("kill %d", pick)
					both(func(w *dispatchWorld) {
						if tk := w.tasks[pick]; tk != nil && !slices.Contains(w.started, pick) {
							tk.Kill()
							delete(w.tasks, pick)
						}
					})
				case choice == 10:
					op = fmt.Sprintf("hold %d", pick)
					both(func(w *dispatchWorld) {
						if tk := w.tasks[pick]; tk != nil && w.holds[pick] == nil {
							w.holds[pick] = make(chan struct{})
							tk.HoldUntil(w.holds[pick])
						}
					})
				case choice == 11:
					op = fmt.Sprintf("unhold %d", pick)
					both(func(w *dispatchWorld) {
						if hold := w.holds[pick]; hold != nil {
							close(hold)
							delete(w.holds, pick)
						}
					})
				default:
					principal, service := int64(10+rng.IntN(4)), time.Duration(1+rng.IntN(5))*time.Millisecond
					op = fmt.Sprintf("charge #%d %v", principal, service)
					both(func(w *dispatchWorld) {
						r, err := w.ctl.Acquire(t.Context(), admission.Key{Principal: principal, Class: admission.Background})
						if err != nil {
							t.Fatal(err)
						}
						r.Finish(service, 0)
					})
				}
				synctest.Wait()
				history = append(history, op)
				before := [2]string{worlds[0].describe(), worlds[1].describe()}
				both((*dispatchWorld).dispatch)
				synctest.Wait()
				if !slices.Equal(worlds[0].started, worlds[1].started) {
					t.Fatalf("seed %d step %d, %d workers:\n scan    %v\n backlog %v\nscan held%s\nbacklog held%s\nhistory:\n%s", seed, step, workers,
						worlds[0].started, worlds[1].started, before[0], before[1], strings.Join(history, "\n"))
				}
				now := time.Now()
				var wakes [2]time.Time
				for i, w := range worlds {
					wakes[i] = w.s.NextWake(now, w.m.Awake(now))
				}
				if !wakes[0].Equal(wakes[1]) {
					t.Fatalf("seed %d step %d after %s: next wake %v, want %v", seed, step, op, wakes[1], wakes[0])
				}
				if worlds[1].s.backlog.size > 0 {
					contended++
				}
			}
			total += len(worlds[0].started)
		})
		if t.Failed() {
			return
		}
	}
	t.Logf("%d starts matched, %d steps had a backlog", total, contended)
	if contended == 0 {
		t.Fatal("the backlog was never used")
	}
}

// Principals with equal service take turns by the age of their oldest task.
func TestBacklogTieOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newDispatchWorld(true, 1)
		var want []int64
		for id := int64(1); id <= 9; id++ {
			tk := testTask(id, time.Now())
			tk.Programmer = types.ObjID(10 + id%3)
			tk.SetVM(&vm.VM{})
			w.tasks[id], w.release[id] = tk, make(chan struct{})
			w.m.RegisterTask(tk)
			w.s.Enqueue(tk)
			want = append(want, id)
		}
		for id := int64(1); id <= 9; id++ {
			w.dispatch()
			close(w.release[id])
			synctest.Wait()
			w.tasks[id].Kill()
		}
		if !slices.Equal(w.started, want) {
			t.Errorf("started %v, want the oldest first", w.started)
		}
		w.s.Stop()
	})
}

// A delivery leads while the command that forked it runs, and the command's end
// takes that away. It must fall back to its own place, not ahead of deliveries
// that have waited longer, or a steady stream of commands starves those.
func TestForksOfFinishedCommandsKeepTheirPlace(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			w := newDispatchWorld(indexed, 1)
			for id := int64(1); id < 10; id++ {
				w.release[id] = make(chan struct{})
			}
			add := func(id int64, command bool, readier *Task) *Task {
				tk := testTask(id, time.Now())
				tk.Programmer, tk.FromCommand = 10, command
				tk.SetVM(&vm.VM{})
				w.tasks[id] = tk
				if readier != nil {
					tk.SetReadier(&readier.State)
				}
				w.m.RegisterTask(tk)
				w.s.Enqueue(tk)
				return tk
			}
			add(1, false, nil)
			w.dispatch()
			want := []int64{1}
			for id := int64(2); id < 10; id++ {
				// The command is executing on its connection, not in this queue.
				command := testTask(100+id, time.Now())
				command.FromCommand = true
				command.SetState(task.TaskRunning)
				add(id, false, command)
				w.dispatch()
				command.SetState(task.TaskCompleted)
				w.dispatch()
				want = append(want, id)
			}
			for _, id := range want {
				close(w.release[id])
				synctest.Wait()
				w.tasks[id].Kill()
				w.dispatch()
				synctest.Wait()
			}
			if !slices.Equal(w.started, want) {
				t.Errorf("indexed %v: started %v, want %v", indexed, w.started, want)
			}
			w.s.Stop()
		})
	}
}

func BenchmarkDispatchBacklog(b *testing.B) {
	for _, waiting := range []int{50, 500, 5000} {
		for _, indexed := range []bool{false, true} {
			name := fmt.Sprintf("%s-%d", map[bool]string{false: "scan", true: "backlog"}[indexed], waiting)
			b.Run(name, func(b *testing.B) {
				w := newDispatchWorld(indexed, 32)
				now := time.Now()
				for i := range waiting + 32 {
					tk := testTask(int64(i+1), now)
					tk.Programmer = types.ObjID(i%8 + 10)
					tk.SetVM(&vm.VM{})
					w.release[tk.ID] = make(chan struct{})
					w.m.RegisterTask(tk)
					w.s.Enqueue(tk)
				}
				w.dispatch()
				b.ReportAllocs()
				for b.Loop() {
					if indexed {
						w.s.Dispatch(now, nil, (*Task).ReserveAdmission, func(schedulerResult) {})
					} else {
						w.s.Dispatch(now, w.m.Awake(now), (*Task).ReserveAdmission, func(schedulerResult) {})
					}
				}
				b.StopTimer()
				for _, ch := range w.release {
					close(ch)
				}
				w.s.Stop()
			})
		}
	}
}

// A programmer's deliveries wait for one room. Finding that out must not cost a
// visit to each of them, because the scheduler's lock is held meanwhile.
func BenchmarkDispatchCrowdedRoom(b *testing.B) {
	for _, waiting := range []int{50, 5000} {
		b.Run(fmt.Sprint(waiting), func(b *testing.B) {
			w := newDispatchWorld(true, 32)
			now := time.Now()
			w.s.affinity = func(*Task) AffinityKey { return AffinityKey{AffinityPrincipal, -10} }
			for i := range waiting {
				tk := testTask(int64(i+1), now)
				tk.Programmer = 10
				tk.SetVM(&vm.VM{})
				w.release[tk.ID] = make(chan struct{})
				w.m.RegisterTask(tk)
				w.s.Enqueue(tk)
			}
			w.dispatch()
			b.ReportAllocs()
			for b.Loop() {
				w.s.Dispatch(now, nil, (*Task).ReserveAdmission, func(schedulerResult) {})
				w.s.NextWake(now, w.m.Awake(now))
			}
			b.StopTimer()
			for _, ch := range w.release {
				close(ch)
			}
			w.s.Stop()
		})
	}
}

// What the turn ledger adds to one task's way from ready to started, with it
// off and on, beside a backlog of waiting tasks.
func BenchmarkTurnLedger(b *testing.B) {
	for _, tracked := range []bool{false, true} {
		for _, waiting := range []int{50, 5000} {
			b.Run(fmt.Sprintf("tracked=%t-%d", tracked, waiting), func(b *testing.B) {
				s := newScheduler(1, func(*Task) bool { return true }, func(*Task) error { return nil })
				defer s.Stop()
				if tracked {
					(&Runtime{scheduler: s}).TrackTurns()
				}
				tasks := make([]*Task, waiting)
				for i := range tasks {
					tasks[i] = testTask(int64(i+1), time.Now())
				}
				s.backlog.number(tasks)
				next := testTask(int64(waiting+1), time.Now())
				b.ReportAllocs()
				for b.Loop() {
					s.backlog.number([]*Task{next})
					sequence := next.backlogMark.sequence
					next.backlogMark.sequence = 0
					s.turns.asked(sequence)
					s.turns.started(s, sequence, nil, 0)
				}
			})
		}
	}
}
