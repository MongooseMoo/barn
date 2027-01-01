package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/db/commitlog"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/internal/flightrecorder"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
	"github.com/coder/websocket"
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
	savedText           dbformat.SavedText // used only while a checkpoint holds the output path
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
	metrics             Recorder
	reopenLog           func() error
	arriving            handover     // what the process this one replaces sent; empty otherwise
	predecessor         *upgradeLink // that process; nil without an upgrade
	successors          chan *net.UnixConn
	commitLog           *commitlog.Log // nil unless COMMIT_LOG is on
	saveAtStart         bool           // write a checkpoint before anything runs
	damagedLog          []int64        // commitlog.Recovered.Damaged until that is published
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

type Recorder interface {
	engine.Recorder
	ConnectionAccepted(metrics.Protocol)
	CheckpointFinished(start, end time.Time, ok bool)
}

// SetMetrics binds a recorder before loading the database or serving players.
func (s *Server) SetMetrics(recorder Recorder) {
	s.metrics = recorder
	s.connManager.metrics = recorder
}

func (s *Server) TaskCounts() metrics.TaskCounts {
	if runtime := s.Runtime(); runtime != nil {
		return runtime.TaskCounts()
	}
	return metrics.TaskCounts{}
}

func (s *Server) ConnectionCounts() (open, players int) {
	return s.connManager.connectionCounts()
}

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
	connManager := NewConnectionManager(int(listenerSpecs[0].Port))
	connManager.loopbackListeners = options.LoopbackListeners
	if options.WebSocketCompression {
		connManager.websocketCompression = websocket.CompressionContextTakeover
	}

	return &Server{
		dbPath:             dbPath,
		listenerSpecs:      append([]listener.Spec(nil), listenerSpecs...),
		connManager:        connManager,
		checkpointInterval: time.Duration(checkpointIntervalSec) * time.Second,
		options:            options,
		registry:           registry,
		checkpointChan:     make(chan struct{}, 1),
		successors:         make(chan *net.UnixConn),
		ctx:                ctx,
		cancel:             cancel,
	}, nil
}

// LoadDatabase loads the database from disk
func (s *Server) LoadDatabase() error {
	database, err := dbformat.LoadDatabase(s.DatabaseFile())
	if err != nil {
		return fmt.Errorf("load database: %w", err)
	}
	if err := s.recoverChanges(database); err != nil {
		return err
	}
	database.LowerUnknownBuiltinCalls(s.registry.Compiler())

	s.store, err = database.NewStoreFromDatabase()
	if err != nil {
		return fmt.Errorf("construct store from database: %w", err)
	}
	s.store.SetConflictCensusTracking(s.options.ConflictCensus)
	s.loadedStore.Store(s.store)
	s.runtime = engine.NewRuntimeWithRegistry(s.store, s.options, s.registry)
	s.runtime.SetMetrics(s.metrics)
	s.loadedRuntime.Store(s.runtime)
	s.input = NewInputProcessor(s.store, s.runtime)
	s.checkpointedConns = append([]dbformat.ActiveConnection(nil), database.ActiveConnections...)
	if err := s.startCommitLog(); err != nil {
		return err
	}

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
			shutdownMessage = "shutdown() called by " + objectLabel(s.store, ctx.Programmer)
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

	if s.predecessor == nil {
		setSystemIntegerLimits(s.store)
	}

	// Prime the server-options and protected-builtin caches from the database
	// before any verb runs, matching Toast's boot-time load_server_options() /
	// load_server_protect_function_flags(). The MOO may refresh these later by
	// calling load_server_options().
	s.runtime.Session().LoadServerOptionsFromStore(s.store)

	if s.predecessor != nil {
		s.runtime.StartAfterTask(s.arriving.LastTask)
	}
	s.runtime.LoadQueuedTasks(database.QueuedTasks)
	engine.KeepReading(database.SuspendedTasks, s.arriving.Reading)
	if err := s.runtime.LoadSuspendedTasks(database.SuspendedTasks); err != nil {
		s.runtime.Stop()
		return errors.Join(fmt.Errorf("restore suspended tasks: %w", err), s.runtime.Session().Close())
	}
	if s.predecessor != nil {
		// The running server still has these tasks, so it had better go on.
		if lost := s.runtime.Unrestored(database.QueuedTasks, database.SuspendedTasks); len(lost) > 0 {
			s.runtime.Stop()
			return errors.Join(fmt.Errorf("tasks %v could not be restored", lost), s.runtime.Session().Close())
		}
	}

	slog.Info("database loaded",
		slog.Int("version", database.Version),
		slog.Int("objects", len(database.Objects)))
	return nil
}

// setSystemIntegerLimits gives #0.maxint and #0.minint, when the database has
// them, the limits of this server's integers. Toast's least integer constant is
// one above the least 64-bit value (set_system_object_integer_limits, server.cc).
func setSystemIntegerLimits(store *dbstore.Store) {
	tx := store.DirectTxn()
	for name, limit := range map[string]int64{"maxint": math.MaxInt64, "minint": -math.MaxInt64} {
		if _, errCode := tx.FindProperty(0, name); errCode != types.E_NONE {
			continue
		}
		if errCode := tx.SetPropertyValue(0, name, types.NewInt(limit)); errCode != types.E_NONE {
			slog.Error("integer limit not set", slog.String("property", "#0."+name), slog.String("error", types.NewErr(errCode).String()))
		}
	}
}

// objectLabel names an object in a server message: "Name (#N)", or "#N" when
// the object is gone (object_name, server.cc).
func objectLabel(store *dbstore.Store, id types.ObjID) string {
	name, errCode := store.DirectTxn().ObjectName(id)
	if errCode != types.E_NONE {
		return fmt.Sprintf("#%d", id)
	}
	return fmt.Sprintf("%s (#%d)", name, id)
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
		// In an upgrade there may be nothing to bind.
		if own := s.ownListeners(); len(own) > 0 || s.predecessor == nil {
			if err := s.connManager.BindListeners(own); err != nil {
				return nil, err
			}
		}
		s.listenersReserved = true
	}
	return func() {
		s.connManager.CloseListeners()
		if s.predecessor != nil {
			s.predecessor.close()
		}
	}, nil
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
		return s.abandonStart(fmt.Errorf("listen failed: %w", err))
	}

	// In an upgrade nothing has happened as far as the world can tell: no
	// scripts and no #0:server_started.
	if s.predecessor != nil {
		start, err := s.takePlace()
		if err != nil {
			return s.abandonStart(fmt.Errorf("upgrade: %w", err))
		}
		return s.run(signals, start)
	}
	if err := s.saveFirst(); err != nil {
		return s.abandonStart(err)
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
	return s.run(signals, func() {})
}

// abandonStart ends a server that has not run anything.
func (s *Server) abandonStart(err error) error {
	if s.lifecycle != nil {
		s.lifecycle.Failed()
	}
	s.cancel()
	s.connManager.CloseListeners()
	s.input.Stop()
	s.runtime.Stop()
	s.backgroundWG.Wait()
	s.stopCommitLog()
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
	return errors.Join(err, s.runtime.Session().Close())
}

// run runs the world until the server stops. started is called once input is
// processed.
func (s *Server) run(signals <-chan os.Signal, started func()) error {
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
	started()
	if s.saveAtStart { // an upgrade
		s.saveAtStart = false
		_ = s.requestCheckpoint()
	}

	// Start listening for connections
	if s.lifecycle != nil {
		s.lifecycle.Ready()
	}
	s.mu.Unlock()
	s.connManager.StartAccepting()

	s.awaitSuccessors()
	if s.predecessor == nil { // which has spoken for this process
		if err := notifyReady(); err != nil {
			slog.Warn("could not tell the supervisor that the server is ready", slog.Any("err", err))
		}
	}

	// Main loop
	return s.mainLoop(signals)
}

// mainLoop is the main server loop
func (s *Server) mainLoop(signals <-chan os.Signal) error {
	checkpointTimer := time.NewTimer(math.MaxInt64)
	defer checkpointTimer.Stop()
	s.armCheckpointTimer(checkpointTimer)
	for {
		select {
		case <-s.ctx.Done():
			return s.shutdown()
		case <-checkpointTimer.C:
			_ = s.requestCheckpoint()
		case <-s.checkpointChan:
			if err := s.panicError(); err != nil {
				return s.shutdownAfterPanic(err, true)
			}
			_ = s.checkpoint() // The error is logged before the completion hook.
			s.armCheckpointTimer(checkpointTimer)
		case conn := <-s.successors:
			if err := s.panicError(); err != nil {
				_ = conn.Close()
				return s.shutdownAfterPanic(err, true)
			}
			if s.upgradeTo(conn) {
				s.stopAfterUpgrade()
				return nil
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

// nextCheckpointInterval is Toast's set_checkpoint_timer: it reads
// $server_options.dump_interval each time the timer is set, and a value below a
// minute means an hour. Without the option --checkpoint-interval counts.
func (s *Server) nextCheckpointInterval() time.Duration {
	const shortest, hour = 60, 3600
	value, ok := getServerOption(s.store.DirectTxn(), 0, "dump_interval")
	if !ok || value.Type() != types.TYPE_INT {
		return s.checkpointInterval
	}
	seconds := value.Int()
	if seconds < shortest || seconds > int64(math.MaxInt64/time.Second) {
		seconds = hour
	}
	return time.Duration(seconds) * time.Second
}

// armCheckpointTimer starts the wait for the next periodic checkpoint anew. It
// does nothing when --checkpoint-interval 0 has turned these checkpoints off.
func (s *Server) armCheckpointTimer(timer *time.Timer) {
	if s.checkpointInterval <= 0 {
		return
	}
	interval := s.nextCheckpointInterval()
	timer.Reset(interval)
	s.nextCheckpointNano.Store(time.Now().Add(interval).UnixNano())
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
	return s.checkpointWith(s.beginOrdinaryCheckpoint, true, checkpointRunning)
}

type checkpointStage interface {
	Capture(*dbstore.Store, []task.Snapshot, []task.Snapshot, []dbformat.ActiveConnection, ...types.Value) error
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

func (s *Server) beginOrdinaryCheckpoint(path string) (checkpointStage, error) {
	checkpoint, err := dbformat.BeginCheckpoint(path)
	if err != nil {
		return nil, err
	}
	checkpoint.Reuse(&s.savedText)
	return checkpoint, nil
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
		// Other tasks can observe the hook's effects immediately. Make the
		// diagnostic available before the hook reports failure to the world.
		if mode == checkpointRunning {
			slog.Error("checkpoint failed", slog.Any("err", err))
		} else {
			slog.Error("final checkpoint failed", slog.Any("err", err))
		}
		_ = s.callCheckpointFinished(false)
		flightrecorder.Checkpoint(time.Since(start))
		return err
	}

	// Call #0:checkpoint_finished(success)
	if err := s.callCheckpointFinished(true); err != nil {
		slog.Warn("#0:checkpoint_finished() failed", slog.Any("err", err))
	}

	elapsed := time.Since(start)

	slog.Info("checkpoint complete", slog.Int64("duration_ms", elapsed.Milliseconds()))
	flightrecorder.Checkpoint(elapsed)
	return nil
}

// dumpRetryInterval is how long a shutdown or panic dump waits after the file
// system refused to take it.
var dumpRetryInterval = 60 * time.Second

// dumpCheckpoint writes a consistent snapshot without invoking checkpoint hooks.
// Signal shutdown, like MOO server database shutdown, only dumps current state.
func (s *Server) dumpCheckpoint(begin checkpointFactory, ordinary bool, mode checkpointMode) (resultErr error) {
	published := false
	if s.metrics != nil {
		started := time.Now()
		defer func() { s.metrics.CheckpointFinished(started, time.Now(), published && resultErr == nil) }()
	}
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
	var rotation *commitlog.Rotation
	if err := s.runtime.WithCheckpointBarrier(func() error {
		if ordinary && mode == checkpointRunning {
			if rotation, err = s.rotateLog(); err != nil {
				return err
			}
		}
		capture := func() error {
			queuedTasks, suspendedTasks := s.runtime.TaskSnapshots()
			activeConnections := append(slices.Clone(s.checkpointedConns), s.connManager.CheckpointConnections()...)
			return checkpoint.Capture(s.store, queuedTasks, suspendedTasks, activeConnections, s.runtime.PendingFinalizations()...)
		}
		if mode == checkpointTerminal {
			// Closing input does not stop already dispatched background tasks.
			// Keep terminal snapshots protected until durable publication finishes.
			write := func() error {
				if err := capture(); err != nil {
					return err
				}
				if err := checkpoint.Serialize(); err != nil {
					return err
				}
				return checkpoint.Publish()
			}
			// Nothing can save the world once the process is gone, so wait and
			// try again as Toast does (db_file.cc dump_database).
			err := write()
			for refused := (*dbformat.WriteError)(nil); errors.As(err, &refused); {
				slog.Error("Trying to dump database", slog.Any("err", err))
				_ = checkpoint.Close()
				for err != nil {
					slog.Error(fmt.Sprintf("Waiting %d seconds and retrying dump ...", int(dumpRetryInterval.Seconds())))
					time.Sleep(dumpRetryInterval)
					var next checkpointStage
					if next, err = begin(s.dbPath); err != nil {
						slog.Error("Opening temporary dump file", slog.Any("err", err))
					} else {
						checkpoint = next
					}
				}
				err = write()
			}
			if err != nil {
				return err
			}
			if ordinary && s.commitLog != nil {
				s.discardCommitLog()
			}
			return nil
		}
		return capture()
	}); err != nil {
		return err
	}
	if mode == checkpointRunning {
		if err := checkpoint.Serialize(); err != nil {
			return err
		}
		if err := s.publishLogged(checkpoint, rotation); err != nil {
			return err
		}
	}
	published = true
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
	return s.shutdownWithCheckpoint(s.beginOrdinaryCheckpoint)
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
		if signalShutdown {
			start := time.Now()
			err := s.dumpCheckpoint(begin, true, checkpointTerminal)
			flightrecorder.Checkpoint(time.Since(start))
			if err != nil {
				slog.Error("final checkpoint failed", slog.Any("err", err))
			}
		} else {
			_ = s.checkpointWith(begin, true, checkpointTerminal)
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
	s.stopCommitLog()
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
	slog.Info("PANIC-DUMPING")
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
	for i, connection := range s.checkpointedConns {
		s.input.callUserHook(connection.Listener, "user_disconnected", connection.Player)
		s.recordCheckpointedConnection(i, connection, true)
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
