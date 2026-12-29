package server

import (
	"path/filepath"
	"strings"
	"testing"
)

// A world recovered from the log saves the same database as one restarted from
// a checkpoint of the same moment, after each group of commands.
func TestCommitLogRecoversValues(t *testing.T) {
	const properties = `for p in ({"lt_k", "lt_w", "lt_x", "lt_y", "lt_z", "lt_m"}) add_property(#0, p, 0, {player, "rw"}); endfor`
	const waif = `c = #0.lt_k = create(#1); add_property(c, ":a", 0, {player, "rw"}); add_property(c, ":b", 0, {player, "rwc"}); add_verb(c, {player, "rxd", "new"}, {"this", "none", "this"}); set_verb_code(c, "new", {"return new_waif();"});`
	for _, test := range []struct {
		name          string
		before, after []string
	}{
		{"WAIF the checkpoint has", []string{waif, `w = #0.lt_w = #0.lt_k:new(); w.a = 1;`}, []string{`w = #0.lt_w; w.a = 2;`}},
		{"WAIFs the checkpoint has, shared again", []string{waif, `l = {}; for i in [1..20] w = #0.lt_k:new(); w.a = i; l = {@l, w}; endfor #0.lt_w = l; #0.lt_y = l[7];`}, []string{
			`#0.lt_x = {#0.lt_w[7], #0.lt_w[13], #0.lt_k:new()};`, `w = #0.lt_y; w.a = "seven";`, `w = #0.lt_x[2]; w.b = #0.lt_x[3];`,
		}},
		{"WAIFs in WAIFs and keys", []string{waif, `w = #0.lt_w = #0.lt_k:new(); w.a = 1; #0.lt_x = #0.lt_k:new(); #0.lt_y = w;`}, []string{
			`w = #0.lt_w; x = #0.lt_x; w.a = {x, [1 -> x]}; x.b = {1};`,
			`#0.lt_m = [#0.lt_w -> 1, #0.lt_x -> #0.lt_w];`, `#0.lt_m = [1 -> {#0.lt_w}];`,
			`w = #0.lt_x; w.a = 3;`, `#0.lt_w = 0; #0.lt_y = 0;`,
		}},
		{"numbers", nil, []string{
			`#0.lt_x = {-0.0, 0.0, 1.0e308, 5e-324, 0.1, 1.0 / 3.0};`, `#0.lt_m = [-0.0 -> 1];`, `#0.lt_m[0.0] = 2;`,
			`#0.lt_z = {true, false, E_PERM, #-1, -9223372036854775807 - 1};`, `#0.lt_m = [true -> 1, 1 -> 2, 1.0 -> 3, E_NONE -> 4, "a" -> 5];`,
		}},
		{"keys equal but for case", nil, []string{
			`#0.lt_m = []; for i in [1..100] #0.lt_m[tostr("k", i)] = ["a" -> i]; endfor`, `#0.lt_m["K5"]["A"] = 7;`,
			`m = #0.lt_m; m = mapdelete(m, "k5"); m["K5"] = ["A" -> 8]; #0.lt_m = m;`, `#0.lt_m["k6"] = 0.0;`, `#0.lt_m["k6"] = -0.0;`,
			`#0.lt_m["k7"] = "x";`, `#0.lt_m["k7"] = "X";`, `#0.lt_m["k8"] = 1;`, `#0.lt_m["k8"] = true;`,
		}},
		{"renumbered and recreated objects", []string{`a = create(#1); b = create(a); add_property(a, "q", {1}, {player, "rw"}); #0.lt_x = a; #0.lt_y = b;`}, []string{
			`c = create(#0.lt_y); recycle(#0.lt_x); renumber(c); #0.lt_z = c;`,
			`a = create(#1); add_property(a, "q", 2, {player, "rwc"}); chparent(#0.lt_y, a); b = create(a); recycle(b); recreate(b, a); chparents(b, {a, #1});`,
			`c = create(#1); recycle(c); recreate(c, #1); c.name = "again"; recycle(c);`, `reset_max_object();`,
			`delete_property(#0, "lt_x"); add_property(#0, "lt_x", 5, {player, "c"});`,
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			db := filepath.Join(dir, "world.db")
			copyTestFile(t, filepath.Join("..", "Test.db"), db)
			s := loggedServer(t, db, true)
			if err := s.saveFirst(); err != nil {
				t.Fatal(err)
			}
			s.runtime.ReleaseStartupFinalization()
			s.input.Start()
			run := func(lines []string) {
				for _, line := range lines {
					if out := s.runtime.EvalCommandOutput(logTestWizard, line); !strings.HasPrefix(out, "{1,") {
						t.Fatalf("%s\n%s", line, out)
					}
				}
			}
			run(append([]string{properties}, test.before...))
			if err := s.dumpCheckpoint(s.beginOrdinaryCheckpoint, true, checkpointRunning); err != nil {
				t.Fatal(err)
			}
			run(test.after)
			live, crashed := filepath.Join(dir, "live"), filepath.Join(dir, "crash")
			saveWorld(t, s, live, func() {
				waitForLog(t, s.commitLog)
				crashCopy(t, db, crashed)
			})
			recovered := loggedServer(t, crashed, false)
			if !recovered.saveAtStart {
				t.Error("nothing was recovered")
			}
			saveWorld(t, recovered, crashed+".again", func() {})
			stopLoggedServer(recovered)
			copyTestFile(t, live+".new", live)
			restarted := loggedServer(t, live, false)
			saveWorld(t, restarted, live+".again", func() {})
			stopLoggedServer(restarted)
			sameDatabase(t, live+".again.new", crashed+".again.new")
		})
	}
}
