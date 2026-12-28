package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/db/commitlog"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/types"
)

// loggedWorld is a running server with the log on and one change after its
// start-up checkpoint.
func loggedWorld(t *testing.T) (db string, s *Server) {
	t.Helper()
	db = filepath.Join(t.TempDir(), "world.db")
	copyTestFile(t, filepath.Join("..", "Test.db"), db)
	s = loggedServer(t, db, true)
	if err := s.saveFirst(); err != nil {
		t.Fatal(err)
	}
	s.runtime.ReleaseStartupFinalization()
	s.input.Start()
	changeWorld(t, s, "after the start")
	return db, s
}

func changeWorld(t *testing.T, s *Server, name string) {
	t.Helper()
	if out := s.runtime.EvalCommandOutput(logTestWizard, `#0.name = "`+name+`";`); !strings.HasPrefix(out, "{1,") {
		t.Fatal(out)
	}
	waitForLog(t, s.commitLog)
}

func worldName(t *testing.T, s *Server) string {
	t.Helper()
	name, code := s.store.DirectTxn().ObjectName(0)
	if code != types.E_NONE {
		t.Fatal(code)
	}
	return name
}

func logFiles(t *testing.T, db string) (names []string) {
	t.Helper()
	entries, err := os.ReadDir(db + ".commitlog")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sqlite") {
			names = append(names, entry.Name())
		}
	}
	return names
}

func startLogged(t *testing.T, db string, change func(*config.CommitLogOptions)) (*Server, error) {
	t.Helper()
	options := config.DefaultOptions()
	options.CommitLog.IntervalMS = 5
	change(&options.CommitLog)
	s, err := NewServerWithOptions(db, listener.DefaultSpecs(0), 0, options)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LoadDatabase(); err != nil {
		return nil, err
	}
	t.Cleanup(func() { stopLoggedServer(s) })
	return s, nil
}

// A checkpoint that never replaced the one before it loses nothing: the files
// of both are read in turn.
func TestCommitLogSpansUnpublishedCheckpoint(t *testing.T) {
	db, s := loggedWorld(t)
	failed := errors.New("no")
	begin := func(path string) (checkpointStage, error) {
		stage, err := s.beginOrdinaryCheckpoint(path)
		return unpublishedCheckpoint{stage, failed}, err
	}
	for _, name := range []string{"second file", "third file"} {
		if err := s.dumpCheckpoint(begin, true, checkpointRunning); !errors.Is(err, failed) {
			t.Fatal(err)
		}
		changeWorld(t, s, name)
	}
	if files := logFiles(t, db); len(files) != 3 {
		t.Fatalf("log files %v, want 3", files)
	}
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	crashCopy(t, db, crashed)
	if got := worldName(t, loggedServer(t, crashed, false)); got != "third file" {
		t.Errorf("recovered %q", got)
	}
	// Without the file in the middle the rest cannot be trusted.
	if err := os.Remove(filepath.Join(crashed+".commitlog", "00000002.sqlite")); err != nil {
		t.Fatal(err)
	}
	if err := s.dumpCheckpoint(s.beginOrdinaryCheckpoint, true, checkpointRunning); err != nil {
		t.Fatal(err)
	}
	if files := logFiles(t, db); len(files) != 1 || files[0] != "00000004.sqlite" {
		t.Errorf("after a checkpoint the log files are %v", files)
	}
}

type unpublishedCheckpoint struct {
	checkpointStage
	err error
}

func (c unpublishedCheckpoint) Serialize() error { return c.err }

// The server does not start on a log with a hole unless told to, and then has
// the changes before it.
func TestCommitLogDamageRefusesStart(t *testing.T) {
	db, s := loggedWorld(t)
	for _, name := range []string{"one", "two", "three"} {
		changeWorld(t, s, name)
	}
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	crashCopy(t, db, crashed)
	wal := filepath.Join(crashed+".commitlog", logFiles(t, crashed)[0]+"-wal")
	text, err := os.ReadFile(wal)
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(string(text), "two")
	if at < 0 {
		t.Fatal("the change is not in the WAL file")
	}
	text[at] = 'T'
	if err := os.WriteFile(wal, text, 0o600); err != nil {
		t.Fatal(err)
	}
	var damage *commitlog.DamageError
	for range 2 { // looking at the damage must not hide it from the next start
		if _, err := startLogged(t, crashed, func(o *config.CommitLogOptions) { o.Enabled = true }); !errors.As(err, &damage) {
			t.Fatalf("start on a damaged log: %v", err)
		}
	}
	s, err = startLogged(t, crashed, func(o *config.CommitLogOptions) { o.IgnoreDamage = true })
	if err != nil {
		t.Fatal(err)
	}
	if got := worldName(t, s); got != "one" {
		t.Errorf("recovered %q, want the last change before the damage", got)
	}
	// A crash now must find the damaged log again.
	for _, file := range logFiles(t, crashed) {
		if strings.Contains(file, ".unused.") {
			t.Errorf("%s was set aside before a checkpoint has what it gave", file)
		}
	}
	if err := s.saveFirst(); err != nil {
		t.Fatal(err)
	}
	for _, file := range logFiles(t, crashed) {
		if !strings.Contains(file, ".unused.") {
			t.Errorf("%s was not set aside", file)
		}
	}
}

// Starting from the database the last checkpoint replaced would silently undo
// what players did since.
func TestCommitLogOfNewerDatabase(t *testing.T) {
	db, _ := loggedWorld(t)
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	crashCopy(t, db, crashed)
	for _, suffix := range []string{"", ".waifids"} {
		if err := os.Rename(crashed+suffix, crashed+".new"+suffix); err != nil {
			t.Fatal(err)
		}
	}
	copyTestFile(t, filepath.Join("..", "Test.db"), crashed)
	if _, err := startLogged(t, crashed, func(*config.CommitLogOptions) {}); err == nil || !strings.Contains(err.Error(), "crashed.db.new") {
		t.Fatalf("start from the older database: %v", err)
	}
	// Another database altogether starts, and the log is kept.
	if err := os.Remove(crashed + ".new"); err != nil {
		t.Fatal(err)
	}
	s, err := startLogged(t, crashed, func(o *config.CommitLogOptions) { o.Enabled = true })
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveFirst(); err != nil {
		t.Fatal(err)
	}
	if files := logFiles(t, crashed); len(files) != 2 {
		t.Errorf("log files %v, want the old one set aside and a new one", files)
	}
}

// After a clean stop the checkpoint has everything and there is no log.
func TestCommitLogGoneAfterFinalCheckpoint(t *testing.T) {
	db, s := loggedWorld(t)
	if err := s.dumpCheckpoint(s.beginOrdinaryCheckpoint, true, checkpointTerminal); err != nil {
		t.Fatal(err)
	}
	if files := logFiles(t, db); len(files) != 0 {
		t.Errorf("log files %v after the final checkpoint", files)
	}
	again := loggedServer(t, db+".new", false)
	if again.saveAtStart || worldName(t, again) != "after the start" {
		t.Errorf("the final checkpoint has %q", worldName(t, again))
	}
}

// A connection of the crashed server is reported as disconnected once, whether
// or not a second crash comes before its hook has run.
func TestCommitLogKeepsConnectionsUntilTold(t *testing.T) {
	db, s := loggedWorld(t)
	conn := s.connManager.NewConnectionFromTransport(newRecordingTransport("player"))
	s.input.loginPlayer(conn, logTestWizard, false)
	changeWorld(t, s, "with a player")
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	crashCopy(t, db, crashed)

	second := loggedServer(t, crashed, true)
	if len(second.checkpointedConns) != 1 || second.checkpointedConns[0].Player != logTestWizard {
		t.Fatalf("connections %v, want the wizard's", second.checkpointedConns)
	}
	if err := second.saveFirst(); err != nil {
		t.Fatal(err)
	}
	changeWorld(t, second, "before the hook")
	before := filepath.Join(t.TempDir(), "before.db")
	crashCopy(t, crashed, before)
	if got := loggedServer(t, before, false).checkpointedConns; len(got) != 1 {
		t.Errorf("a crash before the hook leaves connections %v", got)
	}
	second.callCheckpointedConnectionHooks()
	changeWorld(t, second, "after the hook")
	after := filepath.Join(t.TempDir(), "after.db")
	crashCopy(t, crashed, after)
	if got := loggedServer(t, after, false).checkpointedConns; len(got) != 0 {
		t.Errorf("a crash after the hook leaves connections %v", got)
	}
}

// A WAIF's :recycle verb that has run does not run again after a crash, and one
// that has not runs then.
func TestCommitLogRunsRecycleVerbOnce(t *testing.T) {
	db, s := loggedWorld(t)
	prepareLogWorkload(t, s)
	out := s.runtime.EvalCommandOutput(logTestWizard, `for i in [1..50] w = #0.lt_wclass:new(); w.a = i; endfor`)
	if !strings.HasPrefix(out, "{1,") {
		t.Fatal(out)
	}
	for i := range 6 {
		crashed := filepath.Join(t.TempDir(), "crashed.db")
		if err := s.runtime.WithCheckpointBarrier(func() error {
			waitForLog(t, s.commitLog)
			crashCopy(t, db, crashed)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		again := loggedServer(t, crashed, false)
		waiting := again.runtime.PendingFinalizations()
		again.runtime.ReleaseStartupFinalization()
		again.input.Start()
		ran := func() int64 {
			value, code := again.store.DirectTxn().PropertyValue(0, "lt_recycled")
			if code != types.E_NONE {
				t.Fatal(code)
			}
			return value.Int()
		}
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && (ran() < 50 || len(again.runtime.PendingFinalizations()) != 0); {
			time.Sleep(time.Millisecond)
		}
		if got := ran(); got != 50 {
			t.Errorf("crash %d: %d :recycle verbs ran in all, %d values were waiting", i, got, len(waiting))
		}
		stopLoggedServer(again)
	}
}

// A crash while a task waits for the outside world brings back what it did
// before the call, once, and ends the call with E_INTRPT.
func TestCommitLogInterruptsCall(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	defer outside.Close()
	defer close(release)
	options, err := config.Parse(strings.NewReader("COMMIT_LOG = 1\nCOMMIT_LOG_INTERVAL_MS = 5\nOUTBOUND_ALLOWLIST = "+outside.Listener.Addr().String()), "test")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "world.db")
	copyTestFile(t, filepath.Join("..", "Test.db"), db)
	s, err := NewServerWithOptions(db, listener.DefaultSpecs(0), 0, options)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LoadDatabase(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopLoggedServer(s) })
	if err := s.saveFirst(); err != nil {
		t.Fatal(err)
	}
	s.input.Start()
	out := s.runtime.EvalCommandOutput(logTestWizard, fmt.Sprintf(`add_property(#0, "lt_got", 0, {player, "rw"}); add_property(#0, "lt_count", 0, {player, "rw"}); fork (0) set_thread_mode(0); #0.lt_count = #0.lt_count + 1; got = "nothing"; try got = curl(%q, 0, 60); except e (ANY) got = e[1]; endtry #0.lt_got = {got, #0.lt_count}; endfork`, outside.URL))
	if !strings.HasPrefix(out, "{1,") {
		t.Fatal(out)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no request")
	}
	waitForLog(t, s.commitLog)
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	crashCopy(t, db, crashed)
	again := loggedServer(t, crashed, false)
	again.input.Start()
	want := types.NewList([]types.Value{types.NewErr(types.E_INTRPT), types.NewInt(1)})
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		got, code := again.store.DirectTxn().PropertyValue(0, "lt_got")
		if code != types.E_NONE {
			t.Fatal(code)
		}
		if got.Identical(want) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("after the crash the task stored %v, want %v", got, want)
		}
	}
}
