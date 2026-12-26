package app

import (
	"context"
	"errors"
	"expvar"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/buildinfo"
	"github.com/MongooseMoo/barn/internal/dbtool"
	"github.com/MongooseMoo/barn/internal/flightrecorder"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/logging"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/profile"
	"github.com/MongooseMoo/barn/server"
	"github.com/MongooseMoo/barn/trace"
)

// logLevelHandler reads and sets the log level of the running server, so that a
// server can be turned up to debug while it misbehaves and turned back down
// afterwards — without a restart, which would destroy the state you wanted to
// look at. This lives on the admin endpoint rather than in a MOO builtin because
// Barn's MOO surface is ToastStunt's, and Toast has no such function.
//
//	curl localhost:PORT/debug/loglevel
//	curl -X POST 'localhost:PORT/debug/loglevel?level=debug'
func logLevelHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		want := r.URL.Query().Get("level")
		level, err := logging.ParseLevel(want)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		was := logging.LevelName()
		logging.Level.Set(level)
		slog.Warn("log level changed",
			slog.String("from", was),
			slog.String("to", logging.LevelName()))
	}
	fmt.Fprintln(w, logging.LevelName())
}

// startDebugEndpoint serves pprof and expvar on a local address. The default
// port is ephemeral so that several servers (the conformance runner starts them
// in parallel) never collide; the address that was actually bound is logged, and
// that log line is how you find it.
//
// The handlers are registered explicitly rather than by importing net/http/pprof
// for its side effects, because that only populates http.DefaultServeMux — and
// exposing pprof on a mux the rest of the program might serve publicly is how it
// ends up on the open internet.
//
// store returns the loaded store, or nil before the load; the conflict census
// route reads it.
func debugMux(store func() *dbstore.Store, gauges func() (map[string]int64, bool)) *http.ServeMux {
	mux := http.NewServeMux()
	if gauges == nil {
		mux.Handle("/debug/vars", expvar.Handler())
	} else {
		mux.HandleFunc("/debug/vars", func(w http.ResponseWriter, _ *http.Request) {
			var values expvar.Map
			values.Init()
			local, loaded := gauges()
			expvar.Do(func(entry expvar.KeyValue) {
				if _, owned := local[entry.Key]; !owned {
					values.Set(entry.Key, entry.Value)
				}
			})
			if loaded {
				for name, value := range local {
					values.Set(name, expvar.Func(func() any { return value }))
				}
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = io.WriteString(w, values.String())
		})
	}
	mux.HandleFunc("/debug/loglevel", logLevelHandler)
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", flightrecorder.TrackCPUProfile(pprof.Profile))
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	mux.HandleFunc("/debug/pprof/moo", mooProfileHandler)
	mux.HandleFunc("/debug/conflict-census", conflictCensusHandler(store))
	mux.HandleFunc("GET /debug/flightrecorder", flightrecorder.ServeHTTP)

	return mux
}

func BuildListenerSpecs(port int, listenFlags []string, portProvided bool) ([]listener.Spec, error) {
	if len(listenFlags) == 0 {
		return listener.DefaultSpecs(port), nil
	}
	if portProvided {
		return nil, fmt.Errorf("cannot combine --port with --listen")
	}

	listenerSpecs := make([]listener.Spec, 0, len(listenFlags))
	for _, raw := range listenFlags {
		spec, err := listener.ParseSpec(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid --listen value: %w", err)
		}
		listenerSpecs = append(listenerSpecs, spec)
	}
	return listenerSpecs, nil
}

func formatListenerSpecs(specs []listener.Spec) string {
	parts := make([]string, 0, len(specs))
	for _, spec := range specs {
		endpoint := url.URL{
			Scheme: string(spec.Protocol),
			Host:   net.JoinHostPort(spec.Interface, strconv.FormatInt(spec.Port, 10)),
		}
		parts = append(parts, endpoint.String()+spec.Path)
	}
	return strings.Join(parts, ", ")
}

func gitImplementationRef() string {
	// Optional provenance must not indefinitely delay loading or listening.
	// Both commands consume this one budget, including time spent reading HEAD.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return gitRef(ctx)
}

// gitRef names the checked-out commit and whether tracked files differ from it.
// What it cannot learn before ctx ends is "unknown".
func gitRef(ctx context.Context) string {
	commit, err := gitOutput(ctx, "rev-parse", "HEAD")
	if err != nil || !validGitCommit(commit) {
		return "unknown tracked_dirty=unknown"
	}
	dirty := "unknown"
	cmd := exec.CommandContext(ctx, "git", "diff", "--quiet", "--")
	cmd.WaitDelay = 100 * time.Millisecond
	err = cmd.Run()
	if ctx.Err() == nil {
		if err == nil {
			dirty = "false"
		} else {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
				dirty = "true"
			}
		}
	}
	return fmt.Sprintf("%s tracked_dirty=%s", commit, dirty)
}

func gitOutput(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	// A child can exit while a descendant still holds its output pipe open.
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func validGitCommit(commit string) bool {
	if len(commit) != 40 && len(commit) != 64 {
		return false
	}
	for i := range len(commit) {
		c := commit[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func printProfiles(out, errOut io.Writer, registry profile.Registry) {
	for _, entry := range registry.SortedProfiles() {
		fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s\n",
			entry.ProfileID,
			entry.Implementation,
			entry.RuntimeOS,
			entry.DatabaseFixture,
			entry.SupportStatus)
	}
}

// Config describes one Barn invocation independently of command-line parsing.
type Config struct {
	// AfterLoad lets an embedded caller prepare a disposable world before startup.
	AfterLoad                                                                  func(*server.Server) error
	DatabasePath                                                               string
	WASMDirectory                                                              string
	Port                                                                       int
	Listen                                                                     []string
	PortProvided                                                               bool
	ConfigPath, ProfileID, ProfileManifest, ProfileRegistry                    string
	ListProfiles                                                               bool
	LogLevel, LogDir, DebugAddr, OperatorAddr                                  string
	ReopenLog                                                                  func() error
	FlightRecorderEnabled                                                      bool
	ReplayCapture                                                              bool
	FlightRecorder                                                             flightrecorder.Config
	TraceEnabled                                                               bool
	TraceFilter                                                                string
	VerbCode, ListVerbs, ObjectInfo, Eval, DumpObjectRaw, VerbLookup, Ancestry string
	GrepVerbs                                                                  string
	ToastBuiltins                                                              string
	EvalFile                                                                   string
	StartLine, StartScript                                                     *string
	StartScriptFirst                                                           bool
	DumpPath, OfflineRun                                                       string
	OfflineCheckpoint, OmitSuspended, ToastLoadable, RecoverCheckpoint         bool
	MemoryReport                                                               bool
	MemoryProfile                                                              string
	CheckpointInterval                                                         int
	PromoteNumbers                                                             bool
	OutboundProvided, NoOutboundProvided, Outbound, NoOutbound                 bool
	LoopbackListeners                                                          bool
}

func defaultRegistry(executable string) string {
	const path = "profiles/barn/profiles.json"
	packaged := filepath.Join(filepath.Dir(executable), path)
	if _, err := os.Stat(packaged); err == nil {
		return packaged
	}
	return path // Development builds run from the checkout.
}

func DefaultConfig() Config {
	executable, _ := os.Executable()
	return Config{DatabasePath: "Test.db", Port: 7777, ProfileRegistry: defaultRegistry(executable), LogLevel: "info", LogDir: "logs", DebugAddr: "127.0.0.1:0", OperatorAddr: "127.0.0.1:0", CheckpointInterval: 3600, FlightRecorder: flightrecorder.DefaultConfig()}
}

// Run executes a configured Barn invocation. It never terminates the process;
// all application failures are returned to the caller.
func Run(ctx context.Context, cfg Config, out, errOut io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	if errOut == nil {
		errOut = io.Discard
	}
	if cfg.FlightRecorderEnabled {
		cfg.FlightRecorder.Directory = cfg.LogDir
		recorder, err := flightrecorder.Start(cfg.FlightRecorder)
		if err != nil {
			return err
		}
		defer recorder.Stop()
	}
	if cfg.ListProfiles {
		registry, err := profile.LoadRegistry(cfg.ProfileRegistry)
		if err != nil {
			return fmt.Errorf("load profile registry: %w", err)
		}
		printProfiles(out, errOut, registry)
		return nil
	}
	options := config.DefaultOptions()
	if cfg.ConfigPath != "" {
		loaded, err := config.LoadFile(cfg.ConfigPath)
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		options = loaded
	}
	if cfg.OutboundProvided && cfg.NoOutboundProvided {
		return errors.New("cannot combine --outbound and --no-outbound")
	}
	if cfg.OutboundProvided && cfg.Outbound {
		options.OutboundNetwork = true
	}
	if cfg.NoOutboundProvided && cfg.NoOutbound {
		options.OutboundNetwork = false
	}
	options.LoopbackListeners = cfg.LoopbackListeners
	if cfg.PromoteNumbers {
		options.PromoteNumbers = true
	}
	if cfg.WASMDirectory != "" {
		options.WASMDirectory = cfg.WASMDirectory
	}
	if err := options.Validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}
	if cfg.ProfileManifest != "" && cfg.ProfileID == "" {
		return errors.New("--profile-id is required with --profile-manifest")
	}
	if cfg.ProfileID != "" && cfg.ConfigPath == "" {
		return errors.New("--config is required with --profile-id")
	}
	if cfg.DumpPath != "" {
		return dbtool.DumpDatabase(cfg.DatabasePath, cfg.DumpPath)
	}
	if cfg.OfflineCheckpoint {
		return dbtool.WriteOfflineCheckpoint(out, cfg.DatabasePath, options, cfg.OmitSuspended, cfg.ToastLoadable, cfg.OfflineRun)
	}
	if cfg.RecoverCheckpoint {
		if err := format.RecoverCheckpoint(cfg.DatabasePath); err != nil {
			return err
		}
		_, err := os.Stat(cfg.DatabasePath)
		return err
	}
	if cfg.MemoryReport {
		return dbtool.MemoryReport(out, cfg.DatabasePath, cfg.MemoryProfile)
	}
	if cfg.VerbCode != "" || cfg.ListVerbs != "" || cfg.ObjectInfo != "" || cfg.Eval != "" || cfg.EvalFile != "" || cfg.DumpObjectRaw != "" || cfg.VerbLookup != "" || cfg.Ancestry != "" || cfg.GrepVerbs != "" || cfg.ToastBuiltins != "" {
		store, err := dbtool.LoadStore(cfg.DatabasePath, options)
		if err != nil {
			return err
		}
		// As the server does after loading: return what the load allocated
		// and no longer needs, so barn eval 'memory_usage()' reports what a
		// started server holds.
		debug.FreeOSMemory()
		// Inspection helpers retain the established textual contracts.
		if cfg.VerbCode != "" {
			err := dbtool.DumpVerbCode(out, errOut, store, cfg.VerbCode)
			if err != nil {
				return err
			}
		}
		if cfg.ListVerbs != "" {
			err := dbtool.DumpListVerbs(out, errOut, store, cfg.ListVerbs)
			if err != nil {
				return err
			}
		}
		if cfg.ObjectInfo != "" {
			err := dbtool.DumpObjInfo(out, errOut, store, cfg.ObjectInfo)
			if err != nil {
				return err
			}
		}
		if cfg.Eval != "" {
			err := dbtool.EvalExpression(out, errOut, store, cfg.Eval, options)
			if err != nil {
				return err
			}
		}
		if cfg.EvalFile != "" {
			err := dbtool.EvalFile(out, errOut, store, cfg.EvalFile, options)
			if err != nil {
				return err
			}
		}
		if cfg.DumpObjectRaw != "" {
			err := dbtool.DumpObjRawCommand(out, errOut, store, cfg.DumpObjectRaw)
			if err != nil {
				return err
			}
		}
		if cfg.VerbLookup != "" {
			err := dbtool.VerbLookupCommand(out, errOut, store, cfg.VerbLookup)
			if err != nil {
				return err
			}
		}
		if cfg.Ancestry != "" {
			err := dbtool.AncestryCommand(out, errOut, store, cfg.Ancestry)
			if err != nil {
				return err
			}
		}
		if cfg.GrepVerbs != "" {
			err := dbtool.GrepVerbs(out, errOut, store, cfg.GrepVerbs)
			if err != nil {
				return err
			}
		}
		if cfg.ToastBuiltins != "" {
			err := dbtool.ToastCheck(out, errOut, store, cfg.ToastBuiltins)
			if err != nil {
				return err
			}
		}
		return nil
	}
	specs, err := BuildListenerSpecs(cfg.Port, cfg.Listen, cfg.PortProvided)
	if err != nil {
		return err
	}
	var scriptLines []string
	if cfg.StartScript != nil {
		data, err := os.ReadFile(*cfg.StartScript)
		if err != nil {
			return fmt.Errorf("read startup script: %w", err)
		}
		scriptLines = []string{}
		if len(data) > 0 {
			scriptLines = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		}
	}
	slog.Info("Barn MOO Server", slog.String("database", cfg.DatabasePath), slog.String("listeners", formatListenerSpecs(specs)))
	if cfg.TraceEnabled {
		filters := strings.Split(cfg.TraceFilter, ",")
		trace.Init(true, filters, errOut)
	} else {
		trace.Init(false, nil, nil)
	}
	state := newLifecycle()
	srv, err := server.NewServerWithOptions(cfg.DatabasePath, specs, cfg.CheckpointInterval, options)
	if err != nil {
		state.Failed()
		return fmt.Errorf("create server: %w", err)
	}
	build := buildinfo.Current()
	operatorMetrics := metrics.NewOperator(build.String, build.Revision, srv.TaskCounts, srv.ConnectionCounts)
	srv.SetMetrics(operatorMetrics)
	srv.SetLogReopener(cfg.ReopenLog)
	upgrading, err := srv.TakeOver()
	if errors.Is(err, server.ErrUpgraded) {
		slog.Info("the running server was upgraded; this process is not needed")
		return nil
	}
	if err != nil {
		state.Failed()
		return err
	}
	// Managed clients use a TCP connection as their startup signal. Publish
	// complete profile evidence before reserving a connectable game socket.
	if cfg.ProfileManifest != "" {
		// The manifest names the database this process will load. Complete or
		// roll back an interrupted checkpoint publication first, as
		// LoadDatabase would, so it hashes the pair recovery selects (a
		// first publication's database does not exist until then).
		if err := format.RecoverCheckpoint(srv.DatabaseFile()); err != nil {
			state.Failed()
			return fmt.Errorf("recover checkpoint publication: %w", err)
		}
		manifest, err := profile.BuildManifest(profile.BuildInput{ProfileID: cfg.ProfileID, ImplementationRef: gitImplementationRef(), DatabasePath: srv.DatabaseFile(), ConfigPath: cfg.ConfigPath, Options: options, Registry: srv.BuiltinRegistry(), CommandDispatch: len(specs) > 0})
		if err != nil {
			return fmt.Errorf("build profile manifest: %w", err)
		}
		if err := profile.WriteManifest(cfg.ProfileManifest, manifest); err != nil {
			return fmt.Errorf("write profile manifest: %w", err)
		}
	}
	releaseListeners, err := srv.ReserveListeners()
	if err != nil {
		state.Failed()
		return fmt.Errorf("reserve listeners: %w", err)
	}
	defer releaseListeners()
	if cfg.DebugAddr != "off" && cfg.DebugAddr != "" {
		mux := debugMux(srv.Store, srv.DiagnosticGauges)
		registerRuntimeDiagnostics(mux, srv.Runtime)
		defer runHTTPEndpoint("debug", cfg.DebugAddr, mux, upgrading, func(addr string) {
			if cfg.LogDir != "" {
				writeDebugAddr(cfg.LogDir, addr)
			}
		})()
	}
	if cfg.OperatorAddr != "off" && cfg.OperatorAddr != "" {
		mux := operatorMux(state, operatorMetrics.Handler())
		defer runHTTPEndpoint("operator", cfg.OperatorAddr, mux, upgrading, func(string) {})()
	}
	srv.SetLifecycleObserver(state)
	if err := srv.LoadDatabase(); err != nil {
		state.Failed()
		return fmt.Errorf("load database: %w", err)
	}
	if cfg.ReplayCapture {
		if err := srv.Runtime().EnableReplayCapture(cfg.LogDir); err != nil {
			state.Failed()
			return fmt.Errorf("configure replay capture: %w", err)
		}
	}
	if cfg.AfterLoad != nil {
		if err := cfg.AfterLoad(srv); err != nil {
			state.Failed()
			return err
		}
	}
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	startMemWatch(watchCtx, srv.Runtime(), cfg.LogDir)
	if cfg.StartScriptFirst && cfg.StartScript != nil {
		srv.StartScripts = append(srv.StartScripts, scriptLines)
	}
	if cfg.StartLine != nil {
		srv.StartScripts = append(srv.StartScripts, []string{*cfg.StartLine})
	}
	if !cfg.StartScriptFirst && cfg.StartScript != nil {
		srv.StartScripts = append(srv.StartScripts, scriptLines)
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			srv.Shutdown("Server shutdown")
		case <-done:
		}
	}()
	err = srv.Start()
	close(done)
	logDiagnosticsSummary(srv.Runtime(), srv.Store())
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}
	return nil
}
