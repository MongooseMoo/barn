package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// checkpointProbe retains the real writer/publication lifecycle and holds only
// the specified phase, so runtime admission probes exercise the production path.
type checkpointProbe struct {
	*dbformat.Checkpoint
	beforeCapture   func()
	beforeSerialize func()
	beforePublish   func() error
}

func (p *checkpointProbe) Capture(store *dbstore.Store, queued, suspended []task.Snapshot, connections []dbformat.ActiveConnection, pending ...types.Value) error {
	if p.beforeCapture != nil {
		p.beforeCapture()
	}
	return p.Checkpoint.Capture(store, queued, suspended, connections, pending...)
}

func (p *checkpointProbe) Serialize() error {
	if p.beforeSerialize != nil {
		p.beforeSerialize()
	}
	return p.Checkpoint.Serialize()
}

func (p *checkpointProbe) Publish() error {
	if p.beforePublish != nil {
		if err := p.beforePublish(); err != nil {
			return err
		}
	}
	return p.Checkpoint.Publish()
}

func checkpointProbeFactory(beforeCapture, beforeSerialize func(), beforePublish func() error) checkpointFactory {
	return func(path string) (checkpointStage, error) {
		stage, err := dbformat.BeginCheckpoint(path)
		if err != nil {
			return nil, err
		}
		return &checkpointProbe{Checkpoint: stage, beforeCapture: beforeCapture, beforeSerialize: beforeSerialize, beforePublish: beforePublish}, nil
	}
}

func TestAdmissionCapOneForcedInputCannotBlockItsOwnLane(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	var processor *InputProcessor
	flooded := make(chan struct{})
	registry, err := builtins.NewRegistryFromDescriptors(config.DefaultCapabilities(), append(vm.Descriptors(), builtins.Descriptor{
		Name: "flood_input_test", Signature: &builtins.Signature{MinArgs: 0, MaxArgs: 0}, Visibility: builtins.Hidden, Effect: builtins.Transactional, Determinism: builtins.Ambient, Capability: config.Core,
		Implementation: func(_ *builtins.Execution, _ []types.Value) types.Result {
			for i := 0; i < 1024; i++ {
				processor.ForceInput(player, "eval return 1;", false, nil)
			}
			close(flooded)
			return types.Ok(types.NewInt(0))
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	options := config.DefaultOptions()
	options.AdmissionLimit = 1
	rt := engine.NewRuntimeWithRegistry(store, options, registry)
	defer rt.Stop()
	processor = NewInputProcessor(store, rt)
	defer processor.Stop()
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)
	conn := cm.NewConnectionFromTransport(newRecordingTransport("forced-input"))
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatal(err)
	}
	processor.Start()
	done := make(chan struct{})
	processor.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: "eval flood_input_test(); return 7;", Done: done})
	select {
	case <-flooded:
	case <-time.After(3 * time.Second):
		t.Fatal("forced input blocked on its own lane")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("forcing activation did not finish")
	}
}

func TestInputRoutingKeepsEarlierIngressAheadOfDirectLaneInput(t *testing.T) {
	store := dbstore.NewStore()
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	processor := NewInputProcessor(store, runtime)
	t.Cleanup(processor.cancel)
	const connID = 17
	lane := &inputLane{ready: make(chan struct{}, 1)}
	processor.workers[connID] = lane // Keep the lane parked so the test controls ingress transfer.

	processor.EnqueueInput(command.InputEvent{ConnID: connID, Line: "already routed"})
	processor.EnqueueInput(command.InputEvent{ConnID: connID, AtFront: true, Line: "priority"})
	processor.EnqueueInput(command.InputEvent{ConnID: connID, Line: "after priority"})
	if got := len(processor.inputQueue); got != 2 {
		t.Fatalf("ingress has %d events, want 2 after routing the first line directly", got)
	}
	for i, want := range []string{"priority", "already routed", "after priority"} {
		if got, ok := processor.ReadPendingInput(0, connID); !ok || got != want {
			t.Fatalf("pending input %d = (%q, %t), want %q", i, got, ok, want)
		}
	}
	if got, ok := processor.ReadPendingInput(0, connID); ok {
		t.Fatalf("unexpected pending input %q", got)
	}
}

func TestEstablishedInputDoesNotRequireExclusiveRegistry(t *testing.T) {
	store := dbstore.NewStore()
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	t.Cleanup(processor.cancel)
	for _, id := range []int64{17, 18} {
		processor.workers[id] = &inputLane{ready: make(chan struct{}, 1)}
	}
	processor.workersMu.RLock()
	processor.EnqueueInput(command.InputEvent{ConnID: 17, Line: "first"})
	processor.EnqueueInput(command.InputEvent{ConnID: 18, Line: "other lane"})
	processor.workersMu.RUnlock()
	if got := len(processor.inputQueue); got != 0 {
		t.Fatalf("established lanes used shared ingress with a registry reader: %d queued", got)
	}
	for id, want := range map[int64]string{17: "first", 18: "other lane"} {
		if got, ok := processor.ReadPendingInput(0, id); !ok || got != want {
			t.Errorf("lane %d input = (%q, %t), want %q", id, got, ok, want)
		}
	}
}

func TestInputWorkerObservesForcedPriorityBeforeItsAlreadyQueuedNextCommand(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	t.Cleanup(processor.Stop)
	manager := NewConnectionManager(0)
	conn := manager.NewConnectionFromTransport(newRecordingTransport("priority"))
	t.Cleanup(func() { _ = conn.Close() })
	if err := manager.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatal(err)
	}
	processor.SetConnectionManager(manager)
	setTestConnectionManager(rt.Session(), manager)

	first := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	// Start only the lane worker. Its first completion holds the worker while
	// the direct path and normal priority producer fill their respective queues.
	processor.dispatch(command.InputEvent{ConnID: conn.ID, Player: player, Line: "eval return 1;", OnProcessed: func() {
		close(first)
		<-release
	}})
	select {
	case <-first:
	case <-time.After(3 * time.Second):
		t.Fatal("first command did not finish")
	}

	completed := make(chan string, 2)
	processor.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: "eval return 2;", OnProcessed: func() {
		completed <- "ordinary"
	}})
	if got := len(processor.inputQueue); got != 0 {
		t.Fatalf("ordinary command used ingress with an idle routing lock: %d queued", got)
	}
	processor.ForceInput(player, "eval return 3;", true, func() { completed <- "priority" })
	if got := len(processor.inputQueue); got != 1 {
		t.Fatalf("priority command left %d ingress events, want 1", got)
	}
	unblock()

	for _, want := range []string{"priority", "ordinary"} {
		select {
		case got := <-completed:
			if got != want {
				t.Fatalf("command completed %s first, want %s", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s did not complete", want)
		}
	}
}

func TestInputStopCompletesAcceptedAndLaterEvents(t *testing.T) {
	rt := engine.NewRuntime(dbstore.NewStore())
	defer rt.Stop()
	processor := NewInputProcessor(dbstore.NewStore(), rt)
	queued := make(chan struct{})
	processor.EnqueueInput(command.InputEvent{Done: queued})
	processor.Stop()
	later := make(chan struct{})
	processor.EnqueueInput(command.InputEvent{Done: later})
	for _, done := range []chan struct{}{queued, later} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("stopped input retained a transport waiter")
		}
	}
}

func TestCheckpointPreventsExecutionBetweenTaskAndStoreCapture(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	rt := engine.NewRuntimeWithOptions(store, config.Options{AdmissionLimit: 1})
	defer rt.Stop()
	server := &Server{store: store, runtime: rt, connManager: NewConnectionManager(0), dbPath: filepath.Join(t.TempDir(), "capture.db")}
	entered := make(chan struct{})
	release := make(chan struct{})
	checkpoint := make(chan error, 1)
	go func() {
		checkpoint <- server.checkpointWith(checkpointProbeFactory(func() {
			close(entered)
			<-release
		}, nil, nil), true, checkpointRunning)
	}()
	<-entered
	finished := make(chan engine.EvalOutcome, 1)
	go func() { finished <- rt.Eval(0, []string{"return 42;"}) }()
	deadline := time.Now().Add(time.Second)
	for rt.AdmissionStats().Queued == 0 && time.Now().Before(deadline) {
		select {
		case <-finished:
			close(release)
			<-checkpoint
			t.Fatal("VM ran after task capture but before store capture")
		default:
		}
		time.Sleep(time.Millisecond)
	}
	queued := rt.AdmissionStats().Queued
	close(release)
	if err := <-checkpoint; err != nil {
		t.Fatal(err)
	}
	if queued != 1 {
		t.Fatalf("checkpoint probe never reached admission: queued=%d", queued)
	}
	select {
	case got := <-finished:
		if got.Result.Val.Int() != 42 {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("checkpoint did not resume admission")
	}
}

func TestCheckpointSerializationAllowsCommitAndRetainsFrozenAliases(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard|dbstore.FlagProgrammer)
	shared := types.NewWaif(0, 0).SetProperty("count", types.NewInt(1))
	for name, value := range map[string]types.Value{"committed": types.NewInt(0), "shared": shared, ":count": types.NewInt(0)} {
		if code := store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(value, 0, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	rt := engine.NewRuntimeWithOptions(store, config.Options{AdmissionLimit: 1})
	defer rt.Stop()
	if outcome := rt.Eval(0, []string{"held = #0.shared; alias = held; fork (3600) return {held, alias}; endfork return 1;"}); outcome.Result.Val.Int() != 1 {
		t.Fatal(outcome)
	}
	server := &Server{store: store, runtime: rt, connManager: NewConnectionManager(0), dbPath: filepath.Join(t.TempDir(), "encoding.db")}
	entered := make(chan struct{})
	serializationReleased := make(chan struct{})
	release := sync.OnceFunc(func() { close(serializationReleased) })
	defer release()
	checkpoint := make(chan error, 1)
	go func() {
		checkpoint <- server.checkpointWith(checkpointProbeFactory(nil, func() {
			close(entered)
			<-serializationReleased
		}, nil), true, checkpointRunning)
	}()
	select {
	case <-entered:
	case err := <-checkpoint:
		t.Fatalf("checkpoint returned before encoding probe: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("checkpoint did not reach encoding probe")
	}
	finished := make(chan engine.EvalOutcome, 1)
	go func() {
		finished <- rt.Eval(0, []string{"#0.committed = 42; #0.shared.count = 2; return #0.committed;"})
	}()
	committedDuringEncoding := false
	select {
	case outcome := <-finished:
		committedDuringEncoding = true
		if outcome.Result.Flow != types.FlowReturn || outcome.Result.Val.Int() != 42 {
			t.Error(outcome)
		}
	case <-time.After(time.Second):
		t.Error("admitted Eval could not commit during checkpoint encoding")
	}
	release()
	if err := <-checkpoint; err != nil {
		t.Fatal(err)
	}
	if !committedDuringEncoding {
		select {
		case outcome := <-finished:
			if outcome.Result.Flow != types.FlowReturn || outcome.Result.Val.Int() != 42 {
				t.Error(outcome)
			}
		case <-time.After(time.Second):
			t.Fatal("checkpoint did not resume the waiting Eval")
		}
	}
	if count, _ := shared.GetProperty("count"); count.Int() != 2 {
		t.Fatalf("live WAIF count=%v, want post-capture value 2", count)
	}
	reloaded, err := dbformat.LoadDatabase(server.dbPath + ".new")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	if value, code := restored.DirectTxn().PropertyValue(0, "committed"); code != types.E_NONE || value.Int() != 0 {
		t.Fatalf("checkpoint included post-capture commit: value=%v code=%v", value, code)
	}
	frozen, code := restored.DirectTxn().PropertyValue(0, "shared")
	if code != types.E_NONE || frozen.Type() != types.TYPE_WAIF || frozen.WaifIdentity() != shared.WaifIdentity() {
		t.Fatalf("checkpoint WAIF identity changed: value=%v code=%v", frozen, code)
	}
	if count, _ := frozen.GetProperty("count"); count.Int() != 1 {
		t.Fatalf("checkpoint WAIF count=%v, want pre-capture value 1", count)
	}
	if len(reloaded.QueuedTasks) != 1 {
		t.Fatalf("checkpoint queued tasks=%d, want 1", len(reloaded.QueuedTasks))
	}
	for _, name := range []string{"held", "alias"} {
		if value, ok := reloaded.QueuedTasks[0].Variables[name]; !ok || value != frozen {
			t.Fatalf("queued %s does not share the frozen property WAIF: value=%v found=%v", name, value, ok)
		}
	}
}

func TestCheckpointPublicationAllowsRuntimeCommit(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	if code := store.DirectTxn().DefineProperty(0, "committed", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	rt := engine.NewRuntimeWithOptions(store, config.Options{AdmissionLimit: 1})
	defer rt.Stop()
	server := &Server{store: store, runtime: rt, connManager: NewConnectionManager(0), dbPath: filepath.Join(t.TempDir(), "publication.db")}
	entered := make(chan struct{})
	release := make(chan struct{})
	checkpoint := make(chan error, 1)
	go func() {
		checkpoint <- server.checkpointWith(checkpointProbeFactory(nil, nil, func() error {
			close(entered)
			<-release
			return nil
		}), true, checkpointRunning)
	}()
	<-entered
	finished := make(chan engine.EvalOutcome, 1)
	go func() { finished <- rt.Eval(0, []string{"#0.committed = 42; return #0.committed;"}) }()
	select {
	case got := <-finished:
		if got.Result.Val.Int() != 42 {
			t.Error(got)
		}
		value, code := store.DirectTxn().PropertyValue(0, "committed")
		if code != types.E_NONE || value.Int() != 42 {
			t.Errorf("runtime write was not committed: value=%v code=%v", value, code)
		}
	case <-time.After(time.Second):
		t.Error("runtime command could not commit during checkpoint publication")
	}
	close(release)
	if err := <-checkpoint; err != nil {
		t.Fatal(err)
	}
	reloaded, err := dbformat.LoadDatabase(server.dbPath + ".new")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reloaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	value, code := restored.DirectTxn().PropertyValue(0, "committed")
	if code != types.E_NONE || value.Int() != 0 {
		t.Fatalf("checkpoint included post-capture commit: value=%v code=%v", value, code)
	}
}

func TestCheckpointPublicationFailureRunsFailureHookAfterResume(t *testing.T) {
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagWizard|dbstore.FlagProgrammer)
	if code := store.DirectTxn().DefineProperty(0, "finished", dbstore.NewProperty(types.NewInt(-1), 2, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	addTestVerb(store, 0, "checkpoint_finished", `#0.finished = args[1]; server_log("failure hook ran");`)
	rt := engine.NewRuntimeWithOptions(store, config.Options{AdmissionLimit: 1})
	defer rt.Stop()
	server := &Server{store: store, runtime: rt, connManager: NewConnectionManager(0), dbPath: filepath.Join(t.TempDir(), "failure.db")}
	operator := metrics.NewOperator("test", "test", server.TaskCounts, server.ConnectionCounts)
	server.SetMetrics(operator)
	publishErr := errors.New("publication failed after admission resumed")
	err := server.checkpointWith(checkpointProbeFactory(nil, nil, func() error {
		finished := make(chan engine.EvalOutcome, 1)
		go func() { finished <- rt.Eval(0, []string{"return 42;"}) }()
		select {
		case outcome := <-finished:
			if outcome.Result.Val.Int() != 42 {
				t.Error(outcome)
			}
		case <-time.After(time.Second):
			t.Error("publication failure probe did not resume runtime admission")
		}
		return publishErr
	}), true, checkpointRunning)
	if !errors.Is(err, publishErr) {
		t.Fatalf("checkpoint error = %v, want %v", err, publishErr)
	}
	diagnostic := strings.Index(logs.String(), publishErr.Error())
	hook := strings.Index(logs.String(), "failure hook ran")
	if diagnostic < 0 || hook <= diagnostic {
		t.Fatalf("expected failure diagnostic before checkpoint_finished: %s", logs.String())
	}
	value, code := store.DirectTxn().PropertyValue(0, "finished")
	if code != types.E_NONE || value.Int() != 0 {
		t.Fatalf("failure hook value=%v code=%v", value, code)
	}
	response := httptest.NewRecorder()
	operator.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, sample := range []string{
		`barn_checkpoints_total{outcome="error"} 1`, `barn_checkpoints_total{outcome="ok"} 0`,
		"barn_checkpoint_duration_seconds_count 1", "barn_checkpoint_last_success_timestamp_seconds 0",
	} {
		if !strings.Contains(response.Body.String(), sample+"\n") {
			t.Errorf("checkpoint failure scrape is missing %q", sample)
		}
	}
}

func TestTerminalCheckpointPublicationHoldsBackgroundActivation(t *testing.T) {
	for _, terminal := range []string{"shutdown", "signal-shutdown", "panic"} {
		t.Run(terminal, func(t *testing.T) {
			store := dbstore.NewStore()
			addTestObject(t, store, 0, dbstore.FlagWizard|dbstore.FlagProgrammer)
			if code := store.DirectTxn().DefineProperty(0, "committed", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
				t.Fatal(code)
			}
			effect := make(chan struct{}, 1)
			registry, err := builtins.NewRegistryFromDescriptors(config.DefaultCapabilities(), append(vm.Descriptors(), builtins.Descriptor{
				Name: "terminal_effect_probe", Signature: &builtins.Signature{MinArgs: 0, MaxArgs: 0}, Visibility: builtins.Hidden, Effect: builtins.Transactional, Determinism: builtins.Ambient, Capability: config.Core,
				Implementation: func(_ *builtins.Execution, _ []types.Value) types.Result {
					select {
					case effect <- struct{}{}:
					default:
					}
					return types.Ok(types.NewInt(0))
				},
			}))
			if err != nil {
				t.Fatal(err)
			}
			rt := engine.NewRuntimeWithRegistry(store, config.Options{AdmissionLimit: 1}, registry)
			defer rt.Stop()
			outcome := rt.Eval(0, []string{"fork (0) #0.committed = 42; terminal_effect_probe(); endfork return 1;"})
			if outcome.Result.Val.Int() != 1 {
				t.Fatal(outcome)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			server := &Server{store: store, runtime: rt, input: NewInputProcessor(store, rt), connManager: NewConnectionManager(0), dbPath: filepath.Join(t.TempDir(), "terminal.db"), checkpointInterval: time.Second, signalShutdown: terminal == "signal-shutdown", ctx: ctx, cancel: cancel}
			entered := make(chan struct{})
			publicationReleased := make(chan struct{})
			release := sync.OnceFunc(func() { close(publicationReleased) })
			defer release()
			begin := dbformat.BeginCheckpoint
			suffix := ".new"
			if terminal == "panic" {
				begin = dbformat.BeginPanicCheckpoint
				suffix = ".new.PANIC"
			}
			factory := func(path string) (checkpointStage, error) {
				stage, err := begin(path)
				if err != nil {
					return nil, err
				}
				return &checkpointProbe{Checkpoint: stage, beforeCapture: func() {
					// Pre-dispatch while admission is paused: the scheduler worker
					// must already be waiting when publication starts.
					if dispatched := rt.DispatchReady(); dispatched != 1 {
						t.Errorf("background dispatch count=%d, want 1", dispatched)
					}
					deadline := time.Now().Add(time.Second)
					for rt.AdmissionStats().Queued == 0 && time.Now().Before(deadline) {
						time.Sleep(time.Millisecond)
					}
					if queued := rt.AdmissionStats().Queued; queued != 1 {
						t.Errorf("pre-dispatched background activation never reached admission: queued=%d", queued)
					}
				}, beforePublish: func() error {
					close(entered)
					<-publicationReleased
					return nil
				}}, nil
			}
			done := make(chan error, 1)
			go func() {
				if terminal == "panic" {
					done <- server.panicWithCheckpoint("test terminal publication", factory)
				} else {
					done <- server.shutdownWithCheckpoint(factory)
				}
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("terminal checkpoint returned before publication probe: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("terminal checkpoint did not enter publication")
			}
			// The worker reached admission before Publish. Keep publication held
			// while giving an erroneously resumed worker time to reveal itself.
			select {
			case <-effect:
				t.Error("background activation produced an effect during terminal publication")
			case <-time.After(50 * time.Millisecond):
			}
			if queued := rt.AdmissionStats().Queued; queued != 1 {
				t.Errorf("background activation was not held at admission: queued=%d", queued)
			}
			value, code := store.DirectTxn().PropertyValue(0, "committed")
			if code != types.E_NONE || value.Int() != 0 {
				t.Errorf("background activation committed during terminal publication: value=%v code=%v", value, code)
			}
			release()
			err = <-done
			if terminal == "panic" {
				if !errors.Is(err, ErrPanicShutdown) {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(server.dbPath + suffix); err != nil {
				t.Fatalf("terminal output %s: %v", suffix, err)
			}
			if got := server.ordinaryDumpStarted.Load(); got != (terminal != "panic") {
				t.Fatalf("ordinaryDumpStarted=%v for %s", got, terminal)
			}
		})
	}
}

func TestTerminalCheckpointPublicationFailureReleasesBarrierBeforeFailureHook(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagWizard|dbstore.FlagProgrammer)
	if code := store.DirectTxn().DefineProperty(0, "finished", dbstore.NewProperty(types.NewInt(-1), 2, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	addTestVerb(store, 0, "checkpoint_finished", "#0.finished = args[1];")
	rt := engine.NewRuntimeWithOptions(store, config.Options{AdmissionLimit: 1})
	defer rt.Stop()
	server := &Server{store: store, runtime: rt, connManager: NewConnectionManager(0), dbPath: filepath.Join(t.TempDir(), "terminal-failure.db")}
	publishErr := errors.New("terminal publication failed")
	err := server.checkpointWith(checkpointProbeFactory(nil, nil, func() error { return publishErr }), true, checkpointTerminal)
	if !errors.Is(err, publishErr) {
		t.Fatalf("checkpoint error=%v, want %v", err, publishErr)
	}
	value, code := store.DirectTxn().PropertyValue(0, "finished")
	if code != types.E_NONE || value.Int() != 0 {
		t.Fatalf("terminal failure hook value=%v code=%v", value, code)
	}
	if _, err := os.Stat(server.dbPath + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("terminal failure retained staging: %v", err)
	}
	// A fresh running checkpoint must reacquire both admission and output path.
	if err := server.checkpoint(); err != nil {
		t.Fatal(err)
	}
}
