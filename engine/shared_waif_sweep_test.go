package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Many dead WAIFs can hold one WAIF, and each releases it when it is freed.
// The queue keeps it once: every copy costs a walk over all it holds, in a
// sweep that no task can start beside.
func TestReleasedWaifIsQueuedOnce(t *testing.T) {
	rt := discardRuntime(t)
	c := mustObjectProperty(t, rt, "c")
	shared := types.NewWaif(c, 0)
	shared.BeginWaifRecycle()
	inner := types.NewWaif(c, 0)
	shared = shared.SetProperty("ref", inner)
	ctx := task.NewContext()
	ctx.Store = rt.store

	rt.lifecycle.Mu.Lock()
	rt.lifecycle.FinalizationHeld = true // no sweep takes the queue meanwhile
	before := len(rt.lifecycle.PendingWaifs)
	rt.lifecycle.Mu.Unlock()
	for range 3 {
		rt.releaseValues(ctx, types.NewList([]types.Value{shared, shared}))
	}
	for range 3 {
		rt.deferPendingWaifs(ctx, []types.Value{shared}, nil) // as a suspending slice does
	}
	rt.lifecycle.Mu.Lock()
	defer rt.lifecycle.Mu.Unlock()
	if got := len(rt.lifecycle.PendingWaifs) - before; got != 1 {
		t.Fatalf("the shared WAIF is queued %d times, want 1", got)
	}
}
