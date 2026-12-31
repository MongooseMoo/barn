package engine

// Real-database Mongoose workload harness.
//
// Unlike mvcc_workload_bench_test.go (synthetic fixture, precompiled eval
// programs), this loads the REAL mongoose database and drives REAL command
// lines through the production per-line path:
//
//   command.ParsePlayerCommand -> #0:do_command (full Mongoose dispatch)
//     -> fallback command.FindVerb -> ExecuteVerbTaskSync
//
// exactly as server/input_processor.go:processCommand does, minus the network
// connection plumbing. notify() is a successful no-op via a stub connection
// manager that reports the simulated players as connected (so @who-style
// verbs see a realistic player list) but has no live connections.
//
// Gated behind BARN_MONGOOSE_BENCH=1. Knobs:
//   BARN_MONGOOSE_DB          database path (default ../mongoose.db.new)
//   BARN_MONGOOSE_PLAYERS     comma list of concurrency levels (default 1,4,16)
//   BARN_MONGOOSE_RESIDENTS=1 use real players already alone in leaf rooms
//                             and set home there instead of relocating them
//   BARN_MONGOOSE_SYNTHETIC=1 create fresh #410 players in private #2700 rooms
//                             in memory, using the same resident checks
//   BARN_MONGOOSE_WARMUP      warm-up window   (default 2s)
//   BARN_MONGOOSE_MEASURE     measure window   (default 8s)
//   BARN_MONGOOSE_RATE        aggregate scheduled commands/s (default unpaced)
//   BARN_MONGOOSE_FLIGHT_RECORDER=1 records the Go trace window without writing snapshots
//   BARN_MONGOOSE_COMPLETION_TIMEOUT terminal-drain deadline per command (default 10s)
//   BARN_MONGOOSE_PRINCIPAL_LIMIT task slices one programmer may run at once
//                             (default as profiles/barn/mongoose-outbound-off.conf, the options of every run)
//   BARN_MONGOOSE_PROMOTE     "0" disables PROMOTE_NUMBERS (default ON, as deployed)
//   BARN_MONGOOSE_STALE_READS non-empty samples the clock at property reads, so the
//                             census can say which losses read an already-stale slot
//   BARN_MONGOOSE_CENSUS_TOP  conflict-census rows printed per level (default 25)
//   BARN_MONGOOSE_SOUND_DB    the deployment's sound.sqlite; copied to
//                             files/sqlite/sound.sqlite before #0:server_started
//   BARN_MONGOOSE_MOO_PATCH   path to a MOO program evaluated once as #2 after the
//                             snapshot repairs and before the workload (independent
//                             of BARN_MONGOOSE_REPAIR); it must return a true value
//                             on success, and the test fails otherwise
//   BARN_MONGOOSE_COMMIT_LOG  save every change to a commit log in this directory, as
//                             COMMIT_LOG does; the log is deleted at the end
//   BARN_MONGOOSE_CPUPROFILE  write Go CPU profile (startup, warmup, measurement, drain)
//   BARN_MONGOOSE_SETUP     MOO code to run as a wizard in the loaded copy before play
//   BARN_MONGOOSE_TURNS     1 reports what ready tasks waited for, by verb
//   BARN_MONGOOSE_MOOPROFILE prefix for MOO profiles, one per measured player level
//   BARN_MONGOOSE_OPPROFILE prefix for per-instruction CPU profiles, one per measured
//                             level; needs a build with -tags opprofile
//   BARN_MONGOOSE_OPCOUNT     1 counts executions of each instruction instead of timing them
//   BARN_MONGOOSE_LOG_DIR    capture existing debug diagnostics as JSON run logs
//   BARN_MONGOOSE_MEMPROFILE  write the final heap profile and a pair per measured window
//   BARN_MONGOOSE_GOGC        GC target percentage; unset (and GOGC unset), the
//                             server's default config.DefaultGCPercent, as cmd/barn
//                             applies it; the log line states what is in effect
//   BARN_MONGOOSE_MEMLIMIT_MIB soft memory limit in MiB (cmd/barn -gomemlimit-mib)
//   BARN_MONGOOSE_MEMSTATS    non-empty returns load garbage to the system after load,
//                             as server.LoadDatabase does, logs memory before the
//                             workload, and samples it every second of each measure window
//   BARN_MONGOOSE_IDLE        with MEMSTATS, wait this long after each window with no
//                             commands, collect, and log memory again

import (
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	rtmetrics "runtime/metrics"
	"runtime/pprof"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/db/commitlog"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/internal/flightrecorder"
	"github.com/MongooseMoo/barn/internal/leakcheck"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/internal/mooprof"
	"github.com/MongooseMoo/barn/logging"
	"github.com/MongooseMoo/barn/metrics"
	taskpkg "github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// --- stub connection manager ------------------------------------------------

// benchConnection is a real-enough Connection for the simulated players:
// output sinks to nowhere, but idle/connected times behave like production so
// db code calling idle_seconds()/connected_seconds() (@who, room renders) gets
// answers instead of E_INVARG (network.go resolveConnection nil → E_INVARG).
type benchConnection struct {
	id          int64
	connectedAt time.Time
	lastActive  atomic.Int64 // unix seconds
}

func (c *benchConnection) ConnectionID() int64 { return c.id }

// Simulated benchmark players remain connected throughout the workload.
func (c *benchConnection) Done() <-chan struct{} { return nil }

func (c *benchConnection) Send(string) error                                     { return nil }
func (c *benchConnection) SendNotification(...taskpkg.PendingNotification) error { return nil }
func (c *benchConnection) Buffer(string)                                         {}
func (c *benchConnection) Flush() error                                          { return nil }
func (c *benchConnection) RemoteAddr() string                                    { return "bench-harness" }
func (c *benchConnection) LocalAddr() string                                     { return "" }
func (c *benchConnection) GetOutputPrefix() string                               { return "" }
func (c *benchConnection) GetOutputSuffix() string                               { return "" }
func (c *benchConnection) BufferedOutputLength() int                             { return 0 }
func (c *benchConnection) ConnectedSeconds() int64 {
	return int64(time.Since(c.connectedAt).Seconds())
}
func (c *benchConnection) IdleSeconds() int64 {
	idle := time.Now().Unix() - c.lastActive.Load()
	if idle < 0 {
		idle = 0
	}
	return idle
}
func (c *benchConnection) GetResolvedName() string { return "bench-harness" }
func (c *benchConnection) ListenerPort() (int64, bool) {
	return 7777, true
}

func (c *benchConnection) touch() { c.lastActive.Store(time.Now().Unix()) }

type benchConnManager struct {
	players []types.ObjID
	conns   map[types.ObjID]*benchConnection
}

func newBenchConnManager(players []types.ObjID) *benchConnManager {
	m := &benchConnManager{players: players, conns: make(map[types.ObjID]*benchConnection, len(players))}
	now := time.Now()
	for index, p := range players {
		c := &benchConnection{id: int64(index + 1), connectedAt: now}
		c.touch()
		m.conns[p] = c
	}
	return m
}

func (m *benchConnManager) GetConnection(p types.ObjID) builtins.Connection {
	if c, ok := m.conns[p]; ok {
		return c
	}
	return nil
}
func (m *benchConnManager) ConnectedPlayers(bool) []types.ObjID { return m.players }
func (m *benchConnManager) BootPlayer(types.ObjID) error        { return fmt.Errorf("bench: no boot") }
func (m *benchConnManager) RecyclePlayer(types.ObjID) error     { return nil }
func (m *benchConnManager) SwitchPlayerWithOptions(oldPlayer, newPlayer types.ObjID, silent bool) error {
	return nil
}
func (m *benchConnManager) GetListenPort() int { return 7777 }

// ListenerInfos reports #0 listening on $network.port (7777) so mongoose's
// $prod() — "#0 in slice(listeners($network.port), \"object\")" — sees the
// prod deployment shape and #0:server_started activates $sql_utils (which
// opens the SQLite handles `say` depends on).
func (m *benchConnManager) ListenerInfos() []listener.Info {
	return []listener.Info{{Object: 0, Port: 7777, PrintMessages: true}}
}

// AddListener accepts silently: server_started's prod branch calls
// listen(#0, $network.alternate_port) OUTSIDE any try — an error here would
// kill the whole boot verb before services start.
func (m *benchConnManager) AddListener(spec listener.Spec) (listener.Descriptor, error) {
	return listener.Descriptor{Port: spec.Port}, nil
}
func (m *benchConnManager) RemoveListener(listener.Descriptor) error { return nil }
func (m *benchConnManager) OpenNetworkConnection(context.Context, builtins.OutboundConnection) (types.ObjID, error) {
	return types.ObjNothing, fmt.Errorf("bench: no outbound")
}
func (m *benchConnManager) ConnectionNameLookup(context.Context, types.ObjID, bool) (string, error) {
	return "bench-harness", nil
}

// --- command shapes ----------------------------------------------------------

type realShape struct {
	name   string
	line   string
	weight int
}

// Mix follows notes/moo-workload-characterization-2026-07-21.md: commands are
// dominated by wide reads (look/say/inventory/@who); "home" is the always-
// available real move() write path (teleport through the real verb tree).
var realShapes = defaultRealShapes()

// defaultRealShapes returns the command mix; BARN_MONGOOSE_ONLY=<name> narrows
// the mix to a single shape for differential diagnosis.
func defaultRealShapes() []realShape {
	all := []realShape{
		{"look", "look", 35},
		{"say", "say Hello there, this is a benchmark message!", 30},
		{"inventory", "i", 10},
		{"who", "@who", 10},
		{"home", "home", 15},
	}
	if only := os.Getenv("BARN_MONGOOSE_ONLY"); only != "" {
		for _, sh := range all {
			if sh.name == only {
				return []realShape{sh}
			}
		}
	}
	return all
}

// --- per-command execution (mirrors input_processor.processCommand) ----------

// A command is handled at its first suspension but is measured through its
// terminal result. Retain the task before it runs, including across cleanup.
type realCommandCompletion struct {
	runtime *Runtime
	task    *Task
	result  chan types.Result
}

// Reuse the structured traceback identities without rendering source, arguments
// or runtime-variable payloads. The exception snapshot survives stack unwinding.
func realCommandFrames(stack []types.ActivationFrame) string {
	frames := tbFrames(stack)
	for i := range frames {
		frames[i].Source = ""
	}
	encoded, _ := json.Marshal(frames) // tbFrame contains only strings, integers and bools.
	return string(encoded)
}

// The TCP and in-process benchmarks repair the same disposable homes.
// One task asks every player's home, so it pauses between players when ticks run low.
//
//go:embed testdata/mongoose_home_repair.moo
var mongooseHomeRepair string

func mongooseHomeRepairReadFailure(result types.Result) string {
	if result.Error == types.E_INVIND && result.Val.Type() == types.TYPE_LIST && result.Val.Len() == 4 {
		payload := result.Val.Get(3)
		if payload.Type() == types.TYPE_LIST && payload.Len() == 4 && payload.Get(1).Equal(types.NewStr("home read")) {
			return payload.String()
		}
	}
	return "unavailable"
}

func (c *realCommandCompletion) capture(s *Runtime, id int64) {
	c.runtime = s
	c.task = s.GetTask(id)
	c.result = make(chan types.Result, 1)
	c.task.Done = make(chan struct{})
	c.task.SetOnComplete(func(result types.Result) { c.result <- result })
}

// blockers names every task whose pending slice holds this task back as its
// readier, following the chain so a blocker that is itself held is visible.
func (c *realCommandCompletion) blockers(now time.Time) string {
	if c.runtime == nil {
		return ""
	}
	catalog := c.runtime.taskManager.Snapshot()
	var out []string
	seen := map[int64]bool{c.task.ID: true}
	held := []*Task{c.task}
	for len(held) != 0 {
		target := held[0]
		held = held[1:]
		for _, other := range catalog {
			if other == nil || other.PendingReadier(now) != &target.State {
				continue
			}
			c.runtime.mu.Lock()
			lease := c.runtime.lifecycle.ExecutingTasks[other.ID]
			c.runtime.mu.Unlock()
			stack := other.GetCallStack()
			top := ""
			if len(stack) != 0 {
				top = fmt.Sprintf("%s:%d", stack[len(stack)-1].Verb, stack[len(stack)-1].LineNumber)
			}
			out = append(out, fmt.Sprintf("{task=%d holds=%d state=%s ready=%v lease=%d saved=%v verb=%s top=%s}", other.ID, target.ID, other.GetState(), !other.ReadyDeadline(now).IsZero(), lease, other.VM() != nil, other.VerbName, top))
			if !seen[other.ID] {
				seen[other.ID] = true
				held = append(held, other)
			}
		}
	}
	return strings.Join(out, " ")
}

// timeline renders the command task's slice timeline on following lines, or
// says why there is none (it is recorded only with BARN_MONGOOSE_STALE_READS).
func (c *realCommandCompletion) timeline() string {
	tl, ok := c.task.Timeline()
	if !ok {
		return "\n    timeline: not recorded (set BARN_MONGOOSE_STALE_READS=1)"
	}
	return "\n    timeline: " + strings.ReplaceAll(FormatTaskTimeline(tl), "\n", "\n    ")
}

func (c *realCommandCompletion) wait(ctx context.Context) (bool, string) {
	if c.task == nil {
		return false, "missing-command-task"
	}
	// Both synchronous execution and the scheduler close Done after flushing.
	select {
	case <-c.task.Done:
	case <-ctx.Done():
		state := c.task.GetState()
		ready := c.task.ReadyDeadline(time.Now())
		lease := 0
		if c.runtime != nil {
			c.runtime.mu.Lock()
			lease = c.runtime.lifecycle.ExecutingTasks[c.task.ID]
			c.runtime.mu.Unlock()
		}
		reading, stack := c.task.ReadingPlayerValue(), c.task.GetCallStack()
		frames := realCommandFrames(stack)
		blockers := c.blockers(time.Now())
		readiness, _ := json.Marshal(c.task.ReadinessSnapshot())
		var admissionStatus string
		if c.runtime != nil {
			status, _ := json.Marshal(c.runtime.AdmissionStats())
			admissionStatus = string(status)
		}
		saved := c.task.VM() != nil
		// The task whose fork or resume() readied this one; while that readier's
		// execution is active this task stays queued (task.State.AwaitingReadier).
		readierStatus := "none"
		if readier := c.task.Readier(); readier != nil {
			snapshot := readier.ReadinessSnapshot()
			readierLease := 0
			if c.runtime != nil {
				c.runtime.mu.Lock()
				readierLease = c.runtime.lifecycle.ExecutingTasks[readier.ID]
				c.runtime.mu.Unlock()
			}
			readierStatus = fmt.Sprintf("{task=%d state=%s execution_active=%v lease=%d}", readier.ID, snapshot.State, snapshot.ExecutionActive, readierLease)
		}
		// Where the time went, while the task is still there to ask.
		timeline := c.timeline()
		c.task.Kill()
		detail := fmt.Sprintf("task=%d state=%s reading=%d ready=%v lease=%d saved=%v stack=%s readier=%s blocked-by=%s readiness=%s admission=%s", c.task.ID, state, reading, ready, lease, saved, frames, readierStatus, blockers, readiness, admissionStatus)
		select {
		case <-c.task.Done:
			return false, "timeout:" + ctx.Err().Error() + "\n    " + detail + timeline
		default:
			return false, "unsettled:" + ctx.Err().Error() + " " + detail + timeline
		}
	}
	select {
	case result := <-c.result:
		if result.Flow == types.FlowException {
			traceback := strings.Join(taskpkg.FormatTraceback(result.CallStack, result.ErrorMessage()), "\n    ")
			return false, fmt.Sprintf("uncaught:%s task=%d stack=%s\n    %s%s", result.Error.String(), c.task.ID, realCommandFrames(result.CallStack), traceback, c.timeline())
		}
		// Synchronous dispatch can return after the deadline, with both
		// channels already closed. A late flush must never count as goodput.
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			return false, fmt.Sprintf("timeout:%s task=%d%s", context.DeadlineExceeded, c.task.ID, c.timeline())
		}
		return true, ""
	default:
		return false, "killed-before-completion " + c.killDetail()
	}
}

// killDetail says what stopped a task that settled without a result: its final
// state and its published task row, whose By names the task whose kill_task()
// committed the kill (builtins/tasks.go). With no killed row, the stop came
// from a cancelled task context instead.
func (c *realCommandCompletion) killDetail() string {
	detail := fmt.Sprintf("task=%d state=%s", c.task.ID, c.task.GetState())
	if c.runtime == nil {
		return detail + " row=unknown" + c.timeline()
	}
	row, ok := c.runtime.store.TaskRow(c.task.ID)
	if !ok {
		return detail + " row=none" + c.timeline()
	}
	detail += fmt.Sprintf(" row={status=%d by=%d owner=#%d}", row.Status, row.By, row.Owner)
	if killer := c.runtime.GetTask(row.By); killer != nil {
		detail += fmt.Sprintf(" killer={task=%d this=#%d verb=%s state=%s}", killer.ID, killer.This, killer.VerbName, killer.GetState())
	}
	return detail + c.timeline()
}

// startRealMOOProfile uses the same collector as /debug/pprof/moo. Collect only
// measured command windows (including their terminal drain), excluding setup.
func startRealMOOProfile(t *testing.T, prefix string, players int) func() {
	t.Helper()
	if prefix == "" {
		return func() {}
	}
	path := fmt.Sprintf("%s-players%d.pprof", prefix, players)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	session, err := mooprof.Start()
	if err != nil {
		file.Close()
		t.Fatal(err)
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			prof := session.Stop()
			defer file.Close()
			if err := prof.Write(file); err != nil {
				t.Errorf("write MOO profile: %v", err)
			}
			t.Logf("MOO measurement profile: %s", path)
		})
	}
	t.Cleanup(stop)
	return stop
}

// copyBenchFile copies src over dst, creating dst's directory. When dst is
// already the same file as src it returns copied=false without opening dst
// for writing: os.Create would truncate src before the copy reads it.
func copyBenchFile(src, dst string) (copied bool, err error) {
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	srcInfo, err := in.Stat()
	if err != nil {
		return false, err
	}
	if dstInfo, err := os.Stat(dst); err == nil && os.SameFile(srcInfo, dstInfo) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	out, err := os.Create(dst)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return false, err
	}
	return true, out.Close()
}

func runRealCommandLine(worker *CommandWorker, player types.ObjID, line string, timeout time.Duration) (ok bool, failure string) {
	s := worker.runtime
	st := s.store
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	var completion realCommandCompletion
	onStart := func(id int64) { completion.capture(s, id) }
	loc, ec := st.DirectTxn().Location(player)
	if ec != types.E_NONE {
		return false, "location:" + ec.String()
	}
	cmd := command.ParsePlayerCommand(st, player, loc, line)
	if cmd == nil || cmd.Verb == "" {
		return false, "parse"
	}
	words := cmd.Words
	if len(words) == 0 {
		words = append([]string{cmd.Verb}, cmd.Args...)
	}
	args := make([]types.Value, len(words))
	for i, w := range words {
		args[i] = types.NewStr(w)
	}
	// Mirror server/input_login.go callDoCommand (Toast do_command_task): the
	// hook is a real task; a truthy return, an uncaught error, or a suspend
	// (Mongoose's `home` reaches suspend(0) inside a room enterfunc) all mean
	// the hook handled the command and the native parser must not rerun it.
	res, err := worker.RunDoCommand(0, args, player, line, onStart)
	if err != nil && !errors.Is(err, ErrServerVerbNotFound) {
		return false, "do_command:" + err.Error()
	}
	if err == nil && (res.Flow == types.FlowSuspend || res.Flow == types.FlowException || res.Val.Truthy()) {
		return completion.wait(ctx)
	}
	match := command.FindVerb(st, player, loc, cmd)
	if match == nil {
		// Mirror production (input_processor.go:654): no match falls through to
		// the huh verb. Several mongoose player classes (e.g. parent #410) have
		// no `home` verb — that is legitimate dispatch, not a failure.
		if huh := command.FindHuhVerb(st, player, loc, false); huh != nil {
			if err := worker.ExecuteVerbTaskSyncWithStart(player, huh, cmd, "", onStart); err != nil {
				return false, "huh-exec:" + err.Error()
			}
			return completion.wait(ctx)
		}
		return false, "no-verb-match"
	}
	if err := worker.ExecuteVerbTaskSyncWithStart(player, match, cmd, "", onStart); err != nil {
		return false, "exec:" + err.Error()
	}
	return completion.wait(ctx)
}

// --- the benchmark -----------------------------------------------------------

// syntheticResidents installs a distinct, self-owned player and an empty room
// per session. Use the loaded classes directly, without copying any account
// data. Publish each pair together before exposing the roster to commands.
func syntheticResidents(t *testing.T, store *dbstore.Store, count int) []types.ObjID {
	t.Helper()
	const playerClass, roomClass = 410, 2700
	dt := store.DirectTxn()
	for _, class := range []types.ObjID{playerClass, roomClass} {
		if !dt.Valid(class) {
			t.Fatalf("synthetic population: missing class #%d", class)
		}
	}
	players := make([]types.ObjID, count)
	for i, attempt := 0, 1; i < count; {
		tx := store.BeginSnapshot(0)
		check := func(op string, ec types.ErrorCode) {
			if ec != types.E_NONE {
				tx.Release()
				t.Fatalf("synthetic resident %d: %s: %s", i+1, op, ec)
			}
		}
		player, ec := tx.CreateObject([]types.ObjID{playerClass}, types.ObjNothing)
		check("create player", ec)
		room, ec := tx.CreateObject([]types.ObjID{roomClass}, player)
		check("create room", ec)
		check("name player", tx.SetObjectName(player, fmt.Sprintf("BenchPlayer%d", i+1)))
		check("name room", tx.SetObjectName(room, fmt.Sprintf("BenchRoom%d", i+1)))
		check("set player flag", tx.SetObjectFlag(player, dbstore.FlagUser, true))
		check("set home", tx.SetPropertyValue(player, "home", types.NewObj(room)))
		check("place player", tx.MoveObject(player, room, 0))
		// Restored tasks already run during setup. If another writer won
		// validation, rebuild the unpublished pair on a fresh snapshot.
		ec = tx.Commit()
		if ec != types.E_NONE && tx.ValidationFailed() && attempt < maxConflictRetryAttempts {
			tx.Release()
			t.Logf("synthetic resident %d: validation conflict on attempt %d (%s)", i+1, attempt, ec)
			attempt++
			continue
		}
		check("commit", ec)
		tx.Release()
		players[i] = player
		i++
		attempt = 1
	}
	return players
}

func syntheticResidentStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	playerClass := dbstore.NewObjectBuilder(410)
	playerClass.SetProperty("home", dbstore.NewProperty(types.NewObj(types.ObjNothing), 410, 0, false, true))
	for _, obj := range []*dbstore.ObjectBuilder{playerClass, dbstore.NewObjectBuilder(2700)} {
		if err := store.Add(obj.Build()); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func TestSyntheticResidentsDuringAllocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := syntheticResidentStore(t)
		id := store.NextID()
		grant, err := store.AcquireExclusive(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer grant.Release()
			// Occupy the proposed player ID after the pair is staged,
			// while its commit waits for our grant.
			synctest.Wait()
			if err := store.Add(dbstore.NewObjectBuilder(id).Build()); err != nil {
				t.Error(err)
			}
		}()
		players := syntheticResidents(t, store, 1)
		if len(players) != 1 || players[0] == id || !slices.Equal(store.Players(), players) {
			t.Fatalf("resident %v collided with #%d or leaked a player", players, id)
		}
	})
}

func TestSyntheticResidents(t *testing.T) {
	store := syntheticResidentStore(t)
	players := syntheticResidents(t, store, 3)
	if len(players) != 3 || !slices.Equal(store.Players(), players) {
		t.Fatalf("synthetic roster %v, registered %v", players, store.Players())
	}
	dt := store.DirectTxn()
	for _, p := range players {
		parent, ec := dt.Parents(p)
		if ec != types.E_NONE || !slices.Equal(parent, []types.ObjID{410}) {
			t.Fatalf("#%d parents %v, %s", p, parent, ec)
		}
		if owner, ec := dt.ObjectOwner(p); ec != types.E_NONE || owner != p || dt.IsWizard(p) {
			t.Fatalf("#%d should be a self-owned, ordinary player", p)
		}
		room, ec := dt.Location(p)
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
		if home, ec := dt.PropertyValue(p, "home"); ec != types.E_NONE || !home.Equal(types.NewObj(room)) {
			t.Fatalf("#%d location #%d, home %v, %s", p, room, home, ec)
		}
		if parent, ec := dt.Parents(room); ec != types.E_NONE || !slices.Equal(parent, []types.ObjID{2700}) {
			t.Fatalf("room #%d parents %v, %s", room, parent, ec)
		}
		if contents, ec := dt.Contents(room); ec != types.E_NONE || !slices.Equal(contents, []types.ObjID{p}) {
			t.Fatalf("room #%d contents %v, want only #%d, %s", room, contents, p, ec)
		}
	}
}

// Interleave players on one time line, without accumulating rounding error.
func playerArrival(start time.Time, ordinal, rate int64) time.Time {
	return start.Add(time.Duration(ordinal/rate)*time.Second + time.Duration(ordinal%rate)*time.Second/time.Duration(rate))
}

func TestPlayerArrival(t *testing.T) {
	start := time.Unix(0, 0)
	for i, want := range []int64{0, 333333333, 666666666, 1000000000} {
		if got := playerArrival(start, int64(i), 3).UnixNano(); got != want {
			t.Fatalf("arrival %d: got %d want %d", i, got, want)
		}
	}
}

// Count background service alongside command completions. A task may have
// many slices. Only its initial fork dispatch has the original due time,
// and completion in this window can include work started during warmup.
type forkService struct {
	work   map[principalVerb]*verbWork // background slices in the window
	mu     sync.Mutex
	active bool
	byVerb map[string]*forkSample
}

type forkSample struct {
	lag                        []time.Duration
	completed, killed, overdue int
	held                       int // first dispatches a command was waiting for
	ran, waiting               map[string]int
	oldest                     time.Duration
}

// A restored deadline can predate the benchmark by hours. Group restored
// jobs separately so that time offline never counts against fresh timers.
func (s *forkService) sample(t *Task) *forkSample {
	if !t.IsForked || s.byVerb[t.VerbName] == nil {
		return nil
	}
	if t.ForkInfo == nil || t.ForkInfo.Body == nil {
		return s.byVerb["restored/"+t.VerbName]
	}
	return s.byVerb[t.VerbName]
}

func (s *forkService) observe(rt *Runtime) {
	s.byVerb = make(map[string]*forkSample)
	for _, name := range []string{"set_wakeup", ":_head", "_after"} {
		s.byVerb[name] = &forkSample{}
		s.byVerb["restored/"+name] = &forkSample{}
	}
	s.work = make(map[principalVerb]*verbWork)
	inner := rt.scheduler.runAdmitted
	run := func(t *Task, cpu *taskpkg.CPUWorker, scope *admission.Scope, wait time.Duration) error {
		key, start := workOf(t), time.Now()
		err := inner(t, cpu, scope, wait)
		elapsed := time.Since(start)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.active {
			w := s.workFor(key)
			w.slices++
			w.wall += elapsed
			w.longest = max(w.longest, elapsed)
			if state := t.GetState(); state == taskpkg.TaskCompleted || state == taskpkg.TaskKilled {
				w.finished++
			}
		}
		return err
	}
	rt.scheduler.runAdmitted = func(t *Task, cpu *taskpkg.CPUWorker, scope *admission.Scope, wait time.Duration) error {
		sample := s.sample(t)
		if sample == nil {
			return run(t, cpu, scope, wait)
		}
		if t.ForkNotStarted() {
			due, _, _ := t.SchedulingSnapshot()
			lag := max(0, time.Since(due))
			s.mu.Lock()
			if s.active {
				if holdsCommand(t) {
					sample.held++
				}
				sample.note(&sample.ran, fmt.Sprintf("%+v player=#%d", backgroundAdmissionKey(t), t.Owner))
				sample.lag = append(sample.lag, lag)
			}
			s.mu.Unlock()
		}
		err := run(t, cpu, scope, wait)
		state := t.GetState()
		s.mu.Lock()
		if s.active {
			switch state {
			case taskpkg.TaskCompleted:
				sample.completed++
			case taskpkg.TaskKilled:
				sample.killed++
			}
		}
		s.mu.Unlock()
		return err
	}
}

// principalVerb groups service by admission principal. A fork may use a
// player's share while counting against a different programmer's queue.
type principalVerb struct {
	principal int64
	verb      string
}

type verbWork struct {
	slices, finished, waiting int
	wall, longest, oldest     time.Duration // wall includes time paused for other work
}

func workOf(t *Task) principalVerb {
	return principalVerb{backgroundAdmissionKey(t).Principal, t.VerbName}
}

func (s *forkService) workFor(key principalVerb) *verbWork {
	if s.work[key] == nil {
		s.work[key] = &verbWork{}
	}
	return s.work[key]
}

// reportPrincipals logs the principals with the most waiting and the verbs
// that fill their slots. The caller holds no lock and has ended the window.
func (s *forkService) reportPrincipals(t *testing.T, rt *Runtime, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range rt.taskManager.Unfinished() {
		if due, _, _ := f.SchedulingSnapshot(); f.IsForked && f.ForkNotStarted() && !due.After(now) {
			w := s.workFor(workOf(f))
			w.waiting++
			w.oldest = max(w.oldest, now.Sub(due))
		}
	}
	totals := make(map[int64]*verbWork)
	verbs := make(map[int64][]principalVerb)
	for key, w := range s.work {
		sum := totals[key.principal]
		if sum == nil {
			sum = &verbWork{}
			totals[key.principal] = sum
		}
		sum.slices += w.slices
		sum.finished += w.finished
		sum.waiting += w.waiting
		sum.wall += w.wall
		verbs[key.principal] = append(verbs[key.principal], key)
	}
	principals := slices.Collect(maps.Keys(totals))
	slices.SortFunc(principals, func(a, b int64) int {
		return cmp.Or(totals[b].waiting-totals[a].waiting, cmp.Compare(totals[b].wall, totals[a].wall))
	})
	for _, principal := range principals[:min(len(principals), 6)] {
		sum := totals[principal]
		t.Logf("principal #%d slices=%d finished=%d waiting=%d wall=%s", principal, sum.slices, sum.finished, sum.waiting, sum.wall.Round(time.Millisecond))
		keys := verbs[principal]
		slices.SortFunc(keys, func(a, b principalVerb) int {
			return cmp.Or(s.work[b].waiting-s.work[a].waiting, cmp.Compare(s.work[b].wall, s.work[a].wall))
		})
		for _, key := range keys[:min(len(keys), 7)] {
			w := s.work[key]
			t.Logf("principal #%d   %-24s slices=%d finished=%d waiting=%d oldest=%s wall=%s longest=%s", principal, key.verb, w.slices, w.finished, w.waiting,
				latStr(w.oldest), w.wall.Round(time.Millisecond), latStr(w.longest))
		}
	}
}

func (s *forkSample) note(counts *map[string]int, what string) {
	if *counts == nil {
		*counts = make(map[string]int)
	}
	(*counts)[what]++
}

func (s *forkService) begin() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sample := range s.byVerb {
		*sample = forkSample{}
	}
	clear(s.work)
	s.active = true
}

func (s *forkService) end(t *testing.T, rt *Runtime) {
	s.mu.Lock()
	s.active = false
	s.mu.Unlock()
	now := time.Now()
	s.reportPrincipals(t, rt, now)
	for _, f := range rt.taskManager.Unfinished() {
		if sample := s.sample(f); sample != nil && f.ForkNotStarted() {
			due, _, _ := f.SchedulingSnapshot()
			if !due.After(now) {
				sample.overdue++
				rt.scheduler.mu.Lock()
				lane := rt.scheduler.laneOf(f)
				why := fmt.Sprintf("%+v player=#%d state=%v held=%t lane=%T laneheld=%t backlog=%t orderheld=%t awaiting_readier=%t",
					backgroundAdmissionKey(f), f.Owner, f.GetState(), f.Held(), lane,
					lane != nil && rt.scheduler.lanesInFlight[lane], f.backlogMark.lane != nil, rt.scheduler.orderHeldLocked(f), f.AwaitingReadier())
				if owner, ok := f.BackgroundQueueOwner(); ok {
					why += fmt.Sprintf(" queue_owner=#%d", owner)
				}
				rt.scheduler.mu.Unlock()
				sample.note(&sample.waiting, why)
				sample.oldest = max(sample.oldest, now.Sub(due))
			}
		}
	}
	for verb, sample := range s.byVerb {
		slices.Sort(sample.lag)
		p99 := "n/a"
		if n := len(sample.lag); n > 0 {
			p99 = latStr(sample.lag[(99*n-1)/100])
		}
		t.Logf("fork service %s first_dispatch=%d held_command=%d p99_late=%s completed=%d killed=%d overdue=%d oldest=%s",
			verb, len(sample.lag), sample.held, p99, sample.completed, sample.killed, sample.overdue, latStr(sample.oldest))
		for _, part := range []struct {
			name   string
			counts map[string]int
		}{{"ran", sample.ran}, {"waiting", sample.waiting}} {
			kinds := slices.Sorted(maps.Keys(part.counts))
			slices.SortStableFunc(kinds, func(a, b string) int { return part.counts[b] - part.counts[a] })
			for _, kind := range kinds[:min(len(kinds), 12)] {
				t.Logf("fork %s %s %d: %s", part.name, verb, part.counts[kind], kind)
			}
		}
	}
}

// mongoosePhysicsBacklog counts the physics events the engines have yet to fire.
// One wakeup fires every event due by then, so the number of wakeups says
// nothing about how far behind physics is. Worlds saved since late December
// 2026 keep each engine's events in the parts of its queue; older ones keep
// them in slot properties.
const mongoosePhysicsBacklog = `n = 0; late = 0; worst = 0.0; sum = 0.0; now = ftime();
for e in (($physics.schedulers)[2])
waiting = {}; firing = {};
queue = ` + "`e.queue ! E_PROPNF => 0'" + `;
if (queue && queue[1] == e)
for part in (queue[2])
waiting = {@waiting, part.entries}; firing = {@firing, part.firing};
endfor
endif
for slot in (` + "`e.pending_slots ! E_PROPNF => {}'" + `)
waiting = {@waiting, e.(slot)};
endfor
firing = {@firing, ` + "`e.firing ! E_PROPNF => 0'" + `};
for ledger in (waiting)
for row in (mapvalues(ledger))
for entry in (mapvalues(row))
n = n + 1;
by = now - tofloat(entry[1]);
if (by > 0.0)
late = late + 1; worst = max(worst, by); sum = sum + by;
endif
endfor
endfor
endfor
for ledger in (firing)
for row in (mapvalues((typeof(ledger) == MAP) ? ledger | ([])))
n = n + length(row); late = late + length(row);
endfor
endfor
endfor
return {n, late, worst, sum / tofloat(max(late, 1))};`

func TestMongooseRealWorkload(t *testing.T) {
	if os.Getenv("BARN_MONGOOSE_BENCH") == "" {
		t.Skip("set BARN_MONGOOSE_BENCH=1 to run the real-database mongoose workload")
	}
	if runtime.GOOS == "windows" && (runtime.Version() == "go1.27.0" || runtime.Version() == "go1.27.1") && runtime.SetMutexProfileFraction(-1) > 0 {
		t.Fatal("Windows mutex profiling can deadlock GC on this Go toolchain (golang/go#80982); use Go 1.27.2 or newer, or capture a block profile and execution trace")
	}
	if dir := os.Getenv("BARN_MONGOOSE_LOG_DIR"); dir != "" {
		priorLogger, priorLevel := slog.Default(), logging.Level.Level()
		// Keep detailed diagnostics in JSON without flooding the cohort report.
		closeLog, err := logging.Setup(logging.Options{LevelStr: "debug", Dir: dir, Stderr: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			closeLog()
			slog.SetDefault(priorLogger)
			logging.Level.Set(priorLevel)
		})
	}
	if os.Getenv("BARN_MONGOOSE_FLIGHT_RECORDER") == "1" {
		recorder, err := flightrecorder.Start(flightrecorder.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(recorder.Stop)
		t.Log("Go flight recorder enabled")
	}
	dbPath := os.Getenv("BARN_MONGOOSE_DB")
	if dbPath == "" {
		dbPath = "../mongoose.db.new"
	}
	var rate int64
	if v := os.Getenv("BARN_MONGOOSE_RATE"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 || n > int64(time.Second) {
			t.Fatalf("invalid BARN_MONGOOSE_RATE=%q", v)
		}
		rate = n
	}
	warmup := envDuration("BARN_MONGOOSE_WARMUP", 2*time.Second)
	measure := envDuration("BARN_MONGOOSE_MEASURE", 8*time.Second)
	completionTimeout := envDuration("BARN_MONGOOSE_COMPLETION_TIMEOUT", 10*time.Second)
	levels := envIntList("BARN_MONGOOSE_PLAYERS", []int{1, 4, 16})
	memStats := os.Getenv("BARN_MONGOOSE_MEMSTATS") != ""
	applyBenchGCSettings(t)

	loadStart := time.Now()
	database, err := dbformat.LoadDatabase(dbPath)
	if err != nil {
		t.Fatalf("LoadDatabase(%s): %v", dbPath, err)
	}
	// Mirror server boot (server.LoadDatabase): the runtime's registry compiles
	// the snapshot's calls to builtins it lacks as call_function calls.
	registry, err := builtins.NewRegistryFromDescriptors(config.DefaultCapabilities(), vm.Descriptors())
	if err != nil {
		t.Fatalf("builtin registry: %v", err)
	}
	database.LowerUnknownBuiltinCalls(registry.Compiler())
	store, _ := database.NewStoreFromDatabase()
	staleReads := os.Getenv("BARN_MONGOOSE_STALE_READS") != ""
	store.SetConflictCensusTracking(staleReads)
	t.Logf("loaded %s in %s", dbPath, time.Since(loadStart))
	if memStats {
		debug.FreeOSMemory()
	}

	// Pick real player objects with a valid location.
	var candidates []types.ObjID
	for _, pid := range store.Players() {
		if loc, ec := store.DirectTxn().Location(pid); ec == types.E_NONE && loc > 0 {
			candidates = append(candidates, pid)
		}
	}
	sort.Slice(candidates, func(a, b int) bool { return candidates[a] < candidates[b] })
	t.Logf("players with valid location: %d", len(candidates))
	maxLevel := 0
	for _, l := range levels {
		if l > maxLevel {
			maxLevel = l
		}
	}
	synthetic := os.Getenv("BARN_MONGOOSE_SYNTHETIC") == "1"
	if !synthetic && len(candidates) < maxLevel {
		t.Fatalf("only %d candidate players, need %d", len(candidates), maxLevel)
	}

	if cp := os.Getenv("BARN_MONGOOSE_CPUPROFILE"); cp != "" {
		f, err := os.Create(cp)
		if err != nil {
			t.Fatalf("create cpuprofile: %v", err)
		}
		defer f.Close()
		// Loading is excluded; runtime startup, warm-up, drain and idle are included.
		// The moo.task and moo.verb labels separate background and command work.
		if err := pprof.StartCPUProfile(f); err != nil {
			t.Fatalf("start cpuprofile: %v", err)
		}
		defer pprof.StopCPUProfile()
	}

	// Run with the options Mongoose runs with. Without them its code meets
	// errors it never sees in production: strict arithmetic raises E_TYPE, and
	// a one-argument valid() raises E_ARGS in every incarnation check.
	opts, err := config.LoadFile("../profiles/barn/mongoose-outbound-off.conf")
	if err != nil {
		t.Fatalf("mongoose profile: %v", err)
	}
	if os.Getenv("BARN_MONGOOSE_PROMOTE") == "0" {
		opts.PromoteNumbers = false
	}
	if v := os.Getenv("BARN_MONGOOSE_PRINCIPAL_LIMIT"); v != "" {
		limit, err := strconv.Atoi(v)
		if err != nil || limit < 1 {
			t.Fatalf("BARN_MONGOOSE_PRINCIPAL_LIMIT=%q must be a positive integer", v)
		}
		opts.AdmissionPrincipalLimit = limit
	}
	s := newRuntimeWithRegistry(store, opts, runtime.GOMAXPROCS(0), registry)
	var service forkService
	service.observe(s)
	// Setup failures must stop the same runtime as a completed run.
	defer s.Stop()
	if dir := os.Getenv("BARN_MONGOOSE_COMMIT_LOG"); dir != "" {
		defer startBenchCommitLog(t, store, dir)()
	}
	// Prepare the host, file sandbox and boot caches before restored tasks can
	// execute, matching Server.LoadDatabase before InputProcessor.Start.
	if err := os.Chdir(".."); err != nil {
		t.Fatalf("chdir to repo root: %v", err)
	}
	configureTestHost(s.Session(), func(host *builtins.Host) { host.ConnManager = newBenchConnManager(nil) })
	// #3843:_home lists files/users, and without the folder every database kept
	// under a user's folder raises E_FILE. The traceback output of those errors
	// then dominates the conflicts on player properties.
	if err := os.MkdirAll("files/users", 0o755); err != nil {
		t.Fatalf("create files/users: %v", err)
	}
	if catalog := os.Getenv("BARN_MONGOOSE_SOUND_DB"); catalog != "" {
		copied, err := copyBenchFile(catalog, "files/sqlite/sound.sqlite")
		if err != nil {
			t.Fatalf("install sound catalog: %v", err)
		}
		if copied {
			t.Logf("sound catalog: %s", catalog)
		} else {
			t.Logf("sound catalog: %s (already in place at files/sqlite/sound.sqlite; not copied)", catalog)
		}
	} else {
		// Not "say will raise": the snapshot repair below can still open a
		// sound db, and its log line reports whether one is open.
		t.Logf("sound catalog: none copied (BARN_MONGOOSE_SOUND_DB unset); see the snapshot repair line for the sound db state")
	}
	s.Session().LoadServerOptionsFromStore(store)
	s.Session().LoadProtectedBuiltinsFromStore(store)
	if dir := os.Getenv("BARN_MONGOOSE_REPLAY_CAPTURE_DIR"); dir != "" {
		if err := s.EnableReplayCapture(dir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { t.Logf("replay capture outcomes: %s", replayOutcomes.String()) })
	}
	s.LoadQueuedTasks(database.QueuedTasks)
	if err := s.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		t.Fatalf("restore checkpoint continuations before dispatch: %v", err)
	}
	queuedRestored, suspendedRestored := 0, 0
	for _, saved := range database.QueuedTasks {
		if saved != nil && s.GetTask(saved.ID) != nil {
			queuedRestored++
		}
	}
	for _, saved := range database.SuspendedTasks {
		if saved != nil && s.GetTask(saved.Snapshot.ID) != nil {
			suspendedRestored++
		}
	}
	t.Logf("checkpoint tasks: queued restored=%d/%d suspended restored=%d/%d (see native restore warnings for omissions)", queuedRestored, len(database.QueuedTasks), suspendedRestored, len(database.SuspendedTasks))
	// Mirror server/input_processor.go processRuntimeTick: the input processor
	// drives the runtime's ready-task loop on a ticker. Nothing else runs a
	// forked, suspended, or resumed task, so without this loop the fork(0)
	// service starts in #0:server_started sit queued forever, no sqlite handle
	// ever opens, and every background output chain Mongoose forks per command
	// is silently dropped from the measured work.
	schedCtx, stopSched := context.WithCancel(context.Background())
	schedDone := make(chan struct{})
	go func() {
		defer close(schedDone)
		// Use bounded ready batches and wake hints, as the production dispatcher
		// does, so one pass does not drain every ready startup task.
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		for {
			if schedCtx.Err() != nil {
				return
			}
			if s.DispatchReady() != 0 {
				s.CleanupFinishedTasks()
				continue
			}
			changed := s.ScheduleChanged()
			var due <-chan time.Time
			if at := s.NextTaskWake(); !at.IsZero() {
				timer.Reset(max(0, time.Until(at)))
				due = timer.C
			} else {
				timer.Stop()
			}
			select {
			case <-schedCtx.Done():
				return
			case <-changed:
			case <-due:
			}
		}
	}()
	defer func() {
		stopSched()
		<-schedDone
	}()

	// DispatchReady above is already driving the queue. Runtime.Eval also
	// drives it synchronously, joining every ready background task after a
	// suspension. In a busy world that makes setup wait minutes for unrelated
	// work even after the placement has finished. Use the connection path.
	// The result is false when a kill_task() ended the eval.
	trySetupEval := func(source string) (EvalOutcome, bool) {
		done := make(chan EvalOutcome, 1)
		running := s.StartEval(2, strings.Split(source, "\n"), func(out EvalOutcome) { done <- out }, nil)
		if running == nil {
			return <-done, true
		}
		select {
		case outcome := <-done:
			return outcome, true
		case <-running.KillContext().Done():
			return EvalOutcome{}, false
		case <-t.Context().Done():
			t.Fatal("setup eval canceled")
		}
		return EvalOutcome{}, false
	}
	setupEval := func(source string) EvalOutcome {
		outcome, finished := trySetupEval(source)
		if !finished {
			t.Fatal("setup eval killed")
		}
		return outcome
	}

	// Mirror server boot's #0:server_started (server.go callServerStarted) —
	// it activates services including $sql_utils, which opens the SQLite
	// handles ($sound_handler etc.). Without it, every `say` raises
	// "This database is not open" through #3882::execute, an error the
	// production server only sees in the restart window. The boot conn
	// manager must be installed FIRST: $prod() checks listeners().
	if memStats {
		t.Logf("memory MiB after load: %s", readMemSample(t, s))
	}
	if store.HasLocalVerb(0, "server_started") {
		if _, err := s.RunServerVerbTask(0, "server_started", nil, 0); err != nil {
			t.Logf("#0:server_started failed: %v", err)
		}
		// Services start via fork(0); give them a moment to open their dbs.
		time.Sleep(2 * time.Second)
	}
	// This snapshot carries two genuine database defects (see
	// experiments/2026-07-27-mongoose-contention-census.md §2026-07-28): `say`
	// raises "This database is not open" (#2585.sql is a waif orphaned from the
	// $sql_utils registry IN THE DUMP — waif indices 4035 vs 6277-6279), and
	// #410-cohort @who raises E_PROPNF (wizard #36 lacks .cloaked). Toast raises
	// both identically. Every one of those errors is a #0:handle_uncaught_error
	// read-modify-write of $wiz_utils.traceback_log on #24 — the single hottest
	// conflict object on this workload — so, unrepaired, the snapshot measures
	// a traceback storm no running deployment tolerates for long. Default: apply
	// the two one-line wizard repairs the census recommends, exactly as an
	// operator would after booting from this dump, and give the otherwise
	// empty files/sqlite/sound.sqlite the assets table `say` queries (the
	// deployment's file is not in this repo). BARN_MONGOOSE_REPAIR=0 measures
	// the dump as-is.
	if os.Getenv("BARN_MONGOOSE_REPAIR") != "0" {
		// $sql_utils:server_started opens its registered databases from forked
		// tasks, so poll until the registry's sound.sqlite waif is open, then
		// point the sound handler at it (re-registering, as the census puts it).
		repair := strings.Join([]string{
			"sql = #2585.sql;",
			"for x in ($sql_utils.databases)",
			"  if (x.name == sql.name && x:is_open())",
			"    #2585.sql = x;",
			"  endif",
			"endfor",
			"cloaked = `property_info(#36, \"cloaked\") ! E_PROPNF => add_property(#36, \"cloaked\", 0, {#36, \"r\"})';",
			"if (#2585.sql:is_open())",
			"  sqlite_execute(#2585.sql.handle, \"CREATE TABLE IF NOT EXISTS assets (asset_location TEXT, duration REAL);\", {});",
			"endif",
			"return {#2585.sql:is_open() != 0, length($sql_utils.databases), sqlite_handles(), $prod(), cloaked};",
		}, "\n")
		// The checkpoint gives some players a home that refuses them (#71 and
		// others at #62, whose inherited acceptable returns 0), so their `home`
		// raises E_NACC in move(); Toast rejects that owner-driven move too.
		// Repair every such player, once, to the designated player start. A
		// missing accept verb refuses, as in move(). A player object with no
		// home property (#10244, a nameless #5 child at #-1) has no home to refuse it.
		homeOutcome := setupEval(mongooseHomeRepair)
		homeOut := homeOutcome.CommandOutput()
		if !strings.HasPrefix(homeOut, "{1, {") {
			t.Fatalf("snapshot home repair failed: %s native=%q stack=%s home_read=%s", homeOut, homeOutcome.Result.ErrorMessage(), realCommandFrames(homeOutcome.Result.CallStack), mongooseHomeRepairReadFailure(homeOutcome.Result))
		}
		t.Logf("snapshot home repair (as #2) {count, players moved to $player_start}: %s", homeOut)
		var out string
		for attempt := 0; attempt < 60; attempt++ {
			out = setupEval(repair).CommandOutput()
			if strings.HasPrefix(out, "{1, {1,") {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if !strings.HasPrefix(out, "{1, {1,") {
			t.Fatalf("snapshot repair did not establish its prerequisites: %s", out)
		}
		t.Logf("snapshot repair (as #2) {sound db open, registry size, handles, prod, cloaked}: %s", out)
	}
	// BARN_MONGOOSE_MOO_PATCH applies a candidate MOO change to this loaded
	// snapshot, so one dump can be measured with and without it. The file is
	// evaluated once as #2 with ordinary builtins (set_verb_code etc.) and must
	// itself check its work and return a true value (1) on success; a compile
	// error, uncaught error, or false result fails the test with the raw output.
	if path := os.Getenv("BARN_MONGOOSE_MOO_PATCH"); path != "" {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("BARN_MONGOOSE_MOO_PATCH: %v", err)
		}
		t.Logf("MOO patch %s sha256=%x", path, sha256.Sum256(src))
		outcome := setupEval(string(src))
		out := outcome.CommandOutput()
		if outcome.Panic != nil || len(outcome.Diagnostics) > 0 ||
			outcome.Result.Flow == types.FlowException || !outcome.Result.Val.Truthy() {
			t.Fatalf("MOO patch %s failed: %s", path, out)
		}
		t.Logf("MOO patch (as #2) result: %s", out)
	}
	if synthetic {
		start := time.Now()
		candidates = syntheticResidents(t, store, maxLevel)
		t.Logf("synthetic population: %d #410 players in distinct #2700 rooms in %s", maxLevel, time.Since(start))
	}
	// Give each measured player an empty room of its own, as location and home.
	// The dump keeps 65 players in #15 and gives 188 the same home, so with every
	// player in a few rooms each say and look scaled with the crowd (say fans a
	// sound out to every listener) and `home` kept refilling one room.
	// The candidate rooms (childless descendants of $room holding no player) are listed
	// here from the store; the MOO side only moves, so move() decides who is
	// accepted, and most rooms refuse.
	// One string constant per list: a program holds at most 255 constants.
	objRefs := func(ids []types.ObjID) string {
		refs := make([]string, len(ids))
		for i, id := range ids {
			refs[i] = strconv.FormatInt(int64(id), 10)
		}
		return "{}; for n in (explode(\"" + strings.Join(refs, " ") + "\")) ids = {@ids, toobj(n)}; endfor"
	}
	isPlayer := make(map[types.ObjID]bool)
	for _, pid := range store.Players() {
		isPlayer[pid] = true
	}
	dt := store.DirectTxn()
	roomVal, ec := dt.PropertyValue(0, "room")
	if ec != types.E_NONE || roomVal.Type() != types.TYPE_OBJ {
		t.Fatalf("separate rooms: #0.room = %v, %v", roomVal, ec)
	}
	var rooms []types.ObjID
	// Slow movement callbacks during setup can take minutes per rejected
	// player. Keep the original placement benchmark as the default. The
	// resident cohort uses the same separate-room invariant and command mix,
	// without running a long movement workload before measurement.
	residents := synthetic || os.Getenv("BARN_MONGOOSE_RESIDENTS") == "1"
	private := make(map[types.ObjID]types.ObjID)
	queue := []types.ObjID{roomVal.Obj()}
	seen := map[types.ObjID]bool{roomVal.Obj(): true}
	for i := 0; i < len(queue); i++ {
		children, _ := dt.Children(queue[i])
		for _, c := range children {
			if !seen[c] {
				seen[c] = true
				queue = append(queue, c)
			}
		}
		// Only leaves: a room with children is a generic class, and writes to it
		// by the movement verbs conflict with every reader of its descendants.
		if i == 0 || isPlayer[queue[i]] || len(children) > 0 {
			continue
		}
		contents, _ := dt.Contents(queue[i])
		if residents {
			var alone types.ObjID
			count := 0
			for _, id := range contents {
				if isPlayer[id] {
					alone = id
					count++
				}
			}
			if count == 1 {
				private[alone] = queue[i]
			}
		} else if !slices.ContainsFunc(contents, func(id types.ObjID) bool { return isPlayer[id] }) {
			rooms = append(rooms, queue[i])
		}
	}
	// One eval per player tries the next window of rooms and returns the index
	// in the window of the room that took the player, or 0. Some players are
	// refused everywhere (each refusal costs ~200 ms of accept filters), so a
	// player a whole window refuses is skipped and the next candidate is
	// measured in its place. It suspends before each room to start the move on
	// bg_ticks: the move settles all that the player wears and carries, which
	// for #249 and #2032 can take more than fg_ticks.
	placeStart := time.Now()
	next := 0
	var placed, skipped []types.ObjID
	for _, pid := range candidates {
		if residents {
			if len(placed) == maxLevel {
				break
			}
			if room, ok := private[pid]; ok {
				// Some player-flagged objects are test fixtures. Their capture
				// verbs reject ordinary player output. Select the native player
				// delivery path before issuing any commands, never by results.
				out := setupEval(fmt.Sprintf(`p = #%d;
if (respond_to(p, "tell") != respond_to($player, "tell")) return -1; endif
if (p.location != #%d) return 0; endif
p.home = p.location;
return p.home == p.location;`, pid, room))
				if out.Result.Flow == types.FlowReturn && out.Result.Val.Type() == types.TYPE_INT && out.Result.Val.Int() == -1 {
					skipped = append(skipped, pid)
					continue
				}
				if out.Result.Flow == types.FlowException || !out.Result.Val.Truthy() {
					t.Fatalf("setting home for #%d in #%d: %s", pid, room, out.CommandOutput())
				}
				placed = append(placed, pid)
			}
			continue
		}
		if len(placed) == maxLevel || next >= len(rooms) {
			break
		}
		window := rooms[next:min(next+50, len(rooms))]
		source := strings.Join([]string{
			"ids = " + objRefs(window) + ";",
			"p = #" + strconv.FormatInt(int64(pid), 10) + ";",
			"for i in [1..length(ids)]",
			"  suspend(0);",
			"  `move(p, ids[i]) ! ANY';",
			"  if (p.location == ids[i])",
			"    p.home = ids[i];",
			"    return i;",
			"  endif",
			"endfor",
			"return 0;",
		}, "\n")
		outcome, finished := trySetupEval(source)
		for kills := 1; !finished && kills < 5; kills++ {
			t.Logf("separate rooms: placing #%d was killed, trying again", pid)
			outcome, finished = trySetupEval(source)
		}
		if !finished {
			t.Fatalf("separate rooms: placing #%d was killed five times", pid)
		}
		out := outcome.CommandOutput()
		var got int
		if _, err := fmt.Sscanf(out, "{1, %d}", &got); err != nil {
			t.Fatalf("separate rooms: placing #%d: %s native=%q stack=%s", pid, out, outcome.Result.ErrorMessage(), realCommandFrames(outcome.Result.CallStack))
		}
		if got == 0 {
			skipped = append(skipped, pid)
			continue
		}
		next += got
		placed = append(placed, pid)
	}
	if len(placed) < maxLevel {
		t.Fatalf("separate rooms: placed %d players, need %d (skipped %v, %d candidate rooms)", len(placed), maxLevel, skipped, len(rooms))
	}
	candidates = placed
	if residents {
		t.Logf("resident cohort from %d private rooms in %s: %v; custom tell handlers: %v", len(private), time.Since(placeStart).Round(time.Millisecond), placed, skipped)
	} else {
		t.Logf("separate rooms: %d players placed in their own rooms (%d of %d candidate rooms tried) in %s; skipped, refused by a whole window: %v",
			len(placed), next, len(rooms), time.Since(placeStart).Round(time.Millisecond), skipped)
	}
	totalWeight := 0
	for _, sh := range realShapes {
		totalWeight += sh.weight
	}

	censusTop := 25
	if v := os.Getenv("BARN_MONGOOSE_CENSUS_TOP"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &censusTop); err != nil {
			t.Fatalf("BARN_MONGOOSE_CENSUS_TOP=%q: %v", v, err)
		}
	}

	t.Logf("GOMAXPROCS=%d warmup=%s measure=%s completion_timeout=%s stale_reads=%v mix=%v",
		runtime.GOMAXPROCS(0), warmup, measure, completionTimeout, staleReads, realShapes)
	if memStats {
		t.Logf("memory MiB after server_started, before workload: %s", readMemSample(t, s))
		t.Logf("holders before workload: %s", holders(s, store))
	}

	memProfile := os.Getenv("BARN_MONGOOSE_MEMPROFILE")
	for _, active := range levels {
		players := candidates[:active]
		cm := newBenchConnManager(players)
		configureTestHost(s.Session(), func(host *builtins.Host) { host.ConnManager = cm })
		// A login replays and drops the lines stored while the player was away
		// ($notifications:user_connected calls $away:replay). With no login the
		// checkpoint's backlogs stay, and every line sent to those players then
		// rewrites their entry in $away.state.
		for _, pid := range players {
			out := setupEval(fmt.Sprintf(`p = #%d;
away = `+"`$away ! E_PROPNF => 0'"+`;
if (typeof(away) != OBJ) return 1; endif
away:replay(p);
return !maphaskey(away.state, p);`, pid))
			if got := out.CommandOutput(); got != "{1, 1}" {
				t.Fatalf("replaying the away backlog of #%d: %s stack=%s", pid, got, realCommandFrames(out.Result.CallStack))
			}
		}
		if synthetic {
			// A normal login transfers an existing telnet session to the
			// player. With no login, create that state after connecting and
			// before timing, or the first commands race on telnet_states.
			for _, pid := range players {
				out := setupEval(fmt.Sprintf(`p = #%d;
session = $telnet:session_for(p);
return session.connection == p && equal(p.gmcp_session, session) && equal($telnet.telnet_states[p], session);`, pid))
				if out.CommandOutput() != "{1, 1}" {
					t.Fatalf("initializing synthetic session for #%d: %s stack=%s", pid, out.CommandOutput(), realCommandFrames(out.Result.CallStack))
				}
			}
			t.Logf("verified %d synthetic telnet sessions before timing", active)
		}

		type shapeStat struct {
			ok, fail int64
			totalLat time.Duration
		}
		type gstat struct {
			missed    int64
			shapes    []shapeStat
			lats      []time.Duration
			seen      int64
			maxLat    time.Duration
			failMsgs  []string
			unsettled int64
			quota     int64
			timedOut  int64
			// details is every failed command's full report (error,
			// traceback, timeline), up to maxFailDetails per player.
			details        []string
			detailsDropped int
		}
		const maxFailDetails = 100
		stats := make([]gstat, active)
		for i := range stats {
			stats[i].shapes = make([]shapeStat, len(realShapes))
		}
		const maxSamples = 20000

		runWindow := func(dur time.Duration, record bool) {
			var wg sync.WaitGroup
			start := time.Now()
			deadline := start.Add(dur)
			for i := 0; i < active; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					worker := s.NewCommandWorker()
					defer worker.Close()
					rng := rand.New(rand.NewSource(int64(0xBEEF + idx)))
					st := &stats[idx]
					for slot := int64(idx); ; slot += int64(active) {
						t0 := time.Now()
						if rate != 0 {
							t0 = playerArrival(start, slot, rate)
						}
						if !t0.Before(deadline) {
							break
						}
						if rate != 0 {
							time.Sleep(time.Until(t0))
							now := time.Now()
							// At most one outstanding command per connection.
							// Count expired slots instead of sending a catch-up burst.
							if !now.Before(deadline) || !now.Before(playerArrival(start, slot+int64(active), rate)) {
								if record {
									st.missed++
								}
								continue
							}
						}
						x := rng.Intn(totalWeight)
						sh := 0
						for j, cand := range realShapes {
							if x < cand.weight {
								sh = j
								break
							}
							x -= cand.weight
						}
						if rate == 0 {
							t0 = time.Now()
						}
						if conn := cm.conns[players[idx]]; conn != nil {
							conn.touch() // typing a command resets idle, as in production
						}
						ok, failure := runRealCommandLine(worker, players[idx], realShapes[sh].line, completionTimeout)
						lat := time.Since(t0)
						if !record {
							continue
						}
						ss := &st.shapes[sh]
						if ok {
							st.maxLat = max(st.maxLat, lat)
							ss.ok++
							ss.totalLat += lat
							st.seen++
							if len(st.lats) < maxSamples {
								st.lats = append(st.lats, lat)
							} else if j := rng.Int63n(st.seen); j < maxSamples {
								st.lats[j] = lat
							}
						} else {
							ss.fail++
							switch {
							case strings.HasPrefix(failure, "unsettled:"):
								st.unsettled++
							case strings.HasPrefix(failure, "uncaught:E_QUOTA "):
								st.quota++
							case strings.HasPrefix(failure, "timeout:"):
								st.timedOut++
							}
							// The sample keeps the first line, so identical
							// failures group; the details keep everything.
							first, _, _ := strings.Cut(failure, "\n")
							if len(st.failMsgs) < 5 {
								st.failMsgs = append(st.failMsgs,
									realShapes[sh].name+" -> "+first)
							}
							if len(st.details) < maxFailDetails {
								st.details = append(st.details, fmt.Sprintf("player=#%d %s -> %s", players[idx], realShapes[sh].name, failure))
							} else {
								st.detailsDropped++
							}
						}
					}
				}(i)
			}
			wg.Wait()
			if rate != 0 {
				time.Sleep(time.Until(deadline))
			}
		}

		runWindow(warmup, false)

		runtime.GC()
		var heapProfilePrefix string
		if memProfile != "" {
			heapProfilePrefix = fmt.Sprintf("%s-players%d", memProfile, active)
			writeRealHeapProfile(t, heapProfilePrefix+"-before")
		}
		var m0 runtime.MemStats
		runtime.ReadMemStats(&m0)
		store.ResetConflictCensus()
		s.ResetGateHolds()
		renewed0, refused0, declined0 := store.HotReadStats()
		before := sampleCommitCounters(store)
		waits0 := sampleWaitCounters(s, store)
		workBefore := ReadWorkCounters()
		uncaught0 := s.uncaughtExceptions.Load()
		var samples []memSample
		var held []string
		stopSampling, sampled := make(chan struct{}), make(chan struct{})
		cpu0 := readGCCPU()
		if memStats {
			samples = append(samples, readHeapSample())
			go func() {
				defer close(sampled)
				tick := time.NewTicker(time.Second)
				defer tick.Stop()
				for {
					select {
					case <-stopSampling:
						return
					case <-tick.C:
						samples = append(samples, readHeapSample())
						if len(samples)%10 == 0 {
							held = append(held, holders(s, store))
						}
					}
				}
			}()
		} else {
			close(sampled)
		}
		stopProfile := startRealMOOProfile(t, os.Getenv("BARN_MONGOOSE_MOOPROFILE"), active)
		stopOps := startOpProfile(t, os.Getenv("BARN_MONGOOSE_OPPROFILE"), active, registry)
		physicsBacklog := func(when string) {
			t.Logf("physics backlog %s {events, overdue, oldest s, mean s}: %s", when, setupEval(mongoosePhysicsBacklog).CommandOutput())
		}
		if code := os.Getenv("BARN_MONGOOSE_SETUP"); code != "" {
			t.Logf("setup %s: %s", code, setupEval(code).CommandOutput())
		}
		physicsBacklog("at start")
		service.begin()
		if os.Getenv("BARN_MONGOOSE_TURNS") == "1" {
			s.TrackTurns()
		}
		measStart := time.Now()
		runWindow(measure, true)
		elapsed := time.Since(measStart)
		reportTurns(t, s, measStart)
		service.end(t, s)
		physicsBacklog("at end")
		if finalizationOracleEnabled {
			recorded, checked, disagreed := FinalizationOracleCounts()
			t.Logf("finalization oracle players=%d recorded=%d checked=%d disagreed=%d", active, recorded, checked, disagreed)
		}
		stopProfile()
		stopOps()
		close(stopSampling)
		<-sampled
		cpu1 := readGCCPU()
		delta := sampleCommitCounters(store).sub(before)
		waits := sampleWaitCounters(s, store)
		work := ReadWorkCounters().Sub(workBefore)
		census := store.ConflictCensus()
		report := ContentionReport{Tracking: staleReads, Work: work, Contention: census.Contention, EarlyDetection: census.EarlyDetection}
		if path := os.Getenv("BARN_MONGOOSE_CONTENTION"); path != "" {
			if len(levels) > 1 {
				path += fmt.Sprintf(".%d.json", active)
			}
			b, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, b, 0600); err != nil {
				t.Fatal(err)
			}
			for _, line := range report.Lines("", 10) {
				t.Log(line)
			}
		}
		renewed, refused, declined := store.HotReadStats()
		var m1 runtime.MemStats
		runtime.ReadMemStats(&m1)
		var endHolders string
		if heapProfilePrefix != "" {
			if memStats {
				endHolders = holders(s, store)
			}
			runtime.GC()
			writeRealHeapProfile(t, heapProfilePrefix+"-after")
		}

		var committed, failed int64
		var submitting, completing int
		fewest, most := stats[0].seen, stats[0].seen
		var unsettled, quota, timedOut int64
		var allLats []time.Duration
		var maxLat time.Duration
		shapeAgg := make([]shapeStat, len(realShapes))
		var failSamples []string
		for i := range stats {
			fewest = min(fewest, stats[i].seen)
			most = max(most, stats[i].seen)
			if stats[i].seen > 0 {
				completing++
			}
			previousFailures := failed
			unsettled += stats[i].unsettled
			quota += stats[i].quota
			timedOut += stats[i].timedOut
			for j := range stats[i].shapes {
				shapeAgg[j].ok += stats[i].shapes[j].ok
				shapeAgg[j].fail += stats[i].shapes[j].fail
				shapeAgg[j].totalLat += stats[i].shapes[j].totalLat
				committed += stats[i].shapes[j].ok
				failed += stats[i].shapes[j].fail
			}
			if stats[i].seen > 0 || failed > previousFailures {
				submitting++
			}
			allLats = append(allLats, stats[i].lats...)
			maxLat = max(maxLat, stats[i].maxLat)
			failSamples = append(failSamples, stats[i].failMsgs...)
		}
		sort.Slice(allLats, func(a, b int) bool { return allLats[a] < allLats[b] })
		pick := func(q float64) time.Duration {
			if len(allLats) == 0 {
				return 0
			}
			idx := int(q * float64(len(allLats)))
			if idx >= len(allLats) {
				idx = len(allLats) - 1
			}
			return allLats[idx]
		}

		if rate != 0 {
			var missed int64
			for i := range stats {
				missed += stats[i].missed
			}
			t.Logf("pace: rate=%d/s offered=%d missed=%d", rate, committed+failed+missed, missed)
			if missed != 0 {
				t.Errorf("%d scheduled commands missed their send window", missed)
			}
		}
		goodput := float64(committed) / elapsed.Seconds()
		abortRate := 0.0
		if delta.attempts > 0 {
			abortRate = float64(delta.retries) / float64(delta.attempts) * 100
		}
		allocsPerOp, bytesPerOp := 0.0, 0.0
		if committed > 0 {
			allocsPerOp = float64(m1.Mallocs-m0.Mallocs) / float64(committed)
			bytesPerOp = float64(m1.TotalAlloc-m0.TotalAlloc) / float64(committed)
		}
		t.Logf("cohort submitted=%d completed=%d failed=%d unsettled_at_return=%d elapsed=%s drain=%s", committed+failed, committed, failed, unsettled, elapsed, max(time.Duration(0), elapsed-measure))
		t.Logf("distinct players configured=%d submitted=%d completed=%d p90=%s p95=%s", active, submitting, completing, latStr(pick(0.90)), latStr(pick(0.95)))
		t.Logf("completed per player min=%d max=%d", fewest, most)
		if submitting != active {
			t.Errorf("%d players submitted no command; measurement is invalid", active-submitting)
		}
		if failed != 0 {
			t.Logf("command failures quota=%d timeout=%d unsettled=%d other=%d", quota, timedOut, unsettled, failed-quota-timedOut-unsettled)
			t.Errorf("%d commands failed; measurement is invalid", failed)
		}
		if unsettled != 0 {
			t.Errorf("%d commands left without terminal flush acknowledgement; measurement is invalid", unsettled)
		}
		t.Logf("players=%d goodput=%.0f/s failed=%d uncaught=%d abort=%.2f%% elided=%d p50=%s p99=%s p999=%s max=%s allocs/op=%.0f bytes/op=%.0f GCs=%d",
			active, goodput, failed, s.uncaughtExceptions.Load()-uncaught0, abortRate, delta.elided,
			latStr(pick(0.50)), latStr(pick(0.99)), latStr(pick(0.999)), latStr(maxLat),
			allocsPerOp, bytesPerOp, m1.NumGC-m0.NumGC)
		if memStats {
			logMemSamples(t, samples)
			busy := (cpu1.total - cpu1.idle) - (cpu0.total - cpu0.idle)
			share := "n/a"
			if busy > 0 {
				share = fmt.Sprintf("%.1f%%", (cpu1.gc-cpu0.gc)/busy*100)
			}
			t.Logf("  gc: cycles=%d pause_total=%s gc_cpu=%.2fs busy_cpu=%.2fs gc_share=%s alloc_rate=%.0fMiB/s",
				m1.NumGC-m0.NumGC, time.Duration(m1.PauseTotalNs-m0.PauseTotalNs),
				cpu1.gc-cpu0.gc, busy, share,
				float64(m1.TotalAlloc-m0.TotalAlloc)/(1<<20)/elapsed.Seconds())
			for _, line := range held {
				t.Logf("  holders every 10s: %s", line)
			}
			if heapProfilePrefix == "" {
				endHolders = holders(s, store)
				runtime.GC()
			}
			t.Logf("  holders at the end of the window: %s", endHolders)
			t.Logf("  memory MiB after the window and a forced GC: %s", readMemSample(t, s))
			t.Logf("  holders after the forced GC: %s", holders(s, store))
			// With no commands running, does what the window retained get released?
			if idle := envDuration("BARN_MONGOOSE_IDLE", 0); idle > 0 {
				time.Sleep(idle)
				runtime.GC()
				t.Logf("  memory MiB after %s idle and a forced GC: %s", idle, readMemSample(t, s))
				t.Logf("  holders after %s idle: %s", idle, holders(s, store))
			}
		}
		for j, sh := range realShapes {
			agg := shapeAgg[j]
			avg := time.Duration(0)
			if agg.ok > 0 {
				avg = agg.totalLat / time.Duration(agg.ok)
			}
			t.Logf("  shape %-10s ok=%-8d fail=%-6d avg=%s",
				sh.name, agg.ok, agg.fail, latStr(avg))
		}
		t.Logf("  commits: attempts=%d successes=%d conflicts=%d retries=%d hot_read_renewed=%d hot_read_refused=%d hot_read_declined=%d",
			delta.attempts, delta.successes, delta.conflicts, delta.retries,
			renewed-renewed0, refused-refused0, declined-declined0)
		logWaitCounters(t, waits0, waits, s.GateHolds())
		logConflictCensus(t, census, committed, censusTop, staleReads)
		// Idle probe: with NO commands running, do background tasks (forks
		// spawned by earlier commands) keep committing? Distinguishes a
		// persistent self-rescheduling background writer from per-command
		// fork churn.
		idle0 := sampleCommitCounters(store)
		time.Sleep(2 * time.Second)
		idleDelta := sampleCommitCounters(store).sub(idle0)
		t.Logf("  idle 2s: attempts=%d successes=%d retries=%d",
			idleDelta.attempts, idleDelta.successes, idleDelta.retries)

		if len(failSamples) > 0 {
			uniq := map[string]int{}
			for _, m := range failSamples {
				uniq[m]++
			}
			var keys []string
			for k := range uniq {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				t.Logf("  failure sample (x%d): %s", uniq[k], k)
			}
		}
		for i := range stats {
			for _, d := range stats[i].details {
				t.Logf("  failed command: %s", d)
			}
			if stats[i].detailsDropped > 0 {
				t.Logf("  failed command: player=#%d %d more not printed", players[i], stats[i].detailsDropped)
			}
		}
	}

	if memProfile != "" {
		runtime.GC()
		writeRealHeapProfile(t, memProfile)
	}
	_ = strings.TrimSpace("")
}

// --- memory and GC measurement ----------------------------------------------

func writeRealHeapProfile(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create heap profile: %v", err)
	}
	if err := errors.Join(pprof.WriteHeapProfile(f), f.Close()); err != nil {
		t.Fatalf("write heap profile: %v", err)
	}
}

// applyBenchGCSettings sets the collector knobs cmd/barn sets from its flags,
// then logs what the runtime reports, so a run states the settings it measured.
func applyBenchGCSettings(t *testing.T) {
	if v := os.Getenv("BARN_MONGOOSE_GOGC"); v != "" {
		percent, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("BARN_MONGOOSE_GOGC=%q: %v", v, err)
		}
		debug.SetGCPercent(percent)
	} else if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(config.DefaultGCPercent)
	}
	if v := os.Getenv("BARN_MONGOOSE_MEMLIMIT_MIB"); v != "" {
		mib, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("BARN_MONGOOSE_MEMLIMIT_MIB=%q: %v", v, err)
		}
		debug.SetMemoryLimit(int64(mib) << 20)
	}
	settings := []rtmetrics.Sample{{Name: "/gc/gogc:percent"}, {Name: "/gc/gomemlimit:bytes"}}
	rtmetrics.Read(settings)
	t.Logf("gc settings in effect: percent=%d memlimit_bytes=%d (GOGC=%q GOMEMLIMIT=%q)",
		settings[0].Value.Uint64(), settings[1].Value.Uint64(), os.Getenv("GOGC"), os.Getenv("GOMEMLIMIT"))
}

// memSample is one reading of the Go heap and the process. retained is
// Sys - HeapReleased, the memory the runtime holds from the system; live is
// the heap the last completed GC cycle marked; resident is memory_usage()'s
// resident set size.
type memSample struct {
	heapAlloc, heapInuse, heapSys, sys, retained, nextGC, live, resident uint64
}

func (m memSample) fields() [8]uint64 {
	return [8]uint64{m.heapAlloc, m.heapInuse, m.heapSys, m.sys, m.retained, m.nextGC, m.live, m.resident}
}

var memSampleNames = [8]string{"heap_alloc", "heap_inuse", "heap_sys", "sys", "retained", "next_gc", "live_after_gc", "resident"}

func (m memSample) String() string {
	var b strings.Builder
	for i, v := range m.fields() {
		fmt.Fprintf(&b, "%s=%.0f ", memSampleNames[i], float64(v)/(1<<20))
	}
	return strings.TrimSpace(b.String())
}

// holders names what could be keeping the heap alive: task records, retained
// object history, how far the live-read floor trails the store clock, and the
// waifs and anonymous-object sweeps queued for the next deferred flush.
func holders(s *Runtime, store *dbstore.Store) string {
	h := store.HistoryStats()
	s.lifecycle.Mu.Lock()
	pendingWaifs, pendingAnon := len(s.lifecycle.PendingWaifs), len(s.lifecycle.PendingAnonGC)
	sinceSweep := time.Since(s.lifecycle.LastGCSweep)
	s.lifecycle.Mu.Unlock()
	// LiveTaskCount includes completed records until cleanup. Only unfinished
	// tasks can contribute to dispatch and queue quota scans.
	tasks := s.UnfinishedTaskSummaries()
	type group struct{ state, verb string }
	counts := make(map[group]int)
	var largest group
	for _, t := range tasks {
		key := group{t.State, t.Verb}
		counts[key]++
		if counts[key] > counts[largest] {
			largest = key
		}
	}
	return fmt.Sprintf("tasks=%d history_objects=%d history_entries=%d most=#%d:%d readers=%d clock=%d floor_lag=%d pending_waifs=%d pending_anon_gc=%d since_sweep=%s unfinished=%d largest=%s:%q:%d",
		s.LiveTaskCount(), h.Objects, h.Entries, h.MostObject, h.MostEntries, h.Readers, h.Clock, h.Clock-h.Floor,
		pendingWaifs, pendingAnon, sinceSweep.Round(time.Millisecond), len(tasks), largest.state, largest.verb, counts[largest])
}

// readHeapSample reads the Go runtime only, so it can run during a measure
// window without adding a task to the workload. resident is left zero.
func readHeapSample() memSample {
	m := leakcheck.ReadHeap()
	return memSample{
		heapAlloc: m.Alloc, heapInuse: m.Inuse, heapSys: m.Sys, sys: m.TotalSys,
		retained: m.Retained, nextGC: m.NextGC, live: m.Live,
	}
}

// readMemSample adds the process's resident size. The builtin is the repo's
// one reader of it, and evaluating it runs a task and drives the scheduler
// from this goroutine, so this is for the points between windows only.
func readMemSample(t *testing.T, s *Runtime) memSample {
	sample := readHeapSample()
	out := s.EvalCommandOutput(2, "return memory_usage()[2];")
	resident, err := parseResidentSample(out, runtime.GOOS, os.Getpagesize())
	if err != nil {
		t.Errorf("memory_usage() = %s: %v", out, err)
	}
	sample.resident = resident
	return sample
}

func parseResidentSample(out, goos string, pageSize int) (uint64, error) {
	resident, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimPrefix(out, "{1, "), "}"), 64)
	if err != nil {
		return 0, err
	}
	bytes := uint64(resident)
	// Linux memory_usage reads statm's page counts; Windows reports bytes.
	if goos == "linux" {
		bytes *= uint64(pageSize)
	}
	return bytes, nil
}

func logMemSamples(t *testing.T, samples []memSample) {
	var b strings.Builder
	for i, name := range memSampleNames[:7] { // window samples carry no resident size
		column := make([]uint64, len(samples))
		for j, sample := range samples {
			column[j] = sample.fields()[i]
		}
		sort.Slice(column, func(a, b int) bool { return column[a] < column[b] })
		fmt.Fprintf(&b, " %s=%.0f/%.0f/%.0f", name, float64(column[0])/(1<<20),
			float64(column[len(column)/2])/(1<<20), float64(column[len(column)-1])/(1<<20))
	}
	t.Logf("  memory MiB min/median/max over %d samples:%s", len(samples), b.String())
	// A window whose live heap is still climbing has no steady state to report.
	b.Reset()
	for i := 0; i < len(samples); i += 5 {
		fmt.Fprintf(&b, " %.0f/%.0f", float64(samples[i].live)/(1<<20), float64(samples[i].retained)/(1<<20))
	}
	t.Logf("  live_after_gc/retained MiB every 5s:%s", b.String())
}

// gcCPU is the runtime's CPU accounting in seconds; it advances at GC cycle
// boundaries, so a window must span several cycles to be read from it.
type gcCPU struct{ gc, total, idle float64 }

func readGCCPU() gcCPU {
	cpu := []rtmetrics.Sample{
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/cpu/classes/idle:cpu-seconds"},
	}
	rtmetrics.Read(cpu)
	return gcCPU{gc: cpu[0].Value.Float64(), total: cpu[1].Value.Float64(), idle: cpu[2].Value.Float64()}
}

// logConflictCensus prints what the measure window's lost commits were stale
// on. A lost commit can be stale on several keys, so the per-key losses do not
// add up to the lost commits: sole_cause is the share of lost commits stale on
// exactly one key, and keys_per_loss the mean number of stale keys.
func logConflictCensus(t *testing.T, census dbstore.ConflictCensus, committed int64, top int, staleReads bool) {
	for _, line := range FormatConflictCensus(census, committed, top, staleReads) {
		t.Logf("  %s", line)
	}
}

// waitCounters holds the cumulative wall-time counters read around a measured
// window: every runtime phase (metrics/runtime.go), the shared commit gate
// waits of ordinary commits (store), and admission's totals.
type waitCounters struct {
	phases     [metrics.PhaseCount]metrics.PhaseStats
	sharedGate SharedGateStats
	admission  admission.Stats
	sweeps     PauseTotals
}

func sampleWaitCounters(s *Runtime, store *dbstore.Store) waitCounters {
	var w waitCounters
	for p := metrics.Phase(0); p < metrics.PhaseCount; p++ {
		w.phases[p] = metrics.RuntimePhaseStats(p)
	}
	w.sharedGate = s.SharedGate()
	w.admission = s.AdmissionStats()
	for _, sum := range s.PauseReport().Totals {
		if sum.Kind == PauseSweep {
			w.sweeps = sum
		}
	}
	return w
}

// logWaitCounters prints where the window's wall time went. Phase intervals
// overlap (slice contains vm_attempt, which contains readmission); a phase's
// max is the upper bound of the highest bucket that grew in the window. Gate
// holds were reset at the start of the window, so they are the window's own.
func logWaitCounters(t *testing.T, before, after waitCounters, holds []GateHold) {
	var b strings.Builder
	for p := metrics.Phase(0); p < metrics.PhaseCount; p++ {
		d := after.phases[p].Sub(before.phases[p])
		if d.Count == 0 {
			continue
		}
		bound := ">10s"
		for i := len(d.Buckets) - 1; i >= 0; i-- {
			if d.Buckets[i] > 0 {
				if i < len(d.UpperNS) {
					bound = "<=" + time.Duration(d.UpperNS[i]).String()
				}
				break
			}
		}
		fmt.Fprintf(&b, " %s=%d/%s/max%s", p, d.Count, time.Duration(d.TotalNS).Round(time.Microsecond), bound)
	}
	t.Logf("  wall phases (count/total/max):%s", b.String())

	for _, line := range FormatCommitGate(CommitGateReport{Holds: holds, Shared: after.sharedGate.Sub(before.sharedGate)}, 8) {
		t.Logf("  %s", line)
	}

	a0, a1 := before.admission, after.admission
	readmit := after.phases[metrics.Readmission].Sub(before.phases[metrics.Readmission])
	// The engine observes Readmission only when Yield's wait is nonzero
	// (task_runtime.go), so preemptions can exceed the readmission count.
	t.Logf("  admission: preemptions=%d readmission_nonzero_waits=%d readmission_total=%s service=%s gate_wait=%s (shared+exclusive, clipped per segment) at_end active=%d queued=%d preempted=%d",
		a1.Preemptions-a0.Preemptions, readmit.Count, latStr(time.Duration(readmit.TotalNS)),
		latStr(a1.Service-a0.Service), latStr(a1.GateWait-a0.GateWait), a1.Active, a1.Queued, a1.Preempted)
	t.Logf("  admission turns: aged=%d max_intervening_grants_since_start=%d", a1.AgedGrants-a0.AgedGrants, a1.MaxBypass)
	t.Logf("  deferred GC sweep service=%s", latStr(a1.Maintenance-a0.Maintenance))
	// Service starts after collecting historical roots. Include that work in
	// the time tasks were stopped, separate from reaching the barrier.
	p0, p1 := before.sweeps, after.sweeps
	reach := p1.ReachNS - p0.ReachNS
	t.Logf("  sweep pauses count=%d stopped=%s reach=%s gave_up=%d", p1.Count-p0.Count,
		latStr(time.Duration(p1.TotalNS-p0.TotalNS-reach)), latStr(time.Duration(reach)), p1.GaveUp-p0.GaveUp)
}

func reportTurns(t *testing.T, rt *Runtime, since time.Time) {
	kinds, ended := rt.Turns()
	if kinds == nil {
		return
	}
	report := rt.PauseReport()
	t.Logf("deferred sweep queue at end: %+v", report.Queue)
	for _, pause := range report.Recent {
		if pause.Kind == PauseSweep && pause.GaveUp && !pause.At.Before(since) {
			t.Logf("deferred sweep blocked at %s: %+v", pause.At.Sub(since), pause.Running)
		}
	}
	for n, kind := range slowestTurns(kinds) {
		if n == 12 {
			break
		}
		k := kinds[kind]
		part := func(d time.Duration) string { return d.Round(time.Millisecond).String() }
		t.Logf("turns %s command=%t ready=%d asked=%d started=%d returned=%d canceled=%d open=%d bypass=%d waited=%s due=%s capacity=%s permit=%s held=%s grant=%s longest=%+v",
			kind.Verb, kind.Command, k.Ready, k.Asked, k.Started, k.Returned, k.Canceled, k.Open, k.MaxBypass,
			part(k.waited()), part(k.Due), part(k.Capacity), part(k.Permit), part(k.Held), part(k.Grant), k.Longest)
	}
	t.Logf("turns: slices ended %d", ended)
	background, command := rt.TurnWaits()
	for _, w := range []struct {
		name  string
		waits TurnWaits
	}{{"background", background}, {"command", command}} {
		t.Logf("turns ready to start, %s: n=%d p50<=%s p99<=%s p999<=%s max=%s", w.name, w.waits.Count,
			w.waits.AtMost(0.5), w.waits.AtMost(0.99), w.waits.AtMost(0.999), w.waits.Max)
	}
}

// startBenchCommitLog saves every change to store in dir until the returned
// function ends the log and deletes it.
func startBenchCommitLog(t *testing.T, store *dbstore.Store, dir string) func() {
	dir = filepath.Join(dir, "commitlog")
	log, err := commitlog.New(store, "", config.CommitLogOptions{
		Enabled: true, IntervalMS: 100, WarnBehindMS: 1000, CheckpointMiB: 1 << 20, Directory: dir,
	}, func() {})
	if err != nil {
		t.Fatalf("commit log: %v", err)
	}
	rotation, err := log.Rotate()
	if err != nil {
		t.Fatalf("commit log: %v", err)
	}
	if err := errors.Join(log.Bind(rotation, make([]byte, sha256.Size), dbformat.Identities{}), log.Published(rotation)); err != nil {
		t.Fatalf("commit log: %v", err)
	}
	return func() {
		if err := errors.Join(log.Err(), log.Close()); err != nil {
			t.Errorf("commit log: %v", err)
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, name := range files {
			if info, err := os.Stat(name); err == nil {
				t.Logf("commit log: %s has %d bytes", filepath.Base(name), info.Size())
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	}
}
