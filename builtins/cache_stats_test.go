package builtins

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestCacheStatsArityPrecedesWizardAuthority(t *testing.T) {
	ctx := newTestExecution()
	ctx.IsWizard = false
	for _, builtin := range []BuiltinFunc{builtinVerbCacheStats, admissionTestFunction("log_cache_stats")} {
		result := builtin(ctx, []types.Value{types.NewInt(1)})
		if !result.IsError() || result.Error != types.E_ARGS {
			t.Fatalf("arity must precede permission: %v", result)
		}
	}
}

func TestCacheStatsNonWizardCannotConsumeOrLog(t *testing.T) {
	ctx := newTestExecution()
	ctx.Store = dbstore.NewStore()
	ctx.IsWizard = false
	ctx.Store.NoteVerbCacheClear()
	ctx.Store.NoteVerbCacheMiss()
	ctx.BeforeIrreversibleEffect = func(name string) bool {
		t.Fatalf("denied %s crossed the effect boundary", name)
		return true
	}
	var output bytes.Buffer
	ctx.Log = slog.New(slog.NewJSONHandler(&output, nil))
	for _, builtin := range []BuiltinFunc{builtinVerbCacheStats, admissionTestFunction("log_cache_stats")} {
		result := builtin(ctx, nil)
		if !result.IsError() || result.Error != types.E_PERM {
			t.Errorf("non-wizard result = %v, want E_PERM", result)
		}
	}
	if output.Len() != 0 {
		t.Fatal("denied builtin logged statistics")
	}
	stats := ctx.Store.ConsumeVerbCacheStats()
	if stats[0] != 1 || stats[1] != 1 {
		t.Fatalf("denied builtin consumed counters: %v", stats)
	}
}

func TestCacheStatsStopsBeforeEffectOnRetry(t *testing.T) {
	for _, name := range []string{"verb_cache_stats", "log_cache_stats"} {
		t.Run(name, func(t *testing.T) {
			ctx := newTestExecution()
			ctx.Store = dbstore.NewStore()
			ctx.IsWizard = true
			ctx.Store.NoteVerbCacheMiss()
			var output bytes.Buffer
			ctx.Log = slog.New(slog.NewJSONHandler(&output, nil))
			var crossings []string
			ctx.BeforeIrreversibleEffect = func(builtin string) bool {
				crossings = append(crossings, builtin)
				return true
			}
			result := admitTestBuiltin(name, ctx, nil)
			if result.Flow != types.FlowAbortAttempt || len(crossings) != 1 || crossings[0] != name || ctx.IrreversibleSideEffect {
				t.Errorf("result = %+v, boundary calls = %v, irreversible = %t", result, crossings, ctx.IrreversibleSideEffect)
			}
			if output.Len() != 0 || ctx.Store.VerbCacheStatsSnapshot()[1] != 1 {
				t.Errorf("aborted %s logged or consumed statistics", name)
			}
		})
	}
}

func TestLogCacheStatsEmitsSnapshotWithoutConsumingWindow(t *testing.T) {
	ctx := newTestExecution()
	ctx.Store = dbstore.NewStore()
	ctx.IsWizard = true
	ctx.Store.NoteVerbCacheClear()
	ctx.Store.NoteVerbCacheMiss()
	ctx.Store.NoteVerbCacheMiss()
	var output bytes.Buffer
	ctx.Log = slog.New(slog.NewJSONHandler(&output, nil)).With("task_id", 42)
	for range 2 {
		result := admitTestBuiltin("log_cache_stats", ctx, nil)
		if result.IsError() || result.Val.Int() != 0 {
			t.Fatalf("wizard logging failed: %v", result)
		}
	}
	if strings.Count(output.String(), "Verb cache stat summary") != 2 || !strings.Contains(output.String(), `"task_id":42`) || !strings.Contains(output.String(), `"misses":2`) {
		t.Fatalf("missing real task-attributed statistics: %s", output.String())
	}
	result := builtinVerbCacheStats(ctx, nil)
	if result.IsError() || result.Val.Len() != 5 || result.Val.Get(5).Len() != 17 || result.Val.Get(5).Get(1).Int() != 1 || result.Val.Get(5).Get(2).Int() != 2 {
		t.Fatalf("logging changed observation window: %v", result)
	}
	result = builtinVerbCacheStats(ctx, nil)
	if result.IsError() || result.Val.Get(5).Get(1).Int() != 0 || result.Val.Get(5).Get(2).Int() != 0 {
		t.Fatalf("explicit consume did not reset its window: %v", result)
	}
}
