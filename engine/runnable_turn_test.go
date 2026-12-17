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
	for _, test := range []struct {
		name  string
		input bool // other connections keep sending short input
	}{{"quiet", false}, {"short input", true}} {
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
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, workers,
				testBuiltinSlot("slices_over", 0, 0, nil, &over), testBuiltinSlot("command_reply", 0, 0, nil, &reply))
			if r := rt.CallVerb(1, "go", nil, 2); r.Flow == types.FlowException {
				t.Fatalf("setup raised %s", r.Error)
			}
			passes, stop := driveReadyTasks(rt)
			defer stop()
			defer released.Store(true)

			long := compileTestProgram(t, rt.registry, "while (!slices_over()) endwhile")
			var slices []int64
			for range workers {
				slices = append(slices, rt.CreateBackgroundTask(2, long, 0))
			}
			deadline := time.Now().Add(5 * time.Second)
			for _, id := range slices {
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
			rt.GetTask(rt.CreateBackgroundTask(2, command, 0)).FromCommand = true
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
