package builtins

import (
	"runtime"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestMallocStatsOrdinaryCallerAndMemoryCounterMapping(t *testing.T) {
	ctx := newTestExecution()
	ctx.IsWizard = false

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	result, found := ctx.Session.CallByNameWithExecution("malloc_stats", ctx, nil)
	runtime.ReadMemStats(&after)
	if !found || result.IsError() || result.Val.Type() != types.TYPE_LIST {
		t.Fatalf("malloc_stats for nonwizard = %v, found %v", result, found)
	}
	values := result.Val.Elements()
	if len(values) != 7 {
		t.Fatalf("malloc_stats length = %d, want 7", len(values))
	}
	for i, value := range values {
		if value.Type() != types.TYPE_INT || value.Int() < 0 {
			t.Fatalf("malloc_stats[%d] = %v, want a nonnegative integer", i, value)
		}
	}

	if values[0].Int() != values[5].Int() || values[2].Int() < values[0].Int() {
		t.Fatalf("Alloc, Sys, HeapAlloc = %d, %d, %d", values[0].Int(), values[2].Int(), values[5].Int())
	}
	for _, counter := range []struct {
		index int
		name  string
		min   uint64
		max   uint64
	}{
		{1, "TotalAlloc", before.TotalAlloc, after.TotalAlloc},
		{3, "Mallocs", before.Mallocs, after.Mallocs},
		{4, "Frees", before.Frees, after.Frees},
		{6, "NumGC", uint64(before.NumGC), uint64(after.NumGC)},
	} {
		got := uint64(values[counter.index].Int())
		if got < counter.min || got > counter.max {
			t.Errorf("%s = %d, want between %d and %d", counter.name, got, counter.min, counter.max)
		}
	}

	wrongArity, found := ctx.Session.CallByNameWithExecution("malloc_stats", ctx, []types.Value{types.NewInt(1)})
	if !found || !wrongArity.IsError() || wrongArity.Error != types.E_ARGS {
		t.Fatalf("malloc_stats with an argument = %v, found %v, want E_ARGS", wrongArity, found)
	}
}
