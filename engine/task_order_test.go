package engine

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// orderWorld runs MOO code under the server's wake loop. note(n) stages an
// output effect, as notify() does, so notes come out in the order the slices
// that made them took effect. #0.l is a list for the same by property writes.
type orderWorld struct {
	*testing.T
	rt    *Runtime
	mu    sync.Mutex
	notes []int64
	// meet() returns once two tasks are in it, or false after a second.
	met  chan struct{}
	lost map[int64]bool
}

func newOrderWorld(t *testing.T, options config.Options, workers int) *orderWorld {
	w := &orderWorld{T: t, met: make(chan struct{}), lost: make(map[int64]bool)}
	store := newConflictTestStore(t)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard|dbstore.FlagProgrammer)
	addServerVerbTestObject(t, store, 3, dbstore.FlagUser|dbstore.FlagWizard|dbstore.FlagProgrammer)
	note := builtins.BuiltinFunc(func(ctx *builtins.Execution, args []types.Value) types.Result {
		n := args[0].Int()
		ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{Kind: task.PendingEffectAsyncStart, Start: func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.notes = append(w.notes, n)
		}})
		return types.Ok(types.NewInt(0))
	})
	meet := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
		select {
		case w.met <- struct{}{}:
		case <-w.met:
		case <-time.After(time.Second):
			return types.Ok(types.NewInt(0))
		}
		return types.Ok(types.NewInt(1))
	})
	// lose(n) makes the slice that read #0.v lose its first commit.
	lose := builtins.BuiltinFunc(func(_ *builtins.Execution, args []types.Value) types.Result {
		w.mu.Lock()
		defer w.mu.Unlock()
		if n := args[0].Int(); !w.lost[n] {
			w.lost[n] = true
			if code := store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(n)); code != types.E_NONE {
				return types.Err(code)
			}
		}
		return types.Ok(types.NewInt(0))
	})
	w.rt = newTestRuntimeWithWorkersAndBuiltins(t, store, options, workers,
		testBuiltinSlot("note", 1, 1, []int64{int64(types.TYPE_INT)}, &note),
		testBuiltinSlot("meet", 0, 0, nil, &meet),
		testBuiltinSlot("lose", 1, 1, []int64{int64(types.TYPE_INT)}, &lose))
	_, stop := driveReadyTasks(w.rt)
	t.Cleanup(stop)
	return w
}

func (w *orderWorld) start(player types.ObjID, code string) *Task {
	w.Helper()
	return w.rt.StartEval(player, strings.Split(code, "\n"), func(out EvalOutcome) {
		if len(out.Diagnostics) != 0 || out.Panic != nil || out.Result.Flow == types.FlowException {
			w.Errorf("eval: %+v", out)
		}
	}, nil)
}

// taken returns the notes made since the last call, once there are n.
func (w *orderWorld) taken(n int) []int64 {
	w.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w.mu.Lock()
		got := slices.Clone(w.notes)
		if len(got) >= n {
			w.notes = nil
			w.mu.Unlock()
			return got
		}
		w.mu.Unlock()
		if time.Now().After(deadline) {
			w.Fatalf("only %d of %d notes came: %v", len(got), n, got)
		}
		time.Sleep(time.Millisecond)
	}
}

func upTo(n int64) (all []int64) {
	for i := range n {
		all = append(all, i+1)
	}
	return all
}

// Tasks that become ready together take effect in the order Toast's
// enqueue_waiting and run_ready_tasks (src/tasks.cc) queue and run them. The
// earlier tasks here do more work, so running them side by side reverses them.
func TestTasksReadiedTogetherRunInQueueOrder(t *testing.T) {
	const work = "for j in [1..(12 - i) * 400] endfor "
	for _, test := range []struct {
		name, code string
		want       []int64
	}{
		{"fork 0", `for i in [1..10] fork (0) ` + work + `note(i); endfork endfor`, upTo(10)},
		{"fork delayed", `for i in [1..10] fork (0.03) ` + work + `note(i); endfork endfor`, upTo(10)},
		{"fork property writes", `for i in [1..10] fork (0) x = #0.v; ` + work + `#0.v = x * 2 + i; note(#0.v); endfork endfor`,
			[]int64{1, 4, 11, 26, 57, 120, 247, 502, 1013, 2036}},
		{"resume", `ids = {}; for i in [1..10] fork t (0) suspend(); ` + work + `note(i); endfork ids = {@ids, t}; endfor
			suspend(0.02); for id in (ids) resume(id); endfor`, upTo(10)},
		{"resume of delayed forks' children", `ids = {}; for i in [1..10] fork t (tofloat(i) * 0.001) suspend(); ` + work + `note(i); endfork ids = {@ids, t}; endfor
			suspend(0.05); for id in (ids) resume(id); endfor`, upTo(10)},
		{"resumed before forked", `ids = {}; for i in [1..5] fork t (0) suspend(); ` + work + `note(i); endfork ids = {@ids, t}; endfor
			suspend(0.02); for i in [6..10] fork (0) ` + work + `note(i); endfork endfor for id in (ids) resume(id); endfor`, upTo(10)},
		{"turns", `for i in [1..5] fork (0) for turn in [1..4] ` + work + `note(turn * 10 + i); suspend(0); endfor endfork endfor`,
			[]int64{11, 12, 13, 14, 15, 21, 22, 23, 24, 25, 31, 32, 33, 34, 35, 41, 42, 43, 44, 45}},
		{"parent and fork take turns", `fork (0) i = 1; for turn in [1..4] ` + work + `note(turn * 10 + 1); suspend(0); endfor endfork
			i = 10; for turn in [1..4] suspend(0); ` + work + `note(turn * 10 + 2); endfor`,
			[]int64{11, 12, 21, 22, 31, 32, 41, 42}},
		{"equal waits", `for i in [1..8] fork (0) suspend(0.03); ` + work + `note(i); endfork endfor`, upTo(8)},
		{"forks of forks", `for i in [1..6] fork (0) fork (0) ` + work + `note(i); endfork endfork endfor`, upTo(6)},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newOrderWorld(t, config.DefaultOptions(), 8)
			for round := range 10 {
				w.rt.store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(0))
				w.start(2, test.code)
				if got := w.taken(len(test.want)); !slices.Equal(got, test.want) {
					t.Fatalf("round %d: %v, want %v", round, got, test.want)
				}
			}
		})
	}
}

// barn eval and the offline checkpoint drive tasks in batches.
func TestBatchesKeepQueueOrder(t *testing.T) {
	store := newConflictTestStore(t)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard|dbstore.FlagProgrammer)
	store.DirectTxn().SetPropertyValue(0, "v", types.NewEmptyList())
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 8)
	out := rt.Eval(2, []string{`for i in [1..6] fork (0) for turn in [1..3] for j in [1..(12 - i) * 400] endfor
		#0.v = {@#0.v, turn * 10 + i}; suspend(0); endfor endfork endfor suspend(0.5); return #0.v;`})
	const want = "{11, 12, 13, 14, 15, 16, 21, 22, 23, 24, 25, 26, 31, 32, 33, 34, 35, 36}"
	if out.Panic != nil || out.Result.Val.String() != want {
		t.Fatalf("%+v, want %s", out, want)
	}
}

// Commands typed together on one connection keep their order in the slices
// after suspend(0) and in the tasks they fork.
func TestCommandsOfOneConnectionKeepTheirOrder(t *testing.T) {
	for _, test := range []struct{ name, code string }{
		{"suspend", `i = length(argstr); suspend(0); for j in [1..(12 - i) * 400] endfor note(i);`},
		{"equal waits", `i = length(argstr); suspend(0.03); for j in [1..(12 - i) * 400] endfor note(i);`},
		{"fork", `i = length(argstr); fork (0) for j in [1..(12 - i) * 400] endfor note(i); endfork`},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newOrderWorld(t, config.DefaultOptions(), 8)
			w.rt.store.AddVerb(2, dbstore.NewVerb([]string{"go"}, 2,
				dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
				dbstore.VerbArgs{This: "any", Prep: "any", That: "any"}, []string{test.code}))
			worker := w.rt.NewCommandWorker()
			defer worker.Close()
			for round := range 10 {
				for i := range 6 {
					cmd := command.ParseCommand("go " + strings.Repeat("x", i+1))
					match := command.FindVerb(w.rt.store, 2, 2, cmd)
					if match == nil {
						t.Fatal("no command verb")
					}
					if err := worker.ExecuteVerbTaskSyncWithStart(2, match, cmd, "", nil); err != nil {
						t.Fatal(err)
					}
				}
				if got := w.taken(6); !slices.Equal(got, upTo(6)) {
					t.Fatalf("round %d: %v, want %v", round, got, upTo(6))
				}
			}
		})
	}
}

// A task that is killed, aborted, retried or suspended never keeps the ones
// queued after it from running, and does not disturb their order.
func TestQueueOrderOutlivesItsTasks(t *testing.T) {
	const work = "for j in [1..(12 - i) * 400] endfor "
	const five = `ids = {}; for i in [1..5] fork t (%s) %s endfork ids = {@ids, t}; endfor `
	for _, test := range []struct {
		name, code string
		want       []int64
	}{
		{"killed before it is due", fmt.Sprintf(five, "0.03", work+"note(i);") + `kill_task(ids[1]); kill_task(ids[3]);`, []int64{2, 4, 5}},
		{"killed by the one before", fmt.Sprintf(five, "0", work+"note(i); if (i == 2) kill_task(ids[3]); endif") + ``, nil},
		{"kills itself", fmt.Sprintf(five, "0", work+"if (i == 2) kill_task(task_id()); endif note(i);"), []int64{1, 3, 4, 5}},
		{"raises", fmt.Sprintf(five, "0", work+"if (i == 2) raise(E_INVARG); endif note(i);"), []int64{1, 3, 4, 5}},
		{"runs out of ticks", `add_property($server_options, "bg_ticks", 20000, {#2, "r"}); load_server_options(); ` +
			fmt.Sprintf(five, "0", "while (i == 2) endwhile note(i);"), []int64{1, 3, 4, 5}},
		{"loses its commit", fmt.Sprintf(five, "0", "x = #0.v; "+work+"lose(i); #0.v = x + 1; note(i);"), []int64{1, 2, 3, 4, 5}},
		{"suspends for long", fmt.Sprintf(five, "0", work+"if (i == 2) suspend(600); endif note(i);"), []int64{1, 3, 4, 5}},
		{"suspends for ever", fmt.Sprintf(five, "0", work+"if (i == 2) suspend(); endif note(i);"), []int64{1, 3, 4, 5}},
		{"killed while it takes turns", `fork a (0) while (1) suspend(0); endwhile endfork for i in [1..5] fork (0) suspend(0); ` + work +
			`if (i == 2) kill_task(a); endif note(i); endfork endfor`, upTo(5)},
	} {
		if test.want == nil {
			// ids is captured by each fork before the later forks exist.
			test.code = `for i in [1..5] fork t (0) #0.v = {@#0.v, task_id()}; suspend(0); ` + work +
				`note(i); if (i == 2) kill_task(#0.v[3]); endif endfork endfor`
			test.want = []int64{1, 2, 4, 5}
		}
		for _, limit := range []int{0, 1} {
			t.Run(fmt.Sprintf("%s, limit %d", test.name, limit), func(t *testing.T) {
				w := newOrderWorld(t, config.Options{AdmissionLimit: limit}, 8)
				if strings.Contains(test.code, "$server_options") {
					addServerVerbTestObject(t, w.rt.store, 9, 0)
					w.start(2, `add_property(#0, "server_options", #9, {#2, "r"});`)
				}
				empty := types.NewInt(0)
				if strings.Contains(test.code, "{@#0.v") {
					empty = types.NewEmptyList()
				}
				for round := range 5 {
					w.rt.store.DirectTxn().SetPropertyValue(0, "v", empty)
					clear(w.lost)
					code := test.code
					if round > 0 {
						code = strings.Replace(code, `add_property($server_options, "bg_ticks", 20000, {#2, "r"});`, "", 1)
					}
					w.start(2, code)
					if got := w.taken(len(test.want)); !slices.Equal(got, test.want) {
						t.Fatalf("round %d: %v, want %v", round, got, test.want)
					}
				}
				// Nothing may be left behind that a later task of the group waits for.
				w.start(2, `fork (0) note(99); endfork`)
				if got := w.taken(1); got[0] != 99 {
					t.Fatalf("then %v, want 99", got)
				}
			})
		}
	}
}

// Only tasks that were readied together wait for each other.
func TestUnrelatedTasksRunSideBySide(t *testing.T) {
	const meeting = `if (meet()) note(1); else note(0); endif `
	for _, test := range []struct{ name, first, second string }{
		{"forks of different players", `fork (0) ` + meeting + `endfork`, `fork (0) ` + meeting + `endfork`},
		{"loops with different waits", `fork (0) suspend(0.02); ` + meeting + `endfork fork (0) suspend(0.021); ` + meeting + `endfork`, ``},
		{"loops out of step", `fork (0) suspend(0.02); suspend(0.02); ` + meeting + `endfork fork (0) suspend(0.04); ` + meeting + `endfork`, ``},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newOrderWorld(t, config.DefaultOptions(), 8)
			w.start(2, test.first)
			if test.second != "" {
				w.start(3, test.second)
			}
			if got := w.taken(2); !slices.Equal(got, []int64{1, 1}) {
				t.Fatalf("the two tasks did not run at the same time: %v", got)
			}
		})
	}
}
