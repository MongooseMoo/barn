package engine

import (
	"fmt"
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

// turnRuntime has room for long background slices. slices_over() is true once
// released is set, await_release() returns then, and command_reply() closes ran.
func turnRuntime(t *testing.T, options config.Options, workers int) (rt *Runtime, released *atomic.Bool, ran chan struct{}) {
	store := serverOptionsVerbStore(t, `add_property(#1, "bg_ticks", 1000000000, {player, "r"});`+
		`add_property(#1, "bg_seconds", 30, {player, "r"});`+
		`load_server_options();`)
	released, ran = new(atomic.Bool), make(chan struct{})
	over := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
		if released.Load() {
			return types.Ok(types.NewInt(1))
		}
		return types.Ok(types.NewInt(0))
	})
	await := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
		for !released.Load() {
			time.Sleep(time.Millisecond)
		}
		return types.Ok(types.NewInt(0))
	})
	reply := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
		close(ran)
		return types.Ok(types.NewInt(0))
	})
	rt = newTestRuntimeWithWorkersAndBuiltins(t, store, options, workers,
		testBuiltinSlot("slices_over", 0, 0, nil, &over), testBuiltinSlot("await_release", 0, 0, nil, &await), testBuiltinSlot("command_reply", 0, 0, nil, &reply))
	if r := rt.CallVerb(1, "go", nil, 2); r.Flow == types.FlowException {
		t.Fatalf("setup raised %s", r.Error)
	}
	return rt, released, ran
}

// A command continuation that becomes ready while long slices hold every
// worker must get a turn while they run, not after one of them ends.
func TestRunnableTurn(t *testing.T) {
	const workers = 2
	type variant struct {
		name           string
		input          bool // other connections keep sending short input
		programmers    int  // who the long slices and the command run as
		principalLimit int
	}
	var variants []variant
	for _, input := range []bool{false, true} {
		for _, programmers := range []int{1, workers + 1} {
			for _, limit := range []int{0, 1} {
				name := "quiet"
				if input {
					name = "short input"
				}
				name += map[bool]string{false: ", one programmer", true: ", many programmers"}[programmers > 1]
				name += map[bool]string{false: "", true: ", principal limit one"}[limit == 1]
				variants = append(variants, variant{name, input, programmers, limit})
			}
		}
	}
	for _, test := range variants {
		t.Run(test.name, func(t *testing.T) {
			rt, released, ran := turnRuntime(t, config.Options{AdmissionPrincipalLimit: test.principalLimit}, workers)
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

// A task whose permit arrives while the only worker is taken must run beside
// the slice that has it. The permit must neither wait for that worker nor go
// back to a queue where longer tasks ask again every quantum.
func TestGrantedTaskRunsWhileItsWorkerIsTaken(t *testing.T) {
	rt, released, ran := turnRuntime(t, config.Options{AdmissionLimit: 2}, 1)
	held, err := rt.enterInput(0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Finish()
	_, stop := driveReadyTasks(rt)
	defer stop()
	defer released.Store(true)
	rt.CreateBackgroundTask(2, compileTestProgram(t, rt.registry, "await_release();"), 0)
	for deadline := time.Now().Add(5 * time.Second); rt.AdmissionStats().Active < 2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the slice never took the worker")
		}
	}
	rt.CreateBackgroundTask(3, compileTestProgram(t, rt.registry, "command_reply();"), 0)
	waitAdmission(t, rt, 1)
	start := time.Now()
	held.Finish()
	select {
	case <-ran:
		t.Logf("the granted task ran after %v", time.Since(start))
	case <-time.After(2 * time.Second):
		t.Errorf("the granted task had no turn in 2 s: %+v", rt.AdmissionStats())
	}
}

// Commands of one programmer ask for a permit one at a time. Once one has its
// permit the next must ask, though nothing ends and no input arrives.
func TestGrantLetsTheNextCommandAsk(t *testing.T) {
	const workers = 2
	rt, released, ran := turnRuntime(t, config.Options{}, workers)
	_, stop := driveReadyTasks(rt)
	defer stop()
	defer released.Store(true)
	long := compileTestProgram(t, rt.registry, "while (!slices_over()) endwhile")
	for range workers {
		rt.CreateBackgroundTask(2, long, 0)
	}
	deadline := time.Now().Add(5 * time.Second)
	for rt.AdmissionStats().Active < workers {
		if time.Now().After(deadline) {
			t.Fatalf("long slices never filled the pool: %+v", rt.AdmissionStats())
		}
		time.Sleep(time.Millisecond)
	}
	rt.scheduler.mu.Lock() // no scan sees one command without the other
	for _, program := range []string{"while (!slices_over()) endwhile", "command_reply();"} {
		rt.GetTask(rt.CreateBackgroundTask(3, compileTestProgram(t, rt.registry, program), 0)).FromCommand = true
	}
	rt.scheduler.mu.Unlock()
	start := time.Now()
	select {
	case <-ran:
		t.Logf("the second command ran after %v", time.Since(start))
	case <-time.After(2 * time.Second):
		t.Errorf("the second command had no turn in 2 s: %+v", rt.AdmissionStats())
	}
}

// A command that waits because its programmer has no turn left holds no worker
// back from other programmers. Its programmer's slice is inside a builtin, so
// it cannot lend its permit.
func TestWaitingCommandLeavesTheWorkerToOthers(t *testing.T) {
	for _, background := range []bool{false, true} {
		t.Run(map[bool]string{false: "command", true: "command and task"}[background], func(t *testing.T) {
			rt, released, ran := turnRuntime(t, config.Options{AdmissionPrincipalLimit: 1}, 2)
			_, stop := driveReadyTasks(rt)
			defer stop()
			defer released.Store(true)
			rt.CreateBackgroundTask(2, compileTestProgram(t, rt.registry, "await_release();"), 0)
			for deadline := time.Now().Add(5 * time.Second); rt.AdmissionStats().Active == 0; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the programmer's slice never started")
				}
			}
			rt.scheduler.mu.Lock()
			rt.GetTask(rt.CreateBackgroundTask(2, compileTestProgram(t, rt.registry, "return 1;"), 0)).FromCommand = true
			rt.scheduler.mu.Unlock()
			waitAdmission(t, rt, 1)
			if background {
				// Now as many different requests wait as there are workers.
				rt.CreateBackgroundTask(2, compileTestProgram(t, rt.registry, "return 1;"), 0)
				waitAdmission(t, rt, 2)
			}
			rt.CreateBackgroundTask(3, compileTestProgram(t, rt.registry, "command_reply();"), 0)
			select {
			case <-ran:
			case <-time.After(2 * time.Second):
				t.Errorf("another programmer's task had no turn in 2 s with a worker and a permit free: %+v", rt.AdmissionStats())
			}
		})
	}
}

// ADMISSION_LIMIT is how many slices run at once, also above the worker count.
func TestFreePermitRunsATaskWhileEveryWorkerIsBusy(t *testing.T) {
	const workers = 2
	rt, released, ran := turnRuntime(t, config.Options{AdmissionLimit: workers + 2}, workers)
	_, stop := driveReadyTasks(rt)
	defer stop()
	defer released.Store(true)
	long := compileTestProgram(t, rt.registry, "while (!slices_over()) endwhile")
	for range workers {
		rt.CreateBackgroundTask(2, long, 0)
	}
	for deadline := time.Now().Add(5 * time.Second); rt.AdmissionStats().Active < workers; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("long slices never filled the pool: %+v", rt.AdmissionStats())
		}
	}
	rt.CreateBackgroundTask(3, compileTestProgram(t, rt.registry, "command_reply();"), 0)
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Errorf("a ready task had no turn in 2 s with permits free: %+v", rt.AdmissionStats())
	}
}

// A programmer with as many requests waiting as it may have still gets its
// timers, or its next task comes due unnoticed once a request is granted.
func TestTimerIsKeptWhileItsProgrammerWaits(t *testing.T) {
	rt, _, _ := turnRuntime(t, config.Options{AdmissionLimit: 1}, 2)
	held, err := rt.enterInput(0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Finish()
	program := compileTestProgram(t, rt.registry, "return 1;")
	for range backgroundWaiters {
		rt.CreateBackgroundTask(2, program, 0)
	}
	rt.DispatchReady()
	waitAdmission(t, rt, backgroundWaiters)
	rt.CreateBackgroundTask(2, program, time.Hour)
	rt.DispatchReady()
	if at := rt.NextTaskWake(); at.IsZero() {
		t.Error("no timer for the programmer's delayed task")
	}
}

// Tasks that ask for a permit in one dispatch pass get it in the order in which
// they became ready.
func TestPermitsFollowTheReadyOrder(t *testing.T) {
	for round := range 200 {
		rt := newRuntimeWithWorkerCount(newConflictTestStore(t), config.Options{AdmissionLimit: 1}, 2)
		held, err := rt.enterInput(0, false)
		if err != nil {
			t.Fatal(err)
		}
		for n := range backgroundWaiters {
			rt.CreateBackgroundTask(2, compileTestProgram(t, rt.registry, fmt.Sprintf("#0.v = #0.v * 10 + %d;", n+1)), 0)
		}
		rt.DispatchReady()
		waitAdmission(t, rt, backgroundWaiters)
		rootV := readRootV(t, rt.store)
		held.Finish()
		for deadline := time.Now().Add(5 * time.Second); len(rt.taskManager.Unfinished()) != 0; time.Sleep(50 * time.Microsecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the tasks did not finish: %+v", rt.AdmissionStats())
			}
		}
		got := readRootV(t, rt.store)
		rt.Stop()
		if want := rootV*10000 + 1234; got != want {
			t.Fatalf("round %d: the tasks ran in the order %d, want %d", round, got, want)
		}
	}
}
