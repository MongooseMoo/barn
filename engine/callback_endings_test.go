package engine

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

// Endings after which Toast's unwind_stack (execute.cc, FIN_ABORT) still
// re-enters the builtin whose callback the task leaves.
var abortingCallbacks = map[string]string{
	"kill":                   `kill_task(task_id());`,
	"kill in a try":          `try try kill_task(task_id()); except (ANY) #0.log = {}; endtry finally #0.log = {}; endtry`,
	"kill in a called verb":  `#0:ends();`,
	"ticks":                  `while (1) endwhile`,
	"suspend, then kill":     `suspend(0); kill_task(task_id());`,
	"suspend, then ticks":    `suspend(0); while (1) endwhile`,
	"kill in a nested call":  `recycle(#0.nested);`,
	"ticks in a nested call": `recycle(#0.nested_ticks);`,
}

// callbackEndingWorld makes #0.o in #0.room, holding #0.c1 and #0.c2. Every
// :recycle and :exitfunc on them logs its name.
const callbackEndingWorld = `add_property(#0, "log", {}, {player, "rw"}); ` +
	`for name in ({"room", "o", "c1", "c2", "nested", "nested_ticks"}) ` +
	`add_property(#0, name, create(#-1), {player, "rw"}); endfor ` +
	`for name in ({"room", "o"}) x = #0.(name); ` +
	`for hook in ({"recycle", "exitfunc"}) ` +
	`add_verb(x, {player, "rxd", hook}, {"this", "none", "this"}); ` +
	`set_verb_code(x, hook, {tostr("#0.log = {@#0.log, \"", name, ":", hook, "\"};")}); endfor endfor ` +
	`add_verb(#0, {player, "rxd", "ends"}, {"this", "none", "this"}); ` +
	`set_verb_code(#0, "ends", {"kill_task(task_id());"}); ` +
	`for x in ({{#0.nested, "kill_task(task_id());"}, {#0.nested_ticks, "while (1) endwhile"}}) ` +
	`add_verb(x[1], {player, "rxd", "recycle"}, {"this", "none", "this"}); set_verb_code(x[1], "recycle", {x[2]}); endfor ` +
	`move(#0.o, #0.room); move(#0.c1, #0.o); move(#0.c2, #0.o); #0.log = {}; return 1;`

func evalCallbackEnding(t *testing.T, rt *Runtime, code, want string) {
	t.Helper()
	if got := rt.EvalCommandOutput(2, code); got != want {
		t.Fatalf("%s\n= %s, want %s", code, got, want)
	}
}

func TestRecycleCallbackEndsTaskStillDestroys(t *testing.T) {
	for _, hook := range []struct{ object, verb, log string }{
		{"o", "recycle", `{"o:recycle"}`},
		{"o", "exitfunc", `{"o:recycle", "o:exitfunc"}`},
		{"room", "exitfunc", `{"o:recycle", "o:exitfunc", "o:exitfunc", "room:exitfunc"}`},
	} {
		for name, ending := range abortingCallbacks {
			for _, call := range []string{`recycle(#0.o);`, `call_function("recycle", #0.o);`} {
				t.Run(hook.object+":"+hook.verb+"/"+name+"/"+call, func(t *testing.T) {
					rt := NewRuntime(protectedRedirectStore(t))
					defer rt.Stop()
					evalCallbackEnding(t, rt, callbackEndingWorld, "{1, 1}")
					evalCallbackEnding(t, rt, fmt.Sprintf(
						`x = #0.%s; return set_verb_code(x, "%s", {@verb_code(x, "%s"), %s});`,
						hook.object, hook.verb, hook.verb, types.NewStr(ending).String()), "{1, {}}")
					rt.EvalCommandOutput(2, call+` #0.log = {@#0.log, "ran on"};`)
					evalCallbackEnding(t, rt,
						`return {#0.log, valid(#0.o), #0.c1.location, #0.c2.location, #0.room.contents};`,
						"{1, {"+hook.log+", 0, #-1, #-1, {}}}")
				})
			}
		}
	}
}

func TestAnonymousRecycleCallbackEndsTaskStillDestroys(t *testing.T) {
	for name, ending := range abortingCallbacks {
		t.Run(name, func(t *testing.T) {
			rt := NewRuntime(protectedRedirectStore(t))
			defer rt.Stop()
			evalCallbackEnding(t, rt, callbackEndingWorld, "{1, 1}")
			evalCallbackEnding(t, rt, fmt.Sprintf(
				`add_property(#0, "made", create(#0.o, 1), {player, "rw"}); return set_verb_code(#0.o, "recycle", {%s});`,
				types.NewStr(ending).String()), "{1, {}}")
			rt.EvalCommandOutput(2, `recycle(#0.made);`)
			evalCallbackEnding(t, rt, "return {valid(#0.made), valid(#0.o)};", "{1, {0, 1}}")
		})
	}
}

// The cleanup is staged with the slice's other writes, so an attempt that
// loses its commit leaves none of it and the next attempt does it once.
func TestRecycleCallbackEndsTaskOnRetriedAttempt(t *testing.T) {
	for name, create := range map[string]string{"numbered": "create(#0.o)", "anonymous": "create(#0.o, 1)"} {
		t.Run(name, func(t *testing.T) {
			store := protectedRedirectStore(t)
			attempts := 0
			interfere := builtins.BuiltinFunc(func(ctx *builtins.Execution, _ []types.Value) types.Result {
				if attempts++; attempts == 1 {
					if ec := store.DirectTxn().SetPropertyValue(0, "rival", types.NewInt(1)); ec != types.E_NONE {
						return types.Err(ec)
					}
				}
				return types.Ok(types.NewInt(0))
			})
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1,
				testBuiltinSlot("interfere", 0, 0, []int64{}, &interfere))
			defer rt.Stop()
			evalCallbackEnding(t, rt, callbackEndingWorld, "{1, 1}")
			evalCallbackEnding(t, rt, `add_property(#0, "rival", 0, {player, "rw"}); `+
				`add_property(#0, "made", `+create+`, {player, "rw"}); `+
				`return set_verb_code(#0.o, "recycle", {"suspend(0); #0.log = {@#0.log, #0.rival}; interfere(); kill_task(task_id());"});`,
				"{1, {}}")
			rt.EvalCommandOutput(2, `recycle(#0.made);`)
			if attempts != 2 {
				t.Fatalf("the hook ran %d times, want a lost attempt and its retry", attempts)
			}
			evalCallbackEnding(t, rt, "return {#0.log, valid(#0.made)};", "{1, {{1}, 0}}")
		})
	}
}

// An uncaught error is dropped when a finally body it runs suspends, and the
// task then ends with nothing to report, a recycle() on its way out included.
func TestDroppedErrorUnwindsThroughRecycle(t *testing.T) {
	rt := NewRuntime(protectedRedirectStore(t))
	defer rt.Stop()
	evalCallbackEnding(t, rt, callbackEndingWorld, "{1, 1}")
	evalCallbackEnding(t, rt, `return set_verb_code(#0.o, "recycle", {"try raise(E_DIV); finally suspend(0); endtry"});`, "{1, {}}")
	evalCallbackEnding(t, rt, `try recycle(#0.o); finally #0.log = {@#0.log, "finally"}; endtry`, "*Aborted*")
	evalCallbackEnding(t, rt, "return {#0.log, valid(#0.o)};", `{1, {{"finally"}, 0}}`)
}
