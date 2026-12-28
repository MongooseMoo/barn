package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

// Toast queues a WAIF when its reference count reaches zero, whatever dropped
// the last reference (utils.cc complex_free_var), and calls its :recycle once
// (server.cc recycle_waifs). Each body below drops the last reference to want
// values in one of the ways MOO code can; MAKE makes one.
var discardBodies = []struct {
	name, body string
	want       int64
}{
	{"statement", `MAKE;`, 1},
	{"statement in a loop", `for i in [1..5] MAKE; endfor`, 5},
	{"builtin argument", `typeof(MAKE);`, 1},
	{"verb argument", `c:id(MAKE);`, 1},
	{"receiver", `MAKE:nop();`, 1},
	{"overwritten local", `w = MAKE; w = 0;`, 1},
	{"local at return", `w = MAKE;`, 1},
	{"list element", `{MAKE};`, 1},
	{"map value", `length([1 -> MAKE]);`, 1},
	{"index of a temporary", `{MAKE, 3}[2];`, 1},
	{"slice of a temporary", `{MAKE, 3}[2..2];`, 1},
	{"replaced element", `l = {MAKE}; l[1] = 0;`, 1},
	{"comparison", `x = MAKE == 1;`, 1},
	{"membership", `x = MAKE in {1};`, 1},
	{"condition", `if (MAKE) endif`, 1},
	{"conditional expression", `x = MAKE ? 1 | 2;`, 1},
	{"negation", `x = !MAKE;`, 1},
	{"property of a temporary", `x = MAKE.owner;`, 1},
	{"exception value", `try raise(E_PERM, "x", MAKE); except (ANY) endtry`, 1},
	{"caught expression", "`MAKE + 1 ! ANY';", 1},
	{"eval result", `eval("c = #0.c; return MAKE;");`, 1},
	{"finally", `try MAKE; finally MAKE; endtry`, 2},
	{"operand across a suspend", `length({MAKE, suspend(0)});`, 1},
	{"suspend() result", `fork t (0) suspend(); endfork suspend(0); resume(t, MAKE);`, 1},
	{"uncaught exception", `fork (0) raise(E_PERM, "x", MAKE); endfork`, 1},
	{"task result", `return MAKE;`, 1},
	{"tick limit", `fork (0) w = MAKE; suspend(0); while (1) endwhile endfork`, 1},
	{"kill_task of itself", `fork (0) w = MAKE; suspend(0); kill_task(task_id()); endfork`, 1},
	{"kill_task of a suspended task", `fork t (0) w = MAKE; suspend(); endfork suspend(0); kill_task(t);`, 1},
	{"kill_task of a waiting fork", `w = MAKE; fork t (100) typeof(w); endfork w = 0; suspend(0); kill_task(t);`, 1},
	{"set_task_local", `set_task_local(MAKE); suspend(0); set_task_local(0);`, 1},
	{"task-local value at the end", `set_task_local({MAKE}); suspend(0);`, 1},
	{"property", `h.slot = MAKE; suspend(0); h.slot = 0;`, 1},
	{"recycled holder", `o = create(#-1); add_property(o, "q", MAKE, {#0, ""}); suspend(0); recycle(o);`, 1},
	{"deleted property", `add_property(h, "q", MAKE, {#0, ""}); suspend(0); delete_property(h, "q");`, 1},
	{"override of a deleted property", `add_property(h, "q", 0, {#0, ""}); o = create(h); o.q = MAKE; o = 0; suspend(0); delete_property(h, "q");`, 1},
	{"cleared property", `add_property(h, "q", 0, {#0, ""}); o = create(h); o.q = MAKE; suspend(0); clear_property(o, "q");`, 1},
	{"property lost with its parent", `add_property(h, "q", 0, {#0, ""}); o = create(h); o.q = MAKE; suspend(0); chparent(o, #-1);`, 1},
	{"override lost with a recycled parent", `add_property(h, "q", 0, {#0, ""}); o = create(h); o.q = MAKE; suspend(0); recycle(h);`, 1},
	{"property of a discarded WAIF", `w = c:new(); w.ref = {MAKE}; h.slot = w; w = 0; suspend(0); suspend(0); h.slot = 0;`, 2},
	{"property of a discarded anonymous object", `w = create(c, 1); w.(":ref") = MAKE; h.slot = w; w = 0; suspend(0); suspend(0); h.slot = 0;`, 2},
}

func discardRuntime(t *testing.T) *Runtime {
	t.Helper()
	rt := newTestRuntimeWithWorkersAndBuiltins(t, newConflictTestStore(t), config.DefaultOptions(), 4)
	runSuspendOrderTask(t, rt, escapeFixtureSetup)
	runSuspendOrderTask(t, rt, `c = #0.c;
add_verb(c, {#0, "xd", "id"}, {"this", "none", "this"});
set_verb_code(c, "id", {"return args[1];"});
for name in ({"nop", ":nop"})
  add_verb(c, {#0, "xd", name}, {"this", "none", "this"});
  set_verb_code(c, name, {"return 1;"});
endfor
return 1;`)
	return rt
}

// settledHits is c.hits once no sweep adds to it: a value freed with its holder
// is recycled by a later sweep than the holder.
func settledHits(t *testing.T, rt *Runtime) int64 {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for quiet := 0; quiet < 5; {
		if time.Now().After(deadline) {
			t.Fatal("the deferred finalizer never ran out of work")
		}
		rt.lifecycle.Mu.Lock()
		rt.lifecycle.LastGCCost = 0
		pending := rt.deferredWorkPendingLocked()
		rt.lifecycle.Mu.Unlock()
		if rt.ProcessReadyTasks() != 0 || pending {
			quiet = 0
			rt.flushDeferredGCBarrier(maintenanceBarrierPatience, false)
		} else {
			quiet++
		}
	}
	hits, ec := rt.store.DirectTxn().PropertyValue(mustObjectProperty(t, rt, "c"), "hits")
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	return hits.Int()
}

func mustObjectProperty(t *testing.T, rt *Runtime, name string) types.ObjID {
	t.Helper()
	value, ec := rt.store.DirectTxn().PropertyValue(0, name)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	return value.ID()
}

func TestDiscardedValueIsRecycledOnce(t *testing.T) {
	makers := map[string]string{"waif": "c:make()", "anon": "create(c, 1)"}
	for _, tc := range discardBodies {
		for kind, maker := range makers {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				rt := discardRuntime(t)
				src := "c = #0.c;\nh = #0.h;\n" + strings.ReplaceAll(tc.body, "MAKE", maker) + "\nreturn 0;"
				runSuspendOrderTask(t, rt, src)
				if got := settledHits(t, rt); got != tc.want {
					t.Fatalf("%d :recycle calls, want %d", got, tc.want)
				}
			})
		}
	}
}

// A discarded WAIF's verb runs before that of a WAIF only it holds, and one it
// saves is not recycled.
func TestDiscardedWaifHoldsItsPropertiesUntilItIsFreed(t *testing.T) {
	rt := discardRuntime(t)
	runSuspendOrderTask(t, rt, `c = #0.c;
add_property(c, "order", {}, {#0, "rw"});
add_property(c, ":name", "", {#0, "rw"});
set_verb_code(c, ":recycle", {
  "this.class.hits = this.class.hits + 1;",
  "this.class.order = {@this.class.order, this.name};",
  "if (this.name == \"saver\")", "  #0.h.slot = this.ref;", "endif"});
outer = c:new(); inner = c:new(); outer.name = "outer"; inner.name = "inner";
outer.ref = inner; inner = 0;
saver = c:new(); kept = c:new(); saver.name = "saver"; kept.name = "kept";
saver.ref = kept; kept = 0;
#0.got = {outer, saver};
outer = saver = 0;
suspend(0);
#0.got = 0;
return 0;`)
	if got := settledHits(t, rt); got != 3 {
		t.Fatalf("%d :recycle calls, want 3", got)
	}
	order, _ := rt.store.DirectTxn().PropertyValue(mustObjectProperty(t, rt, "c"), "order")
	if want := `{"outer", "saver", "inner"}`; order.String() != want {
		t.Fatalf("order = %v, want %s", order, want)
	}
	runSuspendOrderTask(t, rt, `#0.h.slot = 0; return 0;`)
	if got := settledHits(t, rt); got != 4 {
		t.Fatalf("%d :recycle calls after the saved WAIF was dropped, want 4", got)
	}
}

// A WAIF something still holds is not recycled.
func TestHeldWaifIsNotRecycled(t *testing.T) {
	for i, body := range []string{
		`h.slot = c:make();`,
		`h.slot = {c:make()}; x = h.slot[1]; x = 0;`,
		`w = c:new(); h.slot = c:make(); c:setref(w, h.slot); h.hits = 1;`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			rt := discardRuntime(t)
			runSuspendOrderTask(t, rt, "c = #0.c;\nh = #0.h;\nadd_property(h, \"hits\", 0, {#0, \"rw\"});\n"+body+"\nreturn 0;")
			want, _ := rt.store.DirectTxn().PropertyValue(mustObjectProperty(t, rt, "h"), "hits")
			if got := settledHits(t, rt); got != want.Int() {
				t.Fatalf("%d :recycle calls, want %v", got, want)
			}
		})
	}
}

// The WAIFs of a slice that a kill_task() stopped never existed.
func TestKilledSliceRecyclesOnlyCommittedWaifs(t *testing.T) {
	store := newConflictTestStore(t)
	var rt *Runtime
	var killer *Task
	rt = newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 4, runOtherOnce(t, &rt, &killer))
	runSuspendOrderTask(t, rt, escapeFixtureSetup)
	victim := registerRowTask(t, rt, 6401, 0, `c = #0.c;
w = c:new();
suspend(0);
x = c:new();
#0.got = 5;
run_other();
return 1;`)
	makeTestWizard(victim.Context, store)
	killer = newRowTask(t, rt, 6402, 0, "return kill_task(6401);")
	makeTestWizard(killer.Context, store)
	if err := rt.runTask(victim); err != nil {
		t.Fatal(err)
	}
	runUntilTerminal(t, rt, victim)
	if got := resultString(killer); got != "0" {
		t.Fatalf("kill_task() = %s, want 0", got)
	}
	if got := settledHits(t, rt); got != 1 {
		t.Fatalf("%d :recycle calls, want 1 for the WAIF the committed slice made", got)
	}
}

// The compiler keeps some values in temporaries that outlive the construct that
// used them. A task that goes on after one must not hold the value there, and
// must hold it while the construct is unfinished. #0.got is how many :recycle
// calls had run at each point.
func TestCompilerTemporaryHoldsValueOnlyWhileInUse(t *testing.T) {
	const settle = ` suspend(0); suspend(0); suspend(0); suspend(0);`
	const note = settle + ` g = {@g, c.hits};`
	for _, tc := range []struct{ name, body, want string }{
		{"map literal", `length([1 -> c:make()]);` + note, `{1}`},
		{"map literal in a dropped local", `m = [1 -> c:make()]; m = 0;` + note, `{1}`},
		{"unfinished map literal", `length([1 -> c:make(), 2 -> c:mark()]);` + note, `{0, 1}`},
		{"list index", `x = {c:make(), 3}[$];` + note, `{1}`},
		{"list range", `x = {c:make(), 3}[$..$];` + note, `{1}`},
		{"unfinished list index", `x = {c:make(), 3}[$ - c:mark()];` + note, `{0, 1}`},
		{"list loop", `for w in ({c:make(), 1}) endfor` + note, `{1}`},
		{"list loop left by break", `for w in ({1, c:make()}) break; endfor` + note, `{1}`},
		{"unfinished list loop", `for w in ({c:make(), 1})` + note + ` endfor` + note, `{0, 0, 1}`},
		{"list loop continued through a cleanup", `for w in ({1, c:make()}) try if (w == 1) continue; endif finally` + note + ` endtry endfor w = 0;` + note, `{0, 0, 1}`},
		{"list loop in a handler's reach", `for w in ({1, 2, c:make()}) try if (w == 1)` + note + ` raise(E_PERM); endif except (ANY) endtry endfor w = 0;` + note, `{0, 1}`},
		{"map loop", `for w in ([1 -> c:make()]) endfor w = 0;` + note, `{1}`},
		{"indexed assignment", `l = {{c:make()}}; l[1][1] = 0;` + note, `{1}`},
		{"range assignment", `l = {c:make(), 2}; l[1..1] = {};` + note, `{1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := discardRuntime(t)
			runSuspendOrderTask(t, rt, `c = #0.c; add_verb(c, {#0, "xd", "mark"}, {"this", "none", "this"});
set_verb_code(c, "mark", {"suspend(0); suspend(0); suspend(0);", "#0.got = {this.hits};", "return 0;"});
#0.got = {}; return 0;`)
			// A sweep takes its roots from registered tasks.
			tk := registerRowTask(t, rt, 6500, 0, `c = #0.c; g = {}; `+tc.body+` #0.got = {@#0.got, @g}; return 0;`)
			makeTestWizard(tk.Context, rt.store)
			if err := rt.runTask(tk); err != nil {
				t.Fatal(err)
			}
			runUntilTerminal(t, rt, tk)
			got, _ := rt.store.DirectTxn().PropertyValue(0, "got")
			if got.String() != tc.want {
				t.Fatalf(":recycle calls = %v, want %s", got, tc.want)
			}
		})
	}
}
