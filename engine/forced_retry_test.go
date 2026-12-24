package engine

import (
	"bytes"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/metrics"
	taskpkg "github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// The forced-retry property: a task slice that loses its commit and re-runs
// must leave no trace of the lost attempts. One generated program runs on two
// fresh runtimes. Its statements are separated by rival(), a test builtin that
// reads #0.rival through the task's transaction. In the disturbed run rival()
// sometimes also writes #0.rival as another task's commit, so the slice loses
// a real validation and takes the runtime's own retry path. Both runs must
// give the same player output, the same tracebacks and the same written
// database. One worker and a fake clock give both runs the same schedule.

// maxRivalCommits bounds one run's rival commits below escalateAfterAttempts,
// so a slice's losses never reach the attempt that takes the commit gate.
const maxRivalCommits = 40

func FuzzForcedRetryEquivalence(f *testing.F) {
	random := rand.New(rand.NewPCG(2026, 12))
	for range 32 {
		f.Add(randomBytes(random, 64), randomBytes(random, 16))
	}
	f.Fuzz(func(t *testing.T, choices, rivals []byte) {
		source := retryProgram(choices)
		if difference, _ := forcedRetryDifference(t, source, rivals, nil); difference != "" {
			t.Fatalf("a retried run differs: %s\nrivals: %x\nsource:\n%s", difference, rivals, source)
		}
	})
}

func randomBytes(random *rand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(random.Uint32())
	}
	return b
}

// Every action must work and lose commits, or the property checks nothing.
func TestForcedRetryReachesEveryAction(t *testing.T) {
	for action := range len(retryActions) {
		t.Run(retryActions[action].name, func(t *testing.T) {
			source := retryProgram([]byte{0, byte(action), 3, 1, 2, 1, 0, 1, 2})
			difference, disturbed := forcedRetryDifference(t, source, []byte{0x55}, nil)
			if difference != "" {
				t.Fatalf("%s\nsource:\n%s", difference, source)
			}
			if disturbed.retries == 0 {
				t.Fatalf("no commit was lost\nsource:\n%s", source)
			}
			for _, line := range disturbed.output {
				if strings.Contains(line, "traceback") || strings.Contains(line, "caught") && retryActions[action].name != "raise" {
					t.Errorf("the action raised: %s\nsource:\n%s", line, source)
				}
			}
		})
	}
}

// The property must see an attempt's leaked message and its leaked write.
func TestForcedRetryDetectsLeaks(t *testing.T) {
	source := retryProgram([]byte{0, 0, 3})
	for name, leak := range map[string]func(*retryRun, *builtins.Execution){
		"message": func(run *retryRun, _ *builtins.Execution) { run.output = append(run.output, "leaked") },
		"write": func(_ *retryRun, ctx *builtins.Execution) {
			ctx.Store.DirectTxn().SetPropertyValue(0, "extra", types.NewInt(1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			if difference, _ := forcedRetryDifference(t, source, []byte{0xff}, leak); difference == "" {
				t.Fatal("the leak was not detected")
			}
		})
	}
}

// retryRun is everything one run of a program leaves behind.
type retryRun struct {
	output   []string
	database string
	retries  uint64
}

// forcedRetryDifference runs source undisturbed and disturbed. onRival, when
// set, runs after each rival commit.
func forcedRetryDifference(t *testing.T, source string, rivals []byte, onRival func(*retryRun, *builtins.Execution)) (string, retryRun) {
	t.Helper()
	plain := runRetryProgram(t, source, nil, nil)
	if plain.retries != 0 {
		t.Fatalf("the undisturbed run lost %d commits\nsource:\n%s", plain.retries, source)
	}
	disturbed := runRetryProgram(t, source, rivals, onRival)
	if !slices.Equal(plain.output, disturbed.output) {
		return fmt.Sprintf("output\nundisturbed:\n  %s\nretried:\n  %s", strings.Join(plain.output, "\n  "), strings.Join(disturbed.output, "\n  ")), disturbed
	}
	if plain.database != disturbed.database {
		return "database\n" + firstLineDifference(plain.database, disturbed.database), disturbed
	}
	return "", disturbed
}

func firstLineDifference(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range min(len(x), len(y)) {
		if x[i] != y[i] {
			from := max(i-6, 0)
			return fmt.Sprintf("line %d\nundisturbed: %q\nretried:     %q", i+1, x[from:min(i+4, len(x))], y[from:min(i+4, len(y))])
		}
	}
	return fmt.Sprintf("undisturbed has %d lines, retried %d", len(x), len(y))
}

// retryConnection records what reaches the player.
type retryConnection struct {
	benchConnection
	run *retryRun
}

func (c *retryConnection) SendNotification(notes ...taskpkg.PendingNotification) error {
	for _, note := range notes {
		c.run.output = append(c.run.output, note.Message)
	}
	return nil
}

type retryConnManager struct {
	*benchConnManager
	conn *retryConnection
}

func (m *retryConnManager) GetConnection(p types.ObjID) builtins.Connection {
	if p == 0 {
		return m.conn
	}
	return nil
}

func newRetryStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	for id, name := range []string{"root", "thing", "waifs"} {
		b := dbstore.NewObjectBuilder(types.ObjID(id))
		b.SetName(name)
		b.SetOwner(0)
		b.SetLocation(types.ObjNothing)
		b.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagFertile)
		if id == 0 {
			b.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser)
		}
		if err := store.Add(b.Build()); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []struct {
		id    types.ObjID
		name  string
		value types.Value
	}{
		{0, "rival", types.NewInt(0)}, {0, "v", types.NewInt(0)}, {0, "l", types.NewList(nil)},
		{0, "m", types.NewEmptyMap()}, {0, "held", types.NewInt(0)}, {0, "extra", types.NewInt(0)},
		{1, "p", types.NewInt(0)}, {2, ":p", types.NewList(nil)},
	} {
		property := dbstore.NewProperty(p.value, 0, dbstore.PropRead|dbstore.PropWrite, false, true)
		if code := store.DirectTxn().DefineProperty(p.id, p.name, property); code != types.E_NONE {
			t.Fatalf("define #%d.%s: %v", p.id, p.name, code)
		}
	}
	for _, v := range []struct {
		id   types.ObjID
		name string
		code string
	}{
		{0, "deep", "{n, x} = args;\nmine = {n, x};\nrival();\nif (n > 0)\n  mine[1] = this:deep(n - 1, x);\nelse\n  suspend(0);\nendif\nrival();\nmine[2] = mine[2] + 1;\n#0.v = #0.v + 1;\nnotify(#0, tostr(\"deep \", toliteral(mine)));\nreturn mine;"},
		{1, "recycle", "rival();\nnotify(#0, tostr(\"recycle \", toliteral(this.p)));\n#0.l = {@#0.l, this.p};"},
		{2, "make", "return new_waif();"},
	} {
		verb := dbstore.NewVerb([]string{v.name}, 0, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
			dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, strings.Split(v.code, "\n"))
		if _, code := store.AddVerb(v.id, verb); code != types.E_NONE {
			t.Fatalf("add #%d:%s: %v", v.id, v.name, code)
		}
	}
	return store
}

func runRetryProgram(t *testing.T, source string, rivals []byte, onRival func(*retryRun, *builtins.Execution)) retryRun {
	t.Helper()
	// Generated programs may raise; the traceback sender records that.
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	defer slog.SetDefault(logger)
	var run retryRun
	synctest.Test(t, func(t *testing.T) {
		store := newRetryStore(t)
		calls, commits := 0, 0
		var rival builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
			if _, code := ctx.StoreTxn.PropertyValue(0, "rival"); code != types.E_NONE {
				return types.Err(code)
			}
			call := calls
			calls++
			// Nothing can commit while this task holds the commit gate.
			if len(rivals) == 0 || commits >= maxRivalCommits || ctx.StoreTxn.IsCommitGateExempt() ||
				rivals[call/8%len(rivals)]>>(call%8)&1 == 0 {
				return types.Ok(types.NewInt(0))
			}
			commits++
			if code := ctx.Store.DirectTxn().SetPropertyValue(0, "rival", types.NewInt(int64(commits))); code != types.E_NONE {
				t.Errorf("rival commit: %v", code)
			}
			if onRival != nil {
				onRival(&run, ctx)
			}
			return types.Ok(types.NewInt(0))
		}
		rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 1, testBuiltinSlot("rival", 0, 0, []int64{}, &rival))
		connection := &retryConnection{run: &run}
		configureTestHost(rt.Session(), func(host *builtins.Host) {
			host.ConnManager = &retryConnManager{newBenchConnManager(nil), connection}
		})
		rt.SetTracebackSender(func(_ types.ObjID, result types.Result, _ *metrics.Command) {
			run.output = append(run.output, "traceback "+types.NewErr(result.Error).String())
		})
		main := dbstore.NewVerb([]string{"main"}, 0, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
			dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, strings.Split(source, "\n"))
		if _, code := store.AddVerb(0, main); code != types.E_NONE {
			t.Fatalf("add main: %v", code)
		}
		if _, err := rt.RunServerVerbTask(0, "main", nil, 0); err != nil {
			t.Fatalf("%v\nsource:\n%s", err, source)
		}
		for slices := 0; ; slices++ {
			if slices > 2000 {
				t.Fatalf("the program did not finish\nsource:\n%s", source)
			}
			ran := rt.ProcessReadyTasks()
			synctest.Wait()
			if ran != 0 {
				continue
			}
			wake := rt.NextTaskWake()
			if wake.IsZero() {
				break
			}
			time.Sleep(max(time.Until(wake), time.Millisecond))
		}
		for _, unfinished := range rt.taskManager.Unfinished() {
			run.output = append(run.output, fmt.Sprintf("unfinished task in state %v", unfinished.GetState()))
		}
		run.retries = store.CommitRetries()
		if code := store.DirectTxn().SetPropertyValue(0, "rival", types.NewInt(0)); code != types.E_NONE {
			t.Fatal(code)
		}
		var written bytes.Buffer
		if err := dbformat.NewWriter(&written, store.Snapshot()).WriteDatabase(); err != nil {
			t.Fatal(err)
		}
		run.database = written.String()
	})
	return run
}

// retryAction writes one step. n numbers the step within the program and k is
// a small drawn number.
type retryAction struct {
	name  string
	lines func(g *retryGenerator, n, k int) []string
}

// retryActions is filled by init: its nested actions refer back to it.
var retryActions []retryAction

func init() {
	fixed := func(format string) func(*retryGenerator, int, int) []string {
		return func(_ *retryGenerator, n, k int) []string {
			return strings.Split(strings.NewReplacer("@N", fmt.Sprint(n), "@K", fmt.Sprint(k)).Replace(format), "\n")
		}
	}
	nested := func(head, tail string) func(*retryGenerator, int, int) []string {
		return func(g *retryGenerator, n, k int) []string {
			replacer := strings.NewReplacer("@N", fmt.Sprint(n), "@K", fmt.Sprint(k))
			lines := strings.Split(replacer.Replace(head), "\n")
			lines = append(lines, g.block()...)
			return append(lines, strings.Split(replacer.Replace(tail), "\n")...)
		}
	}
	retryActions = []retryAction{
		{"count", fixed("#0.v = #0.v + @K;\nrival();\nx = x + #0.v;")},
		{"list", fixed("#0.l = {@#0.l, {@N, x}};\nrival();\nloc[1] = {@N, loc[1]};\nloc[$] = length(#0.l);")},
		{"map", fixed("#0.m[@K] = {x, @N};\nrival();\ntable[\"k\"][@K] = x;\n#0.m[\"t\"] = table;")},
		{"map delete", fixed("#0.m[@K] = @N;\n#0.m = mapdelete(#0.m, @K);\nrival();\n#0.m[@K] = x;")},
		{"notify", fixed("notify(player, tostr(\"note @N \", x));\nrival();\nnotify(player, toliteral({loc, table, #0.v}));")},
		{"suspend", fixed("x = x + suspend(@K);\nrival();\nloc[$] = {x, @N};")},
		{"fork", nested("fork f@N (@K)\n  x = x + 100;\n  loc[1] = {\"child\", @N};", "endfork\ntasks = {@tasks, f@N};\nrival();\nx = x + 1;")},
		{"loop", nested("for i@N in [1..2]\n  x = x + i@N;\n  suspend(0);", "endfor")},
		{"deep", fixed("got = #0:deep(@K, loc);\nrival();\nloc[1] = got;")},
		{"create", fixed("o = create(#1);\no.p = {@N, o};\nrival();\n#0.l = {@#0.l, o};\nnotify(player, tostr(\"made \", o, \" of \", max_object()));")},
		{"recycle", fixed("o = create(#1);\no.p = {@N, x};\nrival();\nrecycle(o);\nrival();\nx = x + valid(o);")},
		{"move", fixed("o = create(#1);\nrival();\nmove(o, #0);\nsuspend(0);\nrival();\nnotify(player, tostr(\"contents \", toliteral(#0.contents)));")},
		{"anonymous", fixed("#0.held = create(#1, 1);\n#0.held.p = {@N, x};\nrival();\nsuspend(0);\nrival();\nx = x + length(#0.held.p);")},
		{"dropped anonymous", fixed("a = create(#1, 1);\na.p = {\"dropped\", @N};\nrival();\nsuspend(0);\nrival();\na = 0;\nsuspend(0);")},
		{"waif", fixed("w = #2:make();\nw.p = {@N, x};\nrival();\n#0.held = w;\nsuspend(0);\nw.p = {@w.p, @K};\nrival();\nnotify(player, toliteral(#0.held.p));")},
		{"task local", fixed("set_task_local([\"n\" -> @N, \"x\" -> x]);\nrival();\nsuspend(0);\nrival();\nnotify(player, toliteral(task_local()));")},
		{"raise", fixed("try\n  try\n    #0.v = #0.v + 10;\n    rival();\n    raise(E_RANGE, \"step @N\", loc);\n  finally\n    rival();\n    x = x + 1;\n  endtry\nexcept e (ANY)\n  notify(player, tostr(\"caught \", e[2], toliteral(e[3])));\nendtry")},
		{"schema", fixed("add_property(#1, \"q@N\", {x}, {#0, \"rw\"});\nrival();\nadd_verb(#1, {#0, \"rxd\", \"v@N\"}, {\"this\", \"none\", \"this\"});\nset_verb_code(#1, \"v@N\", {\"rival();\", \"return this.q@N;\"});\nrival();\nnotify(player, toliteral(#1:(\"v@N\")()));\nsuspend(0);\ndelete_verb(#1, \"v@N\");\nrival();\ndelete_property(#1, \"q@N\");")},
		{"kill", fixed("fork victim (@K)\n  notify(player, \"victim @N ran\");\nendfork\nrival();\nkill_task(victim);\nrival();\nx = x + 1;")},
		{"resume", fixed("fork waiter (0)\n  got = suspend();\n  rival();\n  notify(player, tostr(\"woken \", toliteral(got)));\nendfork\nsuspend(1);\nrival();\nresume(waiter, {@N, x});\nrival();\nx = x + 1;")},
		{"queue", fixed("rival();\nnotify(player, tostr(\"queued \", length(queued_tasks()), toliteral(callers())));")},
		{"sort", fixed("set_thread_mode(1);\nloc = {@sort({3, @K, 1}), loc[$]};\nrival();\nx = x + loc[1];")},
	}
}

type retryGenerator struct {
	choices []byte
	depth   int
	steps   int
}

func (g *retryGenerator) choose(n int) int {
	if len(g.choices) == 0 {
		return 0
	}
	choice := int(g.choices[0]) % n
	g.choices = g.choices[1:]
	return choice
}

func (g *retryGenerator) step() []string {
	g.steps++
	n := g.steps
	action := retryActions[g.choose(len(retryActions))]
	return append(append([]string{"rival();"}, action.lines(g, n, g.choose(3))...), "rival();")
}

// block is a nested body: one or two steps, at most two blocks deep.
func (g *retryGenerator) block() []string {
	if g.depth == 2 || len(g.choices) == 0 {
		return []string{"rival();"}
	}
	g.depth++
	defer func() { g.depth-- }()
	var lines []string
	for range 1 + g.choose(2) {
		for _, line := range g.step() {
			lines = append(lines, "  "+line)
		}
	}
	return lines
}

// retryProgram renders choices as a program. Every choice list gives a
// complete one, and it reports its own locals at the end.
func retryProgram(choices []byte) string {
	g := &retryGenerator{choices: choices}
	lines := []string{
		"x = 1;", "loc = {0, {1, 2}, 0};", "table = [\"k\" -> [0 -> 0]];", "tasks = {};",
	}
	for range 1 + g.choose(6) {
		lines = append(lines, g.step()...)
	}
	lines = append(lines,
		"#0.v = #0.v + 1;",
		"rival();",
		"notify(player, tostr(\"end \", toliteral({x, loc, table, length(tasks), #0.v, #0.l, #0.m})));",
		"return x;")
	source := strings.Join(lines, "\n")
	if strings.Contains(source, "fork ") {
		// A sort on a background thread, as in Toast, lets another ready task
		// go first or not, depending on when the thread finishes.
		source = strings.ReplaceAll(source, "set_thread_mode(1)", "set_thread_mode(0)")
	}
	return source
}
