package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
)

// A fork made by #0:handle_uncaught_error runs on the server's dispatch path,
// once and again for a second error, the way Mongoose's hook forks its logger.
func TestUncaughtHookForkRunsOnDispatchPath(t *testing.T) {
	store := newConflictTestStore(t)
	flags := dbstore.VerbRead | dbstore.VerbExecute | dbstore.VerbDebug
	args := dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}
	store.AddVerb(0, dbstore.NewVerb([]string{"handle_uncaught_error"}, 0, flags, args,
		[]string{"fork (0)", "#0.v = #0.v + 1;", "endfork", "return 1;"}))
	rt := newRuntimeWithWorkerCount(store, config.Options{}, 4)
	defer rt.Stop()
	program, diagnostics := rt.registry.Compiler().CompileMOO([]string{`suspend(0); raise(E_INVARG);`})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	for want := int64(1); want <= 2; want++ {
		ticks, seconds := backgroundTaskLimits(rt.store)
		failing := NewTaskFull(rt.newTaskID(), 0, program, ticks, seconds)
		makeTestWizard(failing.Context, store)
		rt.QueueTask(failing)
		deadline := time.Now().Add(5 * time.Second)
		for readRootV(t, store) != want {
			if time.Now().After(deadline) {
				t.Fatalf("hook fork ran %d times, want %d", readRootV(t, store), want)
			}
			if rt.DispatchReady() == 0 {
				select {
				case <-rt.ScheduleChanged():
				case <-time.After(time.Millisecond):
				}
			}
		}
	}
}
