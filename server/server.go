package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// Server represents the MOO server
type Server struct {
	StartScripts        [][]string
	store               *dbstore.Store
	loadedStore         atomic.Pointer[dbstore.Store]
	runtime             *engine.Runtime
	loadedRuntime       atomic.Pointer[engine.Runtime]
	registry            *builtins.Registry
	input               *InputProcessor
	connManager         *ConnectionManager
	checkpointedConns   []dbformat.ActiveConnection
	dbPath              string
	listenerSpecs       []listener.Spec
	listenersReserved   bool
	checkpointInterval  time.Duration
	nextCheckpointNano  atomic.Int64 // checkpoint timer's due time; 0 when none is armed
	ordinaryDumpStarted atomic.Bool
	options             config.Options
	running             bool
	mu                  sync.Mutex
	shutdownMessage     string
	signalShutdown      bool
	terminalErr         error
	panicDone           chan struct{}
	backgroundWG        sync.WaitGroup
	checkpointChan      chan struct{}
	ctx                 context.Context
	cancel              context.CancelFunc
	lifecycle           LifecycleObserver
	reopenLog           func() error
}

// LifecycleObserver reports application lifecycle boundaries to passive
// operator probes. Implementations must be concurrency safe and non-blocking.
type LifecycleObserver interface {
	Ready()
	Draining()
	Stopped()
	Failed()
}

// SetLifecycleObserver installs a per-server lifecycle observer.
func (s *Server) SetLifecycleObserver(observer LifecycleObserver) { s.lifecycle = observer }

// SetLogReopener installs the named log's reopen operation before serving.
func (s *Server) SetLogReopener(reopen func() error) { s.reopenLog = reopen }

// BuiltinRegistry is the immutable registry used by this server's runtime.
func (s *Server) BuiltinRegistry() *builtins.Registry { return s.registry }

// Runtime is the engine LoadDatabase built; nil before then. Like Store, it
// is safe to call from any goroutine.
func (s *Server) Runtime() *engine.Runtime { return s.loadedRuntime.Load() }

// Store is the store LoadDatabase built; nil before then. It is safe to call
// from any goroutine, such as a debug endpoint started before the load.
func (s *Server) Store() *dbstore.Store { return s.loadedStore.Load() }

var ErrPanicShutdown = errors.New("panic shutdown")

// NewServer creates a new MOO server with default runtime options.
func NewServer(dbPath string, listenerSpecs []listener.Spec, checkpointIntervalSec int) (*Server, error) {
	return NewServerWithOptions(dbPath, listenerSpecs, checkpointIntervalSec, config.DefaultOptions())
}

// NewServerWithOptions creates a new MOO server with the supplied runtime options.
func NewServerWithOptions(dbPath string, listenerSpecs []listener.Spec, checkpointIntervalSec int, options config.Options) (*Server, error) {
	if len(listenerSpecs) == 0 {
		return nil, fmt.Errorf("no listeners configured")
	}
	if err := options.Validate(); err != nil {
		return nil, fmt.Errorf("invalid runtime options: %w", err)
	}
	dbPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	registry, err := builtins.NewRegistryFromDescriptors(options.Capabilities(), vm.Descriptors())
	if err != nil {
		return nil, fmt.Errorf("construct builtin registry: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())

	return &Server{
		dbPath:             dbPath,
		listenerSpecs:      append([]listener.Spec(nil), listenerSpecs...),
		connManager:        NewConnectionManager(int(listenerSpecs[0].Port)),
		checkpointInterval: time.Duration(checkpointIntervalSec) * time.Second,
		options:            options,
		registry:           registry,
		checkpointChan:     make(chan struct{}, 1),
		ctx:                ctx,
		cancel:             cancel,
	}, nil
}

// LoadDatabase loads the database from disk
func (s *Server) LoadDatabase() error {
	database, err := dbformat.LoadDatabase(s.dbPath)
	if err != nil {
		return fmt.Errorf("load database: %w", err)
	}
	database.LowerUnknownBuiltinCalls(s.registry.Compiler())

	s.store, err = database.NewStoreFromDatabase()
	if err != nil {
		return fmt.Errorf("construct store from database: %w", err)
	}
	s.store.SetConflictCensusTracking(s.options.ConflictCensus)
	s.loadedStore.Store(s.store)
	s.runtime = engine.NewRuntimeWithRegistry(s.store, s.options, s.registry)
	s.loadedRuntime.Store(s.runtime)
	s.input = NewInputProcessor(s.store, s.runtime)
	s.checkpointedConns = append([]dbformat.ActiveConnection(nil), database.ActiveConnections...)

	// Loading allocates several times what the store keeps. Collect it and
	// return the freed memory to the system now, once, instead of leaving the
	// process at its load-time size until the runtime releases it gradually.
	debug.FreeOSMemory()

	s.input.SetConnectionManager(s.connManager)
	s.runtime.SetPendingFinalizationSink(s.store.AppendPendingFinalizations)
	// Nothing is recycled before #0:server_started returns (see Start).
	s.runtime.HoldFinalizationUntilStarted()
	s.runtime.AdoptPendingFinalizations(s.store.TakePendingFinalizations())
	s.runtime.SetTaskLineSender(func(player types.ObjID, line string, diagnostic *metrics.Command) {
		if conn := s.connManager.GetConnection(player); conn != nil {
			_ = conn.(*Connection).sendCommandResponse(line, diagnostic)
		}
	})
	s.runtime.SetTracebackSender(func(player types.ObjID, result types.Result, diagnostic *metrics.Command) {
		lines := task.FormatTraceback(result.CallStack, result.ErrorMessage())
		conn := s.connManager.GetConnection(player)
		if conn == nil {
			slog.Error("traceback undeliverable (no connection)",
				slog.Int64("player", int64(player)),
				slog.String("error", types.NewErr(result.Error).String()),
				slog.String("traceback", strings.Join(lines, "\n")))
			return
		}
		for _, line := range lines {
			_ = conn.(*Connection).sendCommandResponse(line, diagnostic)
		}
	})
	s.runtime.SetTaskOutputFlusher(func(player types.ObjID, outputSuffix string) {
		if conn := s.connManager.GetConnection(player); conn != nil {
			_ = conn.Flush()
			if outputSuffix != "" {
				_ = conn.Send(outputSuffix)
			}
		}
	})

	// Wire the host capabilities the server provides onto the runtime's
	// builtin session (the session owns them; there is no global state).
	session := s.runtime.Session()
	if err := session.ConfigureWASM(s.options.WASMDirectory); err != nil {
		_ = session.Close()
		return fmt.Errorf("configure WASM builtins: %w", err)
	}
	host := session.Host()
	// Shutdown joins input workers before stopping the runtime. Cancel
	// outbound calls as soon as shutdown starts so inline requests can exit.
	outbound, cancelOutbound := context.WithCancel(host.RuntimeContext)
	stopOnServerShutdown := context.AfterFunc(s.ctx, cancelOutbound)
	context.AfterFunc(outbound, func() { stopOnServerShutdown() })
	host.RuntimeContext = outbound

	// Wire notify() builtin to connection manager
	host.ConnManager = s.connManager

	// Wire the force_input() builtin to the runtime.
	host.InputForcer = s.input
	host.ProcessStdin = builtins.NewProcessStdin(os.Stdin)

	// Like the Toast main loop, checkpoint requests run outside the requesting
	// activation. Its admission reservation and commit grant can then be released.
	host.Checkpoint = func() error { return s.requestCheckpoint() }
	host.DatabaseDiskSize = s.databaseDiskSize
	host.Shutdown = func(execution *builtins.Execution, message string, unclean bool) error {
		var ctx *task.Context
		var callerRoots []types.Value
		if execution != nil {
			ctx = execution.Context
			if !ctx.DeferredGC && execution.PendingFinalizations != nil {
				callerRoots = execution.PendingFinalizations()
			}
		}
		shutdownMessage := "Server shutdown"
		if ctx != nil {
			caller := fmt.Sprintf("#%d", ctx.Programmer)
			if name, errCode := s.store.DirectTxn().ObjectName(ctx.Programmer); errCode == types.E_NONE && name != "" {
				caller = name
			}
			shutdownMessage = "shutdown() called by " + caller
			if message != "" {
				shutdownMessage += ": " + message
			}
		} else if message != "" {
			shutdownMessage = message
		}
		panicMessage := message
		if panicMessage == "" {
			panicMessage = shutdownMessage
		}
		cancelOutbound()
		var ownsPanic bool
		if unclean {
			_, ownsPanic = s.beginPanic(panicMessage)
		}
		ready := s.runtime.BeginShutdownWithRoots(callerRoots)
		if unclean && !ownsPanic {
			return nil
		}
		shutdown := func() {
			<-ready
			if unclean {
				s.dumpPanic(panicMessage, beginEmergencyCheckpoint)
			} else {
				s.Shutdown(shutdownMessage)
			}
		}
		if ctx != nil && (ctx.DeferredGC || execution.Task != nil) {
			s.backgroundWG.Add(1)
			go func() {
				defer s.backgroundWG.Done()
				shutdown()
			}()
			return nil
		}
		shutdown()
		return nil
	}
	session.ConfigureHost(host)
	if err := host.Validate(); err != nil {
		return fmt.Errorf("configure builtin host: %w", err)
	}

	// Prime the server-options and protected-builtin caches from the database
	// before any verb runs, matching Toast's boot-time load_server_options() /
	// load_server_protect_function_flags(). The MOO may refresh these later by
	// calling load_server_options().
	s.runtime.Session().LoadServerOptionsFromStore(s.store)
	s.runtime.Session().LoadProtectedBuiltinsFromStore(s.store)

	s.runtime.LoadQueuedTasks(database.QueuedTasks)
	if err := s.runtime.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		s.runtime.Stop()
		return errors.Join(fmt.Errorf("restore suspended tasks: %w", err), s.runtime.Session().Close())
	}

	slog.Info("database loaded",
		slog.Int("version", database.Version),
		slog.Int("objects", len(database.Objects)))
	s.publishGauges()
	return nil
}

var (
	publishServerGauges sync.Once
	gaugedServer        atomic.Pointer[weak.Pointer[Server]]
)

func (s *Server) publishGauges() {
	// Point the entire process-wide gauge set at one server. An abandoned
	// load-only server can be collected even if no replacement is loaded.
	owner := weak.Make(s)
	gaugedServer.Store(&owner)
	publishServerGauges.Do(registerServerGauges)
}

func registerServerGauges() {
	publish := func(name string, read func(*Server) int64) {
		metrics.PublishGauge(name, func() int64 {
			if owner := gaugedServer.Load(); owner != nil {
				if s := owner.Value(); s != nil {
					return read(s)
				}
			}
			return 0
		})
	}
	publish("barn.tasks_live", func(s *Server) int64 { return s.Runtime().LiveTaskCount() })
	publish("barn.admission_active", func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Active) })
	publish("barn.admission_queued", func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Queued) })
	publish("barn.admission_service_ns", func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Service) })
	publish("barn.admission_gate_wait_ns", func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().GateWait) })
	publish("barn.admission_maintenance_ns", func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Maintenance) })
	publish("barn.admission_preempted", func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Preempted) })
	publish("barn.admission_preemptions", func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Preemptions) })
	publish("barn.connections_live", func(s *Server) int64 { return s.connManager.ConnectionCount() })
	// MVCC commit outcomes: a benchmark whose conflict retries rerun whole
	// commands otherwise looks like unexplained slowness.
	publish("barn.commit_attempts", func(s *Server) int64 { return int64(s.Store().CommitAttempts()) })
	publish("barn.commit_successes", func(s *Server) int64 { return int64(s.Store().CommitSuccesses()) })
	publish("barn.commit_conflicts", func(s *Server) int64 { return int64(s.Store().CommitConflicts()) })
	publish("barn.commit_retries", func(s *Server) int64 { return int64(s.Store().CommitRetries()) })
	publish("barn.commit_escalations", func(s *Server) int64 { return int64(s.Store().CommitEscalations()) })
	// What happened at reads of a hot property that found the snapshot stale.
	publish("barn.hot_read_renewals", func(s *Server) int64 { renewed, _, _ := s.Store().HotReadStats(); return int64(renewed) })
	publish("barn.hot_read_refusals", func(s *Server) int64 { _, refused, _ := s.Store().HotReadStats(); return int64(refused) })
	publish("barn.hot_read_declines", func(s *Server) int64 { _, _, declined := s.Store().HotReadStats(); return int64(declined) })
}

// GetStore returns the object store
func (s *Server) GetStore() *dbstore.Store {
	return s.store
}

// ReserveListeners binds the startup sockets before optional application
// endpoints can consume their ports. Call before Start; the returned release
// function also handles failures before Start takes ownership of shutdown.
func (s *Server) ReserveListeners() (func(), error) {
	if !s.listenersReserved {
		if err := s.connManager.BindListeners(s.listenerSpecs); err != nil {
			return nil, err
		}
		s.listenersReserved = true
	}
	return s.connManager.CloseListeners, nil
}

// Start starts the server
func (s *Server) Start() error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("server already running")
	}
	s.running = true
	if err := s.terminalErr; err != nil {
		s.mu.Unlock()
		return s.shutdownAfterPanic(err, false)
	}
	s.mu.Unlock()

	signals, stopSignals := listenSignals()
	defer stopSignals()

	// Bind listener sockets before server_started so MOO code can inspect
	// listeners(), but do not accept connections until the hook returns.
	if _, err := s.ReserveListeners(); err != nil {
		if s.lifecycle != nil {
			s.lifecycle.Failed()
		}
		s.cancel()
		s.connManager.CloseListeners()
		s.input.Stop()
		s.runtime.Stop()
		s.backgroundWG.Wait()
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		return errors.Join(fmt.Errorf("listen failed: %w", err), s.runtime.Session().Close())
	}

	for _, lines := range s.StartScripts {
		args := make([]types.Value, len(lines))
		for i, line := range lines {
			var clean strings.Builder
			for j := 0; j < len(line); j++ {
				if line[j] >= 0x20 && line[j] <= 0x7e {
					clean.WriteByte(line[j])
				}
			}
			args[i] = types.NewStr(clean.String())
		}
		result, err := s.runtime.RunServerVerbTask(0, "do_start_script", args, types.ObjNothing)
		if err != nil && !errors.Is(err, engine.ErrServerVerbNotFound) {
			slog.Warn("startup script failed", slog.Any("err", err))
		} else {
			slog.Info("startup script finished", slog.Any("flow", result.Flow))
		}
		if err := s.panicError(); err != nil {
			return s.shutdownAfterPanic(err, false)
		}
	}
	s.callCheckpointedConnectionHooks()
	if err := s.panicError(); err != nil {
		return s.shutdownAfterPanic(err, false)
	}

	// Call #0:server_started()
	if err := s.callServerStarted(); err != nil {
		slog.Warn("#0:server_started() failed", slog.Any("err", err))
	}
	s.runtime.ReleaseStartupFinalization()

	s.mu.Lock()
	if err := s.terminalErr; err != nil {
		s.mu.Unlock()
		return s.shutdownAfterPanic(err, false)
	}

	// Start dispatching tasks only now: Toast runs restored and newly queued
	// tasks from its main loop, after start scripts, checkpointed-connection
	// hooks and #0:server_started have returned.
	s.input.Start()

	// Start listening for connections
	if s.lifecycle != nil {
		s.lifecycle.Ready()
	}
	s.mu.Unlock()
	s.connManager.StartAccepting()

	s.backgroundWG.Add(1)
	go func() {
		defer s.backgroundWG.Done()
		s.checkpointLoop()
	}()

	// Main loop
	return s.mainLoop(signals)
}

// mainLoop is the main server loop
func (s *Server) mainLoop(signals <-chan os.Signal) error {
	for {
		select {
		case <-s.ctx.Done():
			return s.shutdown()
		case <-s.checkpointChan:
			if err := s.panicError(); err != nil {
				return s.shutdownAfterPanic(err, true)
			}
			if err := s.checkpoint(); err != nil {
				slog.Error("checkpoint failed", slog.Any("err", err))
			}
		case sig := <-signals:
			if err := s.panicError(); err != nil {
				return s.shutdownAfterPanic(err, true)
			}
			if err := s.handleOSSignal(sig); err != nil {
				if errors.Is(err, ErrPanicShutdown) {
					return s.shutdownAfterPanic(err, true)
				}
				return err
			}
		}
	}
}

// checkpointLoop runs periodic checkpoints
func (s *Server) checkpointLoop() {
	if s.checkpointInterval <= 0 {
		return // Checkpointing disabled
	}
	ticker := time.NewTicker(s.checkpointInterval)
	defer ticker.Stop()
	s.nextCheckpointNano.Store(time.Now().Add(s.checkpointInterval).UnixNano())

	for {
		select {
		case <-ticker.C:
			s.nextCheckpointNano.Store(time.Now().Add(s.checkpointInterval).UnixNano())
			if err := s.requestCheckpoint(); err != nil {
				return
			}
		case <-s.ctx.Done():
			return
		}
	}
}

func (s *Server) requestCheckpoint() error {
	select {
	case <-s.ctx.Done():
		return s.ctx.Err()
	default:
	}

	select {
	case s.checkpointChan <- struct{}{}:
	default:
	}
	return nil
}

// checkpoint saves the database to disk
func (s *Server) checkpoint() error {
	return s.checkpointWith(beginOrdinaryCheckpoint, true, checkpointRunning)
}

type checkpointStage interface {
	Capture(*dbstore.Store, []task.Snapshot, []task.Snapshot, []dbformat.ActiveConnection) error
	Serialize() error
	Publish() error
	Close() error
}

type checkpointFactory func(string) (checkpointStage, error)

type checkpointMode uint8

const (
	checkpointRunning checkpointMode = iota
	checkpointTerminal
)

func beginOrdinaryCheckpoint(path string) (checkpointStage, error) {
	return dbformat.BeginCheckpoint(path)
}

func beginEmergencyCheckpoint(path string) (checkpointStage, error) {
	return dbformat.BeginPanicCheckpoint(path)
}

func (s *Server) checkpointWith(begin checkpointFactory, ordinary bool, mode checkpointMode) error {
	slog.Info("checkpoint started")

	// Call #0:checkpoint_started()
	if err := s.callCheckpointStarted(); err != nil {
		slog.Warn("#0:checkpoint_started() failed", slog.Any("err", err))
	}

	start := time.Now()

	if err := s.dumpCheckpoint(begin, ordinary, mode); err != nil {
		_ = s.callCheckpointFinished(false)
		return err
	}

	// Call #0:checkpoint_finished(success)
	if err := s.callCheckpointFinished(true); err != nil {
		slog.Warn("#0:checkpoint_finished() failed", slog.Any("err", err))
	}

	elapsed := time.Since(start)
	metrics.Checkpoints.Add(1)
	metrics.CheckpointLastMs.Set(elapsed.Milliseconds())

	slog.Info("checkpoint complete", slog.Int64("duration_ms", elapsed.Milliseconds()))
	return nil
}

// dumpCheckpoint writes a consistent snapshot without invoking checkpoint hooks.
// Signal shutdown, like MOO server database shutdown, only dumps current state.
func (s *Server) dumpCheckpoint(begin checkpointFactory, ordinary bool, mode checkpointMode) (resultErr error) {
	if ordinary {
		// A dump attempt makes ordinary output eligible even when staging fails.
		// Panic dumps use a separate namespace and do not change this.
		s.ordinaryDumpStarted.Store(true)
	}
	checkpoint, err := begin(s.dbPath)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, checkpoint.Close()) }()
	if err := s.runtime.WithCheckpointBarrier(func() error {
		queuedTasks, suspendedTasks := s.runtime.TaskSnapshots()
		activeConnections := s.connManager.CheckpointConnections()
		if err := checkpoint.Capture(s.store, queuedTasks, suspendedTasks, activeConnections); err != nil {
			return err
		}
		if mode == checkpointTerminal {
			// Closing input does not stop already dispatched background tasks.
			// Keep terminal snapshots protected until durable publication finishes.
			if err := checkpoint.Serialize(); err != nil {
				return err
			}
			return checkpoint.Publish()
		}
		return nil
	}); err != nil {
		return err
	}
	if mode == checkpointRunning {
		if err := checkpoint.Serialize(); err != nil {
			return err
		}
		return checkpoint.Publish()
	}
	return nil
}

// Shutdown initiates graceful shutdown.
func (s *Server) Shutdown(message string) {
	s.mu.Lock()
	// A live context also belongs to a server that has not entered Start yet.
	// Retain its shutdown request; only an already stopped server is a no-op.
	if s.terminalErr != nil || (!s.running && s.ctx.Err() != nil) {
		s.mu.Unlock()
		return
	}
	s.shutdownMessage = message
	if s.lifecycle != nil {
		s.lifecycle.Draining()
	}
	s.mu.Unlock()

	slog.Info("initiating shutdown", slog.String("message", message))
	s.cancel()
}

// shutdown performs the actual shutdown sequence
func (s *Server) shutdown() error {
	return s.shutdownWithCheckpoint(beginOrdinaryCheckpoint)
}

func (s *Server) shutdownWithCheckpoint(begin checkpointFactory) error {
	s.mu.Lock()
	if err := s.terminalErr; err != nil {
		s.mu.Unlock()
		return s.shutdownAfterPanic(err, true)
	}
	message := s.shutdownMessage
	signalShutdown := s.signalShutdown
	s.mu.Unlock()
	slog.Info("shutting down")
	if message == "" {
		message = "Server shutdown"
	}
	slog.Info("SHUTDOWN: " + message)

	// Call #0:shutdown_started()
	if err := s.callShutdownStarted(message); err != nil {
		slog.Warn("#0:shutdown_started() failed", slog.Any("err", err))
	}
	if err := s.panicError(); err != nil {
		return s.shutdownAfterPanic(err, true)
	}

	s.stopInput(message, true)
	if err := s.panicError(); err != nil {
		return s.shutdownAfterPanic(err, false)
	}

	// Final checkpoint (unless checkpointing was explicitly disabled)
	if s.checkpointInterval > 0 || signalShutdown {
		var err error
		if signalShutdown {
			err = s.dumpCheckpoint(begin, true, checkpointTerminal)
		} else {
			err = s.checkpointWith(begin, true, checkpointTerminal)
		}
		if err != nil {
			slog.Error("final checkpoint failed", slog.Any("err", err))
		}
	} else {
		slog.Info("final checkpoint skipped (checkpointing disabled)")
	}
	if err := s.panicError(); err != nil {
		return s.shutdownAfterPanic(err, false)
	}

	s.finishShutdown()
	if s.lifecycle != nil {
		s.lifecycle.Stopped()
	}

	slog.Info("shutdown complete")
	return nil
}

func (s *Server) shutdownAfterPanic(err error, inputStarted bool) error {
	<-s.panicDone
	s.stopInput("server panic", inputStarted)
	s.finishShutdown()
	return err
}

func (s *Server) stopInput(message string, started bool) {
	if !started {
		// Before Start, no input consumer can acknowledge connection events.
		s.input.Stop()
	}
	s.connManager.CloseListeners()
	s.connManager.CloseConnections(message)
	if started {
		s.input.Stop()
	}
}

func (s *Server) finishShutdown() {
	s.runtime.Stop()
	s.backgroundWG.Wait()
	if err := s.runtime.Session().Close(); err != nil {
		slog.Warn("closing builtin session", slog.Any("err", err))
	}

	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
}

// Panic performs emergency shutdown
func (s *Server) Panic(message string) error {
	return s.panicWithCheckpoint(message, beginEmergencyCheckpoint)
}

func (s *Server) panicWithCheckpoint(message string, begin checkpointFactory) error {
	err, owner := s.beginPanic(message)
	if owner {
		s.dumpPanic(message, begin)
	}
	return err
}

func (s *Server) panicError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminalErr
}

// Publish the error before any wait for MOO execution or checkpoint I/O so
// the lifecycle owner uses panic teardown even if graceful shutdown races it.
func (s *Server) beginPanic(message string) (error, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminalErr != nil {
		return s.terminalErr, false
	}
	s.terminalErr = fmt.Errorf("%w: %s", ErrPanicShutdown, message)
	s.panicDone = make(chan struct{})
	if s.lifecycle != nil {
		s.lifecycle.Draining()
	}
	return s.terminalErr, true
}

func (s *Server) dumpPanic(message string, begin checkpointFactory) {
	defer close(s.panicDone)
	// The Go stack is the only record of where the server actually tripped;
	// the message alone says that it died, not why.
	slog.Error("PANIC: "+message,
		slog.String("panic", message),
		slog.String("go_stack", string(debug.Stack())))

	// Attempt emergency database dump
	if err := s.dumpCheckpoint(begin, false, checkpointTerminal); err != nil {
		slog.Error("emergency dump failed", slog.Any("err", err))
	} else {
		slog.Info("emergency dump written", slog.String("path", s.dbPath+".new.PANIC"))
	}

	if s.lifecycle != nil {
		s.lifecycle.Failed()
	}
	s.cancel()
}

// callCheckpointedConnectionHooks reports connections present at checkpoint
// time as disconnected before the server_started hook runs.
func (s *Server) callCheckpointedConnectionHooks() {
	for _, connection := range s.checkpointedConns {
		s.input.callUserHook(connection.Listener, "user_disconnected", connection.Player)
		if s.panicError() != nil {
			break
		}
	}
	s.checkpointedConns = nil
}

// callServerStarted calls #0:server_started()
func (s *Server) callServerStarted() error {
	_, err := s.runtime.RunServerVerbTask(0, "server_started", nil, types.ObjNothing)
	if errors.Is(err, engine.ErrServerVerbNotFound) {
		return nil
	}
	return err
}

// callCheckpointStarted calls #0:checkpoint_started()
func (s *Server) callCheckpointStarted() error {
	_, err := s.runtime.RunServerVerbTask(0, "checkpoint_started", nil, types.ObjNothing)
	if errors.Is(err, engine.ErrServerVerbNotFound) {
		return nil
	}
	return err
}

// callCheckpointFinished calls #0:checkpoint_finished(success)
func (s *Server) callCheckpointFinished(success bool) error {
	_, err := s.runtime.RunServerVerbTask(0, "checkpoint_finished", []types.Value{types.NewInt(boolToInt(success))}, types.ObjNothing)
	if errors.Is(err, engine.ErrServerVerbNotFound) {
		return nil
	}
	return err
}

// callShutdownStarted calls #0:shutdown_started(message)
func (s *Server) callShutdownStarted(message string) error {
	if !s.store.HasLocalVerb(0, "shutdown_started") {
		return nil
	}
	_, err := s.runtime.RunServerVerbTask(0, "shutdown_started", []types.Value{types.NewStr(message)}, 0)
	return err
}

func boolToInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
