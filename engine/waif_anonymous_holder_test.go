package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/config"
)

// Issue #1918: a WAIF whose only holder is a property of an anonymous object
// that persistent state reaches is live. Toast's free_var (utils.cc) destroys
// a WAIF only when its reference count reaches zero, and the anonymous
// object's property holds one, so its :recycle must not run.
func TestWaifHeldByPersistentAnonymousIsNotRecycled(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"obj -> anon -> waif": {`a = create(c, 1);
h.slot = a;
a.held = c:new();
return 1;`, "{0, 12}"},
		"obj -> waif -> anon -> waif": {`a = create(c, 1);
outer = c:new();
outer.ref = a;
h.slot = outer;
a.held = c:new();
return 1;`, "{0, 13}"},
	} {
		t.Run(name, func(t *testing.T) {
			store := newConflictTestStore(t)
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 4)
			runSuspendOrderTask(t, rt, escapeFixtureSetup)
			runSuspendOrderTask(t, rt, `add_property(#0.c, "held", 0, {#0, "rw"}); return 1;`)
			runSuspendOrderTask(t, rt, "c = #0.c;\nh = #0.h;\n"+tc.body)
			rt.flushDeferredGCBarrier(maintenanceBarrierPatience, false)
			got := runSuspendOrderTask(t, rt, `return {#0.c.hits, typeof(#0.h.slot)};`).Result.Val
			if got.String() != tc.want {
				t.Fatalf("{c.hits, typeof(h.slot)} = %v, want %s: no :recycle call", got, tc.want)
			}
		})
	}
}

// Issue #1918, task roots: a WAIF reachable only through an anonymous object a
// suspended task holds in a local is live.
func TestWaifHeldByTaskHeldAnonymousIsNotRecycled(t *testing.T) {
	for name, body := range map[string]string{
		"local -> anon -> waif": `a = create(c, 1);
a.held = c:new();
suspend(0);
return {c.hits, typeof(a.held)};`,
		"local -> waif -> anon -> waif": `a = create(c, 1);
outer = c:new();
outer.ref = a;
a.held = c:new();
a = 0;
suspend(0);
return {c.hits, typeof(outer.ref.held)};`,
	} {
		t.Run(name, func(t *testing.T) {
			store := newConflictTestStore(t)
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 4)
			runSuspendOrderTask(t, rt, escapeFixtureSetup)
			runSuspendOrderTask(t, rt, `add_property(#0.c, "held", 0, {#0, "rw"}); return 1;`)
			program := compileTestProgram(t, rt.registry, "c = #0.c;\n"+body)
			taskID := rt.CreateBackgroundTask(0, program, 0)
			running := rt.GetTask(taskID)
			makeTestWizard(running.Context, store)
			runUntilTerminal(t, rt, running)
			got := running.Result.Val
			if got.String() != "{0, 13}" {
				t.Fatalf("{c.hits, typeof(held)} = %v, want {0, 13}: no :recycle call", got)
			}
		})
	}
}
