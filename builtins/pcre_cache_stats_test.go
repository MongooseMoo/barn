package builtins

import (
	"fmt"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Pinned Toast-green by moo-conformance-tests builtins/pcre_cache_stats.yaml.

func pcreCacheStatsForTest(t *testing.T, ctx *Execution) string {
	t.Helper()
	res := builtinPcreCacheStats(ctx, nil)
	if res.Flow != types.FlowNormal {
		t.Fatalf("pcre_cache_stats() = %+v", res)
	}
	return res.Val.String()
}

func pcreMatchForTest(ctx *Execution, subject, pattern string, caseMatters bool) types.Result {
	args := []types.Value{types.NewStr(subject), types.NewStr(pattern)}
	if caseMatters {
		args = append(args, types.NewInt(1))
	}
	return builtinPcreMatch(ctx, args)
}

func TestPcreCacheStatsConcurrent(t *testing.T) {
	ctx := newTestExecution()
	ctx.IsWizard = true
	cache := &ctx.Session.runtime.pcre
	const workers, lookups = 8, 500
	cache.recordLookup("shared", false, true)
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() {
			for i := range lookups {
				cache.recordLookup("shared", false, true)
				if i%10 == 0 {
					cache.recordLookup(fmt.Sprintf("worker%d_%d", worker, i), true, true)
					if stats := builtinPcreCacheStats(ctx, nil); !stats.IsNormal() || stats.Val.Len() > pcrePatternCacheSize {
						t.Errorf("stats = %+v", stats)
						return
					}
				}
			}
		})
	}
	wg.Wait()
	stats := builtinPcreCacheStats(ctx, nil).Val
	if stats.Len() != pcrePatternCacheSize {
		t.Fatalf("stats length = %d", stats.Len())
	}
	last := stats.Get(stats.Len())
	if last.Get(1).Str() != "shared" || last.Get(2).Int() != workers*lookups {
		t.Fatalf("unexpected oldest entry %v", last)
	}
}

func TestPcreCacheStatsBelongToSession(t *testing.T) {
	first := sqliteWizardCtx()
	second := sqliteWizardCtx()
	t.Cleanup(func() { first.Session.Close() })
	match := builtinPcreMatch(first, []types.Value{types.NewStr("abc"), types.NewStr("b")})
	if !match.IsNormal() {
		t.Fatalf("pcre_match = %+v", match)
	}
	handle := sqliteMustResult(t, builtinSqliteOpen(first, []types.Value{types.NewStr(":memory:")}))
	sqliteHandle, code := getSQLiteHandle(first, handle)
	if code != types.E_NONE {
		t.Fatalf("opened SQLite handle unavailable: %v", code)
	}
	query := sqliteMustResult(t, builtinSqliteQuery(first, []types.Value{handle, types.NewStr("SELECT 'abc' REGEXP 'c'")}))
	if query.String() != "{{1}}" {
		t.Fatalf("SQLite REGEXP query = %v, want {{1}}", query)
	}
	if got := builtinPcreCacheStats(first, nil).Val.String(); got != `{{"c", 0}, {"b", 0}}` {
		t.Errorf("first session stats = %s, want both producers' entries", got)
	}
	if got := builtinPcreCacheStats(second, nil).Val.String(); got != "{}" {
		t.Errorf("unused session stats = %s, want {}", got)
	}
	sqliteMustResult(t, builtinSqliteClose(first, []types.Value{handle}))
	if _, ok := sqliteRegexpCaches.Load(sqliteHandle.rawDB); ok {
		t.Error("closed SQLite connection still retains its statistics destination")
	}
}

func TestPcreCacheStatsCountsHitsPerPatternAndCase(t *testing.T) {
	ctx := sqliteWizardCtx()
	if got := pcreCacheStatsForTest(t, ctx); got != "{}" {
		t.Fatalf("fresh stats = %s", got)
	}
	pcreMatchForTest(ctx, "abc", "b", false)
	if got := pcreCacheStatsForTest(t, ctx); got != `{{"b", 0}}` {
		t.Fatalf("after first match = %s", got)
	}
	pcreMatchForTest(ctx, "abc", "b", false)
	pcreMatchForTest(ctx, "xbx", "b", false)
	pcreMatchForTest(ctx, "abc", "b", true)
	if got := pcreCacheStatsForTest(t, ctx); got != `{{"b", 0}, {"b", 2}}` {
		t.Fatalf("after case-sensitive match = %s", got)
	}
}

func TestPcreCacheStatsOnlySuccessfulMatchCompiles(t *testing.T) {
	ctx := sqliteWizardCtx()
	builtinPcreReplace(ctx, []types.Value{types.NewStr("abc"), types.NewStr("s/b/x/")})
	if res := pcreMatchForTest(ctx, "abc", "(", false); res.Error != types.E_INVARG {
		t.Fatalf("bad pattern = %+v", res)
	}
	if res := pcreMatchForTest(ctx, "", "", false); res.Error != types.E_INVARG {
		t.Fatalf("empty pattern with empty subject = %+v", res)
	}
	pcreMatchForTest(ctx, "", "q", false)
	if got := pcreCacheStatsForTest(t, ctx); got != `{{"q", 0}}` {
		t.Fatalf("stats = %s", got)
	}
}

func TestPcreCacheStatsEvictsFewestHitsWhenFull(t *testing.T) {
	for _, newPattern := range []string{"new", "("} {
		t.Run(newPattern, func(t *testing.T) {
			ctx := newTestExecution()
			for i := 1; i <= pcrePatternCacheSize; i++ {
				pcreMatchForTest(ctx, "x", fmt.Sprintf("p%d", i), false)
			}
			for i := 2; i <= pcrePatternCacheSize; i++ {
				pcreMatchForTest(ctx, "x", fmt.Sprintf("p%d", i), false)
			}
			pcreMatchForTest(ctx, "x", newPattern, false)
			pcreCache := &ctx.Session.runtime.pcre
			pcreCache.mu.Lock()
			defer pcreCache.mu.Unlock()
			want := pcrePatternCacheSize
			if newPattern == "(" {
				want-- // the miss evicts before the compile fails
			}
			if len(pcreCache.entries) != want {
				t.Fatalf("len = %d, want %d", len(pcreCache.entries), want)
			}
			for _, e := range pcreCache.entries {
				if e.pattern == "p1" {
					t.Fatalf("p1 (fewest hits) not evicted: %+v", pcreCache.entries)
				}
			}
		})
	}
}

func TestPcreCacheStatsRequiresWizard(t *testing.T) {
	ctx := newTestExecution()
	ctx.IsWizard = false
	if res := builtinPcreCacheStats(ctx, nil); res.Error != types.E_PERM {
		t.Fatalf("non-wizard = %+v", res)
	}
}
