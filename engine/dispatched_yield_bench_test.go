package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// BenchmarkDispatchedYieldLoop measures the cost of one suspending slice on
// the server's dispatch path (DispatchReady, as server/input_processor.go
// drives it): one task runs 100 suspend(0) slices, and ns/op is per task.
func BenchmarkDispatchedYieldLoop(b *testing.B) {
	for _, tc := range []struct {
		name        string
		fromCommand bool
	}{
		{"background", false},
		{"command", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			store := dbstore.NewStore()
			root := dbstore.NewObjectBuilder(0)
			root.SetOwner(0)
			root.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer)
			if err := store.Add(root.Build()); err != nil {
				b.Fatal(err)
			}
			rt := newRuntimeWithWorkerCount(store, config.Options{}, 4)
			defer rt.Stop()
			program, diagnostics := rt.registry.Compiler().CompileMOO([]string{`for i in [1..100] suspend(0); endfor return 7;`})
			if len(diagnostics) != 0 {
				b.Fatal(diagnostics)
			}
			stop, stopped := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(stopped)
				for {
					if rt.DispatchReady() != 0 {
						continue
					}
					select {
					case <-stop:
						return
					case <-rt.ScheduleChanged():
					case <-time.After(time.Millisecond):
					}
				}
			}()
			defer func() { close(stop); <-stopped }()
			b.ReportAllocs()
			for b.Loop() {
				ticks, seconds := foregroundTaskLimits(rt.store)
				queued := NewTaskFull(rt.newTaskID(), 0, program, ticks, seconds)
				queued.FromCommand = tc.fromCommand
				queued.Done = make(chan struct{})
				makeTestWizard(queued.Context, store)
				rt.QueueTask(queued)
				select {
				case <-queued.Done:
				case <-time.After(10 * time.Second):
					b.Fatal("task did not finish")
				}
				if queued.Result.Flow != types.FlowReturn || queued.Result.Val.Int() != 7 {
					b.Fatalf("result=%+v", queued.Result)
				}
				rt.CleanupFinishedTasks()
			}
		})
	}
}
