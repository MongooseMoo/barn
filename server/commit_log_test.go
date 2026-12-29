package server

import (
	"bytes"
	"cmp"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/db/commitlog"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

const logTestWizard = types.ObjID(3)

func loggedServer(t testing.TB, db string, on bool) *Server {
	t.Helper()
	options := config.DefaultOptions()
	options.CommitLog.Enabled = on
	options.CommitLog.IntervalMS = 5
	s, err := NewServerWithOptions(db, listener.DefaultSpecs(0), 0, options)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LoadDatabase(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopLoggedServer(s) })
	return s
}

// stopLoggedServer ends s without a checkpoint. A second call does nothing.
func stopLoggedServer(s *Server) {
	if s.ctx.Err() == nil {
		s.cancel()
		s.input.Stop()
		s.finishShutdown()
		s.store, s.runtime, s.input = nil, nil, nil
	}
}

// saveWorld writes what a checkpoint would now hold to path, but for the values
// that wait for their :recycle verb. then runs before the world goes on.
func saveWorld(t testing.TB, s *Server, path string, then func()) {
	t.Helper()
	checkpoint, err := s.beginOrdinaryCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = checkpoint.Close() }()
	if err := s.runtime.WithCheckpointBarrier(func() error {
		queued, suspended := s.runtime.TaskSnapshots()
		// A checkpoint has no order for tasks that are due in the same second.
		byID := func(a, b task.Snapshot) int { return cmp.Compare(a.ID, b.ID) }
		slices.SortFunc(queued, byID)
		slices.SortFunc(suspended, byID)
		// One that is due is due, whenever that began.
		for _, tasks := range [][]task.Snapshot{queued, suspended} {
			for i := range tasks {
				if tasks[i].StartTime.Before(time.Now().Add(time.Second)) {
					tasks[i].StartTime = time.Unix(1, 0)
				}
			}
		}
		if err := checkpoint.Capture(s.store, queued, suspended, s.connManager.CheckpointConnections()); err != nil {
			return err
		}
		then()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Serialize(); err != nil {
		t.Fatal(err)
	}
	if err := checkpoint.Publish(); err != nil {
		t.Fatal(err)
	}
}

func waitForLog(t testing.TB, log *commitlog.Log) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); log.Behind() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the commit log does not catch up")
		}
	}
	if err := log.Err(); err != nil {
		t.Fatal(err)
	}
}

// crashCopy copies the database and its log as a crash would leave them.
func crashCopy(t testing.TB, from, to string) {
	t.Helper()
	if err := tryCrashCopy(from, to); err != nil {
		t.Fatal(err)
	}
}

func tryCrashCopy(from, to string) error {
	if err := copyFile(from+".new", to); err != nil {
		return err
	}
	return os.CopyFS(to+".commitlog", os.DirFS(from+".commitlog"))
}

func copyFile(from, to string) error {
	text, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, text, 0o600)
}

func copyTestFile(t testing.TB, from, to string) {
	t.Helper()
	if err := copyFile(from, to); err != nil {
		t.Fatal(err)
	}
}

func sameDatabase(t testing.TB, want, got string) {
	t.Helper()
	a, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		return
	}
	la, lb := bytes.Split(a, []byte("\n")), bytes.Split(b, []byte("\n"))
	for i := range min(len(la), len(lb)) {
		if !bytes.Equal(la[i], lb[i]) {
			from := max(i-45, 0)
			t.Fatalf("recovered world differs at line %d\nlive:\n%s\nrecovered:\n%s", i+1,
				bytes.Join(la[from:min(i+6, len(la))], []byte("\n")), bytes.Join(lb[from:min(i+6, len(lb))], []byte("\n")))
		}
	}
	t.Fatalf("live world has %d lines, recovered %d", len(la), len(lb))
}

// waitingWaifs counts the WAIFs that wait for their :recycle verb by content.
func waitingWaifs(s *Server) map[string]int {
	waifs := types.NewWaifSet(nil)
	for _, value := range s.runtime.PendingFinalizations() {
		if value.Type() == types.TYPE_WAIF {
			waifs.Add(value)
		}
	}
	counts := make(map[string]int)
	for _, waif := range waifs.Values {
		a, _ := waif.GetProperty("a")
		b, _ := waif.GetProperty("b")
		counts[fmt.Sprint(waif, a, b)]++
	}
	return counts
}

var logWorkload = []string{
	`#0.lt_map[tostr(random(400))] = {random(1000), "x"};`,
	`k = tostr(random(400)); if (k in mapkeys(#0.lt_map)) #0.lt_map = mapdelete(#0.lt_map, k); endif`,
	`k = tostr(random(20)); m = #0.lt_deep; if (!(k in mapkeys(m))) m[k] = []; endif m[k][tostr(random(30))] = random(9); #0.lt_deep = m;`,
	`#0.lt_list = {@#0.lt_list, random(1000)}[max(1, length(#0.lt_list) - 30)..$];`,
	`#0.lt_wclass:make(random(20));`,
	`#0.lt_wclass:touch(random(20));`,
	`#0.lt_wclass:drop(random(20));`,
	`o = create(#0.lt_generic); o.name = "thing " + tostr(random(99)); o.lt_value = {o, 1.5}; #0.lt_things = {@#0.lt_things, o};`,
	`l = #0.lt_things; if (l) o = l[random($)]; #0.lt_things = setremove(l, o); recycle(o); endif`,
	`l = #0.lt_things; if (length(l) > 1) move(l[random($)], l[random($)]); endif`,
	`l = #0.lt_things; if (l) o = l[random($)]; n = "p" + tostr(random(5)); if (n in properties(o)) delete_property(o, n); else add_property(o, n, random(50), {player, "rc"}); endif endif`,
	`n = "q" + tostr(random(4)); g = #0.lt_generic; if (n in properties(g)) delete_property(g, n); else add_property(g, n, {n}, {player, "r"}); endif`,
	`l = #0.lt_things; if (l) o = l[random($)]; if (verbs(o)) set_verb_code(o, 1, {"return " + tostr(random(99)) + ";"}); else add_verb(o, {player, "rxd", "lt*verb"}, {"this", "none", "this"}); endif endif`,
	`l = #0.lt_things; if (l) o = l[random($)]; clear_property(o, "lt_value"); o.f = !o.f; endif`,
	`k = random(10); a = create(#0.lt_generic, 1); a.lt_value = {#0.lt_anon[k], #0.lt_wclass:new()}; #0.lt_anon[k] = a;`,
	`#0.lt_anon[random(10)] = 0;`,
	`k = random(10); a = #0.lt_anon[k]; if (typeof(a) != INT) a.name = tostr(random(99)); endif`,
	`w = #0.lt_wclass:new(); w.a = {#0.lt_wclass:new()}; for i in [1..random(4)] suspend(0); #0.lt_count = #0.lt_count + 1; w.b = i; endfor`,
	`w = #0.lt_wclass:new(); w.a = "waiting"; a = create(#0.lt_generic, 1); m = ["w" -> w, "a" -> a]; fork t (0) x = suspend(5000); #0.lt_count = #0.lt_count + x; #0.lt_got = {m, a}; endfork #0.lt_tasks = {@#0.lt_tasks, t};`,
	`fork t (3000 + random(100)) #0.lt_count = t; endfork #0.lt_tasks = {@#0.lt_tasks, t};`,
	"l = #0.lt_tasks; if (l) t = l[random($)]; #0.lt_tasks = setremove(l, t); `kill_task(t) ! E_INVARG'; endif",
	"l = #0.lt_tasks; if (l) t = l[random($)]; #0.lt_tasks = setremove(l, t); `resume(t, 7) ! E_INVARG'; endif",
	`fork t (4000) endfork kill_task(t);`,
	`o = create(#0.lt_wclass, player); chparent(o, #0.lt_generic); recycle(o);`,
	`w = #0.lt_wclass:make(random(20)); try try suspend(0); raise(E_PERM); except (ANY) w.b = "caught"; endtry finally #0.lt_last = {typeof(w), w.a}; endtry`,
}

func prepareLogWorkload(t testing.TB, s *Server) {
	t.Helper()
	for _, line := range []string{
		`for p in ({{"lt_map", []}, {"lt_deep", []}, {"lt_list", {}}, {"lt_things", {}}, {"lt_tasks", {}}, {"lt_count", 0}, {"lt_got", 0}, {"lt_last", 0}, {"lt_recycled", 0}, {"lt_waifs", []}, {"lt_anon", {0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}, {"lt_generic", 0}, {"lt_wclass", 0}}) add_property(#0, p[1], p[2], {player, "rw"}); endfor`,
		`g = #0.lt_generic = create(#1); g.f = 1; add_property(g, "lt_value", 0, {player, "rwc"}); add_verb(g, {player, "xd", "recycle"}, {"this", "none", "this"}); set_verb_code(g, "recycle", {"#0.lt_recycled = #0.lt_recycled + 1;"});`,
		`c = #0.lt_wclass = create(#1); add_property(c, ":a", 0, {player, "rw"}); add_property(c, ":b", 0, {player, "rwc"}); for v in ({"new", "make", "touch", "drop", ":recycle"}) add_verb(c, {player, "rxd", v}, {"this", "none", "this"}); endfor`,
		`c = #0.lt_wclass; set_verb_code(c, "new", {"return new_waif();"}); set_verb_code(c, "make", {"w = this:new(); w.a = args; w.b = [1 -> #0.lt_last]; #0.lt_waifs[args[1]] = w; return w;"}); set_verb_code(c, "touch", {"w = ` + "`#0.lt_waifs[args[1]] ! E_RANGE => 0'" + `; if (typeof(w) == WAIF) w.b = {random(100), #0.lt_last}; endif"}); set_verb_code(c, "drop", {"if (args[1] in mapkeys(#0.lt_waifs)) #0.lt_waifs = mapdelete(#0.lt_waifs, args[1]); endif"}); set_verb_code(c, ":recycle", {"#0.lt_recycled = #0.lt_recycled + 1;"});`,
	} {
		if out := s.runtime.EvalCommandOutput(logTestWizard, line); !strings.HasPrefix(out, "{1,") {
			t.Fatalf("%s\n%s", line, out)
		}
	}
}

// At any moment, a server that recovers from the log has the world of one that
// starts from a checkpoint of that moment.
func TestCommitLogRecoversTheWorld(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	dir := t.TempDir()
	db := filepath.Join(dir, "world.db")
	copyTestFile(t, filepath.Join("..", "Test.db"), db)
	s := loggedServer(t, db, true)
	if err := s.saveFirst(); err != nil {
		t.Fatal(err)
	}
	s.runtime.ReleaseStartupFinalization()
	prepareLogWorkload(t, s)
	for _, line := range logWorkload {
		if out := s.runtime.EvalCommandOutput(logTestWizard, line); !strings.HasPrefix(out, "{1,") {
			t.Errorf("%s\n%s", line, out)
		}
	}
	s.input.Start()
	random := rand.New(rand.NewPCG(seed, 0))
	for round := range 12 {
		var workers sync.WaitGroup
		for range 4 {
			source := rand.New(rand.NewPCG(random.Uint64(), 1))
			workers.Go(func() {
				for range 60 {
					s.runtime.EvalCommandOutput(logTestWizard, logWorkload[source.IntN(len(logWorkload))])
				}
			})
		}
		if round%4 == 2 {
			if err := s.dumpCheckpoint(s.beginOrdinaryCheckpoint, true, checkpointRunning); err != nil {
				t.Fatal(err)
			}
		}
		workers.Wait()
		var waiting map[string]int
		live, crashed := filepath.Join(dir, "live"), filepath.Join(dir, fmt.Sprintf("crash%d", round))
		saveWorld(t, s, live, func() {
			waitForLog(t, s.commitLog)
			waiting = waitingWaifs(s)
			crashCopy(t, db, crashed)
		})
		recovered := loggedServer(t, crashed, false)
		// The checkpoint of a round can start after its last change.
		if !recovered.saveAtStart && round%4 != 2 {
			t.Fatal("nothing was recovered")
		}

		found := waitingWaifs(recovered)
		for content, n := range waiting {
			if found[content] < n {
				t.Errorf("round %d: %d WAIFs with %s wait for their :recycle verb, want %d", round, found[content], content, n)
			}
		}

		saveWorld(t, recovered, crashed+".again", func() {})
		stopLoggedServer(recovered)
		// Loading a task drops the variables it can no longer read, for one.
		copyTestFile(t, live+".new", live)
		restarted := loggedServer(t, live, false)
		saveWorld(t, restarted, live+".again", func() {})
		stopLoggedServer(restarted)
		sameDatabase(t, live+".again.new", crashed+".again.new")
	}
}
