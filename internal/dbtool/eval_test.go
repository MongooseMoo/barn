package dbtool

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// evalStore is a Test.db-shaped fixture: #0 is the system object with
// $server_options -> #1, #2 is a programmer and #3 is the first wizard, so the
// tool must evaluate as #3 just as Toast's emergency mode would.
func evalStore(t testing.TB) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	flags := map[types.ObjID]dbstore.ObjectFlags{
		0: dbstore.FlagRead,
		1: dbstore.FlagRead,
		2: dbstore.FlagProgrammer | dbstore.FlagUser | dbstore.FlagRead,
		3: dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser | dbstore.FlagRead,
	}
	for id := types.ObjID(0); id <= 3; id++ {
		b := dbstore.NewObjectBuilder(id)
		b.SetOwner(3)
		b.SetLocation(types.ObjNothing)
		b.SetFlags(flags[id])
		if id == 0 {
			b.SetProperty("server_options", dbstore.NewProperty(types.NewObj(1), 3, dbstore.PropRead, false, true))
		}
		if err := store.Add(b.Build()); err != nil {
			t.Fatalf("add #%d: %v", id, err)
		}
	}
	return store
}

func runEval(t *testing.T, store *dbstore.Store, input string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := EvalExpression(&out, &errOut, store, input, config.DefaultOptions())
	return out.String(), errOut.String(), err
}

func TestEvalSessionCloseReleasesBuiltinHandles(t *testing.T) {
	t.Chdir(t.TempDir())
	// file_open needs files/; the server does not create it.
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, source, inspect string
	}{
		{"file", `return file_open("eval-cleanup", "w+tn");`, "file_name"},
		{"SQLite", `return sqlite_open(":memory:");`, "sqlite_info"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := evalStore(t)
			session, err := NewEvalSession(store, config.DefaultOptions())
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := session.Close(); err != nil {
					t.Errorf("cleanup eval session: %v", err)
				}
			}()
			builtinSession := session.runtime.Session()
			t.Cleanup(func() {
				if err := builtinSession.Close(); err != nil {
					t.Errorf("cleanup builtin session: %v", err)
				}
			})
			outcome, err := session.eval([]string{test.source})
			if err != nil || !completed(outcome) || outcome.Result.Val.Type() != types.TYPE_INT {
				t.Fatalf("open handle through eval: outcome=%+v error=%v", outcome, err)
			}
			ctx := task.NewContext()
			ctx.Programmer, ctx.Store = 3, store // #3 is the store's wizard
			execution := builtinSession.NewExecution(ctx, nil)
			handle := []types.Value{outcome.Result.Val}
			if result, found := builtinSession.CallByNameWithExecution(test.inspect, execution, handle); !found || result.IsError() {
				t.Fatalf("handle before Close: found=%v result=%+v", found, result)
			}
			if err := session.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			execution = builtinSession.NewExecution(ctx, nil)
			if result, found := builtinSession.CallByNameWithExecution(test.inspect, execution, handle); !found || result.Error != types.E_INVARG {
				t.Fatalf("handle after Close: found=%v result=%+v, want E_INVARG", found, result)
			}
			if err := session.Close(); err != nil {
				t.Fatalf("repeated Close: %v", err)
			}
		})
	}
}

func TestEvalExpressionRunsStatementList(t *testing.T) {
	out, errOut, err := runEval(t, evalStore(t), "x = 1; return x + 1;")
	if err != nil {
		t.Fatalf("EvalExpression: %v\nstderr: %s", err, errOut)
	}
	if out != "=> 2\n" {
		t.Fatalf("statement list printed %q, want \"=> 2\\n\"", out)
	}
}

func TestEvalExpressionEvaluatesBareExpression(t *testing.T) {
	out, errOut, err := runEval(t, evalStore(t), "1 + 2")
	if err != nil {
		t.Fatalf("EvalExpression: %v\nstderr: %s", err, errOut)
	}
	if out != "=> 3\n" {
		t.Fatalf("expression printed %q, want \"=> 3\\n\"", out)
	}
}

func TestEvalExpressionRunsAsFirstWizardWithEvalFrame(t *testing.T) {
	out, errOut, err := runEval(t, evalStore(t), "{player, this, verb, caller_perms(), length(callers())}")
	if err != nil {
		t.Fatalf("EvalExpression: %v\nstderr: %s", err, errOut)
	}
	if want := "=> {#3, #-1, \"emergency_mode\", #-1, 0}\n"; out != want {
		t.Fatalf("eval frame printed %q, want %q", out, want)
	}
}

func TestEvalExpressionNotifyWithoutConnectionManager(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
	}{
		{"wizard", `return notify(#2, "offline");`, "=> 1\n"},
		{"programmer self", `set_task_perms(#2); return notify(#2, "offline");`, "=> 1\n"},
		{"programmer other", `set_task_perms(#2); return notify(#3, "offline");`, "Error: E_PERM\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut, err := runEval(t, evalStore(t), tc.input)
			if err != nil || errOut != "" || out != tc.want {
				t.Fatalf("EvalExpression = (%q, %q, %v), want (%q, empty, nil)", out, errOut, err, tc.want)
			}
		})
	}
}

func TestEvalExpressionReportsUncaughtError(t *testing.T) {
	out, _, err := runEval(t, evalStore(t), "return 1 / 0;")
	if err != nil {
		t.Fatalf("EvalExpression: %v", err)
	}
	if out != "Error: E_DIV\n" {
		t.Fatalf("uncaught error printed %q, want \"Error: E_DIV\\n\"", out)
	}
}

func TestEvalExpressionReportsSelfTermination(t *testing.T) {
	out, diagnostics, err := runEval(t, evalStore(t), "return `kill_task(task_id()) ! ANY';")
	if err != nil || diagnostics != "" || out != "=> *Aborted*\n" {
		t.Fatalf("EvalExpression = (%q, %q, %v), want unreported abort", out, diagnostics, err)
	}
}

func TestEvalExpressionRejectsUncompilableInput(t *testing.T) {
	out, errOut, err := runEval(t, evalStore(t), "1 +")
	if err == nil {
		t.Fatal("EvalExpression accepted uncompilable input")
	}
	if out != "" {
		t.Fatalf("stdout = %q, want empty", out)
	}
	if !strings.HasPrefix(errOut, "Compile error: ") {
		t.Fatalf("stderr = %q, want a compile error", errOut)
	}
}

func TestEvalExpressionNeedsAWizard(t *testing.T) {
	_, errOut, err := runEval(t, dbstore.NewStore(), "1")
	if err == nil {
		t.Fatal("EvalExpression ran against a database with no wizard")
	}
	if !strings.Contains(errOut, "no wizard") {
		t.Fatalf("stderr = %q, want the missing-wizard error", errOut)
	}
}

// Toast's emergency mode runs each input as an ordinary activation whose verb
// is "emergency_mode" (server.cc emergency_mode, run_server_program_task), so a
// verb it calls sees that one frame beneath it and no ";" command frames
// (read from the WSL Toast oracle, issue #2206).
func TestEvalFileNestedVerbSeesEvalCallers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "callers.moo")
	if err := os.WriteFile(path, []byte(
		`o = create(#-1); add_verb(o, {player, "rxd", "c"}, {"this", "none", "this"}); set_verb_code(o, "c", {"return callers();"}); r = o:c(); recycle(o); return r;`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := EvalFile(&out, &errOut, evalStore(t), path, config.DefaultOptions()); err != nil {
		t.Fatalf("EvalFile: %v\nstderr: %s", err, errOut.String())
	}
	want := "=> {{#-1, \"emergency_mode\", #3, #-1, #3}}\n-- skipped\n"
	if got := out.String(); got != want {
		t.Fatalf("callers() from a nested verb:\n%s\nwant:\n%s", got, want)
	}
}

// Each input runs in Toast's emergency-mode activation: callers() from the
// input is {}, from code it eval()s it is the bf_eval row above that root, and
// caller and caller_perms() of the input are #-1. Expected lines were read
// from the WSL Toast oracle (ToastStunt 2.8.0_7) through
// scripts/bench_differ.py's lanes. The first input is the nightly
// ToastDifferential program of issue #2206 inside the harness's eval().
func TestEvalFileRootsInputsInEmergencyMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "emergency.moo")
	if err := os.WriteFile(path, []byte(strings.Join([]string{
		`return eval("n = 3;", "f = 2.25;", "s = \"\";", "l = {255, 255, \"$$\\\"\"};", "m = [\"ae\" -> 18446744073709551615, 1 -> \"e\"];", "o = #2;", "9223372036854775807;", "return callers();", "while (chparents(9223372036854775807, {n})[n..n])", "endwhile", "n;", "n;");`,
		`return {player, this, caller, verb, caller_perms(), length(callers())};`,
		`return callers();`,
		`return eval("return callers(1);");`,
		`return eval("return eval(\"return callers();\");");`,
		`o = create(#-1); add_verb(o, {player, "rxd", "c"}, {"this", "none", "this"}); set_verb_code(o, "c", {"return caller_perms();"}); r = o:c(); recycle(o); return r;`,
		`return eval("return {player, this, caller, verb, caller_perms()};");`,
	}, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := EvalFile(&out, &errOut, evalStore(t), path, config.DefaultOptions()); err != nil {
		t.Fatalf("EvalFile: %v\nstderr: %s", err, errOut.String())
	}
	want := strings.Join([]string{
		`=> {1, {{#-1, "eval", #-1, #-1, #3}, {#-1, "emergency_mode", #3, #-1, #3}}}`,
		`=> {#3, #-1, #-1, "emergency_mode", #-1, 0}`,
		`=> {}`,
		`=> {1, {{#-1, "eval", #-1, #-1, #3, 2}, {#-1, "emergency_mode", #3, #-1, #3, 1}}}`,
		`=> {1, {1, {{#-1, "eval", #-1, #-1, #3}, {#-1, "", #3, #-1, #3}, {#-1, "eval", #-1, #-1, #3}, {#-1, "emergency_mode", #3, #-1, #3}}}}`,
		`=> #3`,
		`=> {1, {#3, #-1, #-1, "", #3}}`,
		"-- skipped",
	}, "\n") + "\n"
	if got := out.String(); got != want {
		t.Fatalf("EvalFile output:\n%s\nwant:\n%s", got, want)
	}
}

// A database that already marks a builtin protected and defines its #0:bf_<name>
// wrapper redirects the very first call of a new eval session, before any MOO
// code runs load_server_options(): Toast loads the protect flags at startup
// (functions.cc load_server_options -> load_server_protect_function_flags), in
// emergency mode too. Barn's eval session used to load only the limits, so the
// first add_property of scripts/fuzz_differential.py's walk preamble skipped
// Mongoose's #0:bf_add_property on Barn and ran it on Toast.
func TestEvalSessionLoadsProtectedBuiltinsAtStart(t *testing.T) {
	store := evalStore(t)
	setup := `add_property($server_options, "protect_valid", 1, {player, "r"}); add_verb(#0, {player, "rxd", "bf_valid"}, {"this", "none", "this"}); set_verb_code(#0, "bf_valid", {"return valid(args[1]) + 10;"}); return 1;`
	if out, errOut, err := runEval(t, store, setup); err != nil || out != "=> 1\n" {
		t.Fatalf("setup: %q %q %v", out, errOut, err)
	}
	out, errOut, err := runEval(t, store, `valid(#0)`)
	if err != nil {
		t.Fatalf("eval: %v\nstderr: %s", err, errOut)
	}
	if out != "=> 11\n" {
		t.Fatalf("first call of a new session: got %q, want the #0:bf_valid result \"=> 11\\n\"", out)
	}
}

// A protected builtin called from a frame whose `this` is not #0 is redirected
// to #0:bf_<name>, and load_server_options() on an earlier line governs later
// lines of the same file.
func TestEvalFileRedirectsProtectedBuiltins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "protected.moo")
	lines := []string{
		`add_property($server_options, "protect_valid", 1, {player, "r"}); add_verb(#0, {player, "rxd", "bf_valid"}, {"this", "none", "this"}); set_verb_code(#0, "bf_valid", {"return valid(args[1]) + 10;"}); load_server_options(); return 1;`,
		"",
		"## comment",
		`{valid(#0), valid(#-1)}`,
		`o = create(#-1); add_verb(o, {player, "rxd", "probe"}, {"this", "none", "this"}); set_verb_code(o, "probe", {"return valid(args[1]);"}); r = {o:probe(o), o:probe(#-1)}; recycle(o); return r;`,
		`delete_verb(#0, "bf_valid"); load_server_options(); return valid(#0);`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := EvalFile(&out, &errOut, evalStore(t), path, config.DefaultOptions()); err != nil {
		t.Fatalf("EvalFile: %v\nstderr: %s", err, errOut.String())
	}
	want := strings.Join([]string{
		"=> 1",
		"-- skipped",
		"-- skipped",
		"=> {11, 10}",
		"=> {11, 10}",
		"=> 1", // wizard without a wrapper falls through to the real builtin
		"-- skipped",
	}, "\n") + "\n"
	if got := out.String(); got != want {
		t.Fatalf("EvalFile output:\n%s\nwant:\n%s", got, want)
	}
}

// Toast's emergency mode checks its wizard before every command and moves to
// the lowest-numbered wizard when an earlier command took the flag away
// (server.cc emergency_mode). Issue #1999: ToastDifferential probe F07367
// recycled #0, then F07373 renumbered #2 to #0 and the wizard #3 to #2. Toast
// went on as #2; the tool kept evaluating as the vanished #3, so every later
// probe raised E_PERM.
func TestEvalFileFollowsWizardRenumberedAway(t *testing.T) {
	path := filepath.Join(t.TempDir(), "renumber.moo")
	lines := []string{
		`recycle(#0); return player;`,
		`return {renumber(#2), renumber(#3), player};`,
		`return {player, caller_perms(), valid(#3), eval("return 1;")};`,
		`return player;`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := EvalFile(&out, &errOut, evalStore(t), path, config.DefaultOptions()); err != nil {
		t.Fatalf("EvalFile: %v\nstderr: %s", err, errOut.String())
	}
	want := strings.Join([]string{
		"=> #3",
		"=> {#0, #2, #3}",
		"** Object #3 is not a wizard...",
		"** Now running emergency commands as #2 ...",
		"",
		"=> {#2, #-1, 0, {1, 1}}",
		"=> #2",
		"-- skipped",
	}, "\n") + "\n"
	if got := out.String(); got != want {
		t.Fatalf("EvalFile output:\n%s\nwant:\n%s", got, want)
	}
}

func TestEvalFileReportsCompileErrorsPerLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mixed.moo")
	if err := os.WriteFile(path, []byte("1 +\n2 + 2\nx = 1; return x;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := EvalFile(&out, &errOut, evalStore(t), path, config.DefaultOptions()); err != nil {
		t.Fatalf("EvalFile: %v\nstderr: %s", err, errOut.String())
	}
	got := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(got) != 4 || !strings.HasPrefix(got[0], "Compile error: ") || got[1] != "=> 4" || got[2] != "=> 1" || got[3] != "-- skipped" {
		t.Fatalf("EvalFile output lines = %q", got)
	}
}

// threads() lists background-thread handles, not tasks (Toast background.cc
// bf_threads), so the evaluating task itself is not in it. Issue #1153: the
// ToastDifferential program below returns 0 on Toast because threads() is {}
// and the loop body, whose float..error range raises E_TYPE, never runs.
func TestEvalThreadsOmitsRunningTask(t *testing.T) {
	cases := []struct{ input, want string }{
		{"return threads();", "=> {}\n"},
		{"fork (5) endfork return threads();", "=> {}\n"},
		{"n = 3;\nf = 710.4;\ns = \"ea\";\nl = {255, 10, \"\\\"\"};\n" +
			"m = [\"1\t\" -> 10, 18446744073709551615 -> \"a\"];\no = #1;\n" +
			"`flush_input(#2) ! ANY => -l';\nfor x, n in (threads())\n  {};\n  ;\n" +
			"  for x in [f..E_NACC]\n  endfor\nendfor\n", "=> 0\n"},
	}
	for _, c := range cases {
		out, errOut, err := runEval(t, evalStore(t), c.input)
		if err != nil {
			t.Fatalf("EvalExpression(%q): %v\nstderr: %s", c.input, err, errOut)
		}
		if out != c.want {
			t.Errorf("EvalExpression(%q) printed %q, want %q", c.input, out, c.want)
		}
	}
}

// A nested indexed or range assignment descends only through lists, maps and
// WAIFs (Toast execute.cc OP_PUSH_REF): a string, or any other non-collection,
// on the way down raises E_TYPE before its index is range-checked, and a
// string is never written through. Each expectation was observed on the
// Toast oracle (ToastStunt 2.8.0_7). Issue #1175: the ToastDifferential
// program below raised E_RANGE for "Root Class"[174] where Toast raises E_TYPE.
func TestEvalNestedAssignmentThroughNonCollectionRaisesType(t *testing.T) {
	cases := []struct{ input, want string }{
		{"n = 3;\nf = 710.4;\ns = \"%%\";\nl = {3, 3, \"\\\\\\\"\"};\n" +
			"m = [\"\t%e%a\" -> 21, 21 -> \"\"];\no = #2;\n" +
			"while acc (n = (m = 3) << (#1.name[174][3..0] = n))\nendwhile\n", "Error: E_TYPE\n"},
		{`x = "Root Class"; x[174][3..0] = 3; return x;`, "Error: E_TYPE\n"},
		{`x = "Root Class"; x[1][1..0] = "a"; return x;`, "Error: E_TYPE\n"},
		{`x = "Root Class"; x[1][1] = "a"; return x;`, "Error: E_TYPE\n"},
		{`x = "Root Class"; x[174][1] = "a"; return x;`, "Error: E_TYPE\n"},
		{`x = {"abc"}; x[1][1][1] = "z"; return x;`, "Error: E_TYPE\n"},
		{`x = {"abc"}; x[1][5][1] = "z"; return x;`, "Error: E_TYPE\n"},
		{`x = {"abc"}; x[1][1][1..0] = "z"; return x;`, "Error: E_TYPE\n"},
		{`x = ["a" -> "abc"]; x["a"][1][1] = "z"; return x;`, "Error: E_TYPE\n"},
		{`x = 5; x[1][1] = 3; return x;`, "Error: E_TYPE\n"},
		// The last level may still be a string, and lists and maps descend.
		{`x = {"abc"}; x[1][1] = "z"; return x;`, "=> {\"zbc\"}\n"},
		{`x = {"abc"}; x[1][1..0] = "z"; return x;`, "=> {\"zabc\"}\n"},
		{`x = ["a" -> {1, 2}]; x["a"][2] = 5; return x;`, "=> [\"a\" -> {1, 5}]\n"},
		{`x = {{1, 2}}; x[1][3] = 5; return x;`, "Error: E_RANGE\n"},
		{`x = {{1, 2}}; x[2][1] = 5; return x;`, "Error: E_RANGE\n"},
	}
	for _, c := range cases {
		out, errOut, err := runEval(t, evalStore(t), c.input)
		if err != nil {
			t.Fatalf("EvalExpression(%q): %v\nstderr: %s", c.input, err, errOut)
		}
		if out != c.want {
			t.Errorf("EvalExpression(%q) printed %q, want %q", c.input, out, c.want)
		}
	}
}

// locate_by_name() matches its needle as given (Toast objects.cc
// locate_by_name_callback with utils.cc strindex): neither the needle nor the
// object names are trimmed, and an empty needle occurs in every name, so ""
// returns every valid object. Each expectation was observed on the Toast
// oracle (ToastStunt 2.8.0_7). Issue #1207: the ToastDifferential program
// below raised E_RANGE from locate_by_name("")[^] where Toast's
// locate_by_name("") is nonempty, so the catch expression yields the list l
// and the map literal raises E_TYPE for that list key.
func TestEvalLocateByNameMatchesUntrimmedNeedle(t *testing.T) {
	store := dbstore.NewStore()
	names := []string{"System Object", " Trail ", "a b", "Wizard"}
	for id := types.ObjID(0); id <= 3; id++ {
		b := dbstore.NewObjectBuilder(id)
		b.SetOwner(3)
		b.SetLocation(types.ObjNothing)
		b.SetName(names[id])
		b.SetFlags(dbstore.FlagRead)
		if id == 3 {
			b.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser | dbstore.FlagRead)
		}
		if err := store.Add(b.Build()); err != nil {
			t.Fatalf("add #%d: %v", id, err)
		}
	}
	cases := []struct{ input, want string }{
		{"n = 9223372036854775807;\nf = 1e-07;\ns = \"\\\\e\t$%\";\n" +
			"l = {9223372036854775807, 9223372036854775807, \"\\\\$%1a\"};\n" +
			"m = [\"b\" -> 10, 10 -> \"\t$%\"];\no = #-2;\n" +
			"n = ([#0 -> l, \"\\\\1a\\\\a\\\\\" -> {2, 2}, `l ! E_INTRPT, locate_by_name(\"\")[^] => n' -> 131 ? E_TYPE | 1.5, " +
			"1.5:initialize(255, 1.0) -> \"\"[2147483648..l]]) &. \"\t$%1\".owner ? abs() | n;\nn;\n", "Error: E_TYPE\n"},
		{`return locate_by_name("");`, "=> {#0, #1, #2, #3}\n"},
		{`return locate_by_name("", 1);`, "=> {#0, #1, #2, #3}\n"},
		{`return locate_by_name("")[^];`, "=> #0\n"},
		{`return locate_by_name(" ");`, "=> {#0, #1, #2}\n"},
		{`return locate_by_name("  ");`, "=> {}\n"},
		{`return locate_by_name(" trail");`, "=> {#1}\n"},
		{`return locate_by_name(" Trail ", 1);`, "=> {#1}\n"},
		{`return locate_by_name(" b");`, "=> {#2}\n"},
		{`return locate_by_name(" wizard");`, "=> {}\n"},
	}
	for _, c := range cases {
		out, errOut, err := runEval(t, store, c.input)
		if err != nil {
			t.Fatalf("EvalExpression(%q): %v\nstderr: %s", c.input, err, errOut)
		}
		if out != c.want {
			t.Errorf("EvalExpression(%q) printed %q, want %q", c.input, out, c.want)
		}
	}
}
