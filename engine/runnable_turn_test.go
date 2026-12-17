package engine

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// driveReadyTasks runs the server's wake loop (InputProcessor.Run) without
// input: dispatch on a schedule change or on the next timer, and drain.
func driveReadyTasks(rt *Runtime) (passes *atomic.Int64, stop func()) {
	passes = new(atomic.Int64)
	quit, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			passes.Add(1)
			if rt.DispatchReady() != 0 {
				continue
			}
			var timer <-chan time.Time
			if at := rt.NextTaskWake(); !at.IsZero() {
				timer = time.After(time.Until(at))
			}
			select {
			case <-quit:
				return
			case <-rt.ScheduleChanged():
			case <-timer:
			}
		}
	}()
	return passes, func() { close(quit); <-ended }
}

// A command continuation that becomes ready while long slices hold every
// worker must get a turn while they run, not after one of them ends.
func TestRunnableTurn(t *testing.T) {
	const workers = 2
	type variant struct {
		name           string
		input          bool // other connections keep sending short input
		programmers    int  // who the long slices and the command run as
		rooms          bool // each task has a room of its own
		principalLimit int
	}
	var variants []variant
	for _, input := range []bool{false, true} {
		for _, programmers := range []int{1, workers + 1} {
			for _, rooms := range []bool{false, true} {
				for _, limit := range []int{0, 1} {
					name := "quiet"
					if input {
						name = "short input"
					}
					name += map[bool]string{false: ", one room", true: ", many rooms"}[rooms]
					name += map[bool]string{false: ", one programmer", true: ", many programmers"}[programmers > 1]
					name += map[bool]string{false: "", true: ", principal limit one"}[limit == 1]
					variants = append(variants, variant{name, input, programmers, rooms, limit})
				}
			}
		}
	}
	for _, test := range variants {
		t.Run(test.name, func(t *testing.T) {
			store := serverOptionsVerbStore(t, `add_property(#1, "bg_ticks", 1000000000, {player, "r"});`+
				`add_property(#1, "bg_seconds", 30, {player, "r"});`+
				`load_server_options();`)
			var released atomic.Bool
			ran := make(chan struct{})
			over := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
				if released.Load() {
					return types.Ok(types.NewInt(1))
				}
				return types.Ok(types.NewInt(0))
			})
			reply := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
				close(ran)
				return types.Ok(types.NewInt(0))
			})
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{AdmissionPrincipalLimit: test.principalLimit}, workers,
				testBuiltinSlot("slices_over", 0, 0, nil, &over), testBuiltinSlot("command_reply", 0, 0, nil, &reply))
			if r := rt.CallVerb(1, "go", nil, 2); r.Flow == types.FlowException {
				t.Fatalf("setup raised %s", r.Error)
			}
			rt.scheduler.affinity = func(t *Task) AffinityKey {
				if test.rooms {
					return AffinityKey{AffinityRoom, types.ObjID(100 + t.ID%1000)}
				}
				return AffinityKey{AffinityRoom, 100}
			}
			programmer := func(n int) types.ObjID { return types.ObjID(2 + n%test.programmers) }
			passes, stop := driveReadyTasks(rt)
			defer stop()
			defer released.Store(true)

			long := compileTestProgram(t, rt.registry, "while (!slices_over()) endwhile")
			var slices []int64
			for n := range workers {
				slices = append(slices, rt.CreateBackgroundTask(programmer(n), long, 0))
			}
			deadline := time.Now().Add(5 * time.Second)
			for n, id := range slices {
				if n > 0 && test.programmers == 1 && test.principalLimit == 1 {
					break // their programmer may run only one of them
				}
				for rt.GetTask(id).GetState() != task.TaskRunning {
					if time.Now().After(deadline) {
						t.Fatalf("long slices never filled the pool: %+v", rt.AdmissionStats())
					}
					time.Sleep(time.Millisecond)
				}
			}

			inputs := 0
			if test.input {
				quit, ended := make(chan struct{}), make(chan struct{})
				go func() {
					defer close(ended)
					for {
						select {
						case <-quit:
							return
						default:
							rt.Eval(2, []string{"return 1;"})
							inputs++
						}
					}
				}()
				defer func() { close(quit); <-ended; t.Logf("short inputs finished: %d", inputs) }()
			}

			before, passesBefore := rt.AdmissionStats(), passes.Load()
			command := compileTestProgram(t, rt.registry, "command_reply();")
			start := time.Now()
			rt.scheduler.mu.Lock() // no scan sees the task before it is a command's
			rt.GetTask(rt.CreateBackgroundTask(programmer(workers), command, 0)).FromCommand = true
			rt.scheduler.mu.Unlock()
			select {
			case <-ran:
				t.Logf("the command ran after %v", time.Since(start))
			case <-time.After(2 * time.Second):
				after := rt.AdmissionStats()
				t.Errorf("a ready command had no turn in 2 s beside %d long slices: dispatch passes %d, requests waiting for a permit %d, times a long slice lent its permit %d",
					workers, passes.Load()-passesBefore, after.Queued, after.Preemptions-before.Preemptions)
			}
		})
	}
}

// A task whose permit arrives after the last worker, or its own room, was
// taken must run while that work goes on.
func TestRunnableTurnParkedGrant(t *testing.T) {
	for _, test := range []struct {
		name    string
		workers int
	}{{"last worker", 1}, {"busy room", 4}} {
		t.Run(test.name, func(t *testing.T) {
			rt := newRuntimeWithWorkerCount(newConflictTestStore(t), config.Options{AdmissionLimit: 1}, test.workers)
			defer rt.Stop()
			room := AffinityKey{AffinityRoom, 1}
			rt.scheduler.affinity = func(*Task) AffinityKey { return room }
			held, err := rt.enterInput(0, false)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Finish()
			rt.CreateBackgroundTask(0, compileTestProgram(t, rt.registry, "#0.v = 42;"), 0)
			_, stop := driveReadyTasks(rt)
			defer stop()
			waitAdmission(t, rt, 1)
			_, _ = rt.scheduler.runInput(room, func(cpu *task.CPUWorker) (types.Result, error) {
				if cpu == nil {
					t.Error("the input did not take the worker")
				}
				start := time.Now()
				held.Finish()
				for readRootV(t, rt.store) != 42 {
					if time.Since(start) > 2*time.Second {
						t.Errorf("the granted task had no turn in 2 s: %+v", rt.AdmissionStats())
						return types.Result{}, nil
					}
					time.Sleep(100 * time.Microsecond)
				}
				t.Logf("the granted task ran after %v", time.Since(start))
				return types.Result{}, nil
			})
		})
	}
}
