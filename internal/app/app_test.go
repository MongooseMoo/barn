package app

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/server"
)

func TestIPv6ListenerCLI(t *testing.T) {
	t.Run("format", func(t *testing.T) {
		flags := []string{"tcp://[::1]:7777", "ws://[::]:7778/moo", "ws://[fe80::1%25eth0]:7779/a%20b"}
		specs, err := BuildListenerSpecs(0, flags, false)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := formatListenerSpecs(specs), strings.Join(flags, ", "); got != want {
			t.Fatalf("listener descriptions = %q, want %q", got, want)
		}
		for _, spec := range specs {
			if !spec.IPv6 {
				t.Errorf("%q was not parsed as IPv6", spec.Interface)
			}
		}
	})

	t.Run("bind", func(t *testing.T) {
		probe, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		probe.Close()
		specs, err := BuildListenerSpecs(0, []string{"tcp://[::1]:0"}, false)
		if err != nil {
			t.Fatal(err)
		}
		manager := server.NewConnectionManager(0)
		t.Cleanup(manager.CloseListeners)
		if err := manager.BindListeners(specs); err != nil {
			t.Fatalf("bind IPv6 loopback listener: %v", err)
		}
	})
}

func TestPackagedProfileRegistry(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(filepath.Join(root, "profiles", "barn"), os.DirFS("../../profiles/barn")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	cfg := DefaultConfig()
	cfg.ListProfiles = true
	cfg.ProfileRegistry = defaultRegistry(filepath.Join(root, "barn"))
	var out bytes.Buffer
	if err := Run(t.Context(), cfg, &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "barn-linux-testdb-outbound-off") {
		t.Fatalf("unexpected profiles: %q", out.String())
	}
}

func TestRunListsProfilesToConfiguredOutput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cfg := DefaultConfig()
	cfg.ListProfiles = true
	cfg.ProfileRegistry = filepath.Join("..", "..", "profiles", "barn", "profiles.json")
	if err := Run(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(stdout.String(), "barn-linux-testdb-outbound-off") {
		t.Fatalf("profile output missing expected profile: %q", stdout.String())
	}
}

func TestOperatorProbesFollowLifecycle(t *testing.T) {
	state := newLifecycle()
	mux := operatorMux(state, nil)

	assertProbe := func(method, path string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s status = %d, want %d (body %q)", method, path, res.Code, want, res.Body.String())
		}
		if method == http.MethodHead && res.Body.Len() != 0 {
			t.Fatalf("HEAD %s body = %q, want empty", path, res.Body.String())
		}
	}

	assertProbe(http.MethodGet, "/livez", http.StatusOK)
	assertProbe(http.MethodGet, "/readyz", http.StatusServiceUnavailable)
	state.Ready()
	assertProbe(http.MethodHead, "/readyz", http.StatusOK)
	state.Draining()
	assertProbe(http.MethodGet, "/livez", http.StatusOK)
	assertProbe(http.MethodGet, "/readyz", http.StatusServiceUnavailable)
	state.Stopped()
	assertProbe(http.MethodGet, "/livez", http.StatusServiceUnavailable)
	state.Failed()
	assertProbe(http.MethodGet, "/livez", http.StatusServiceUnavailable)
	assertProbe(http.MethodPost, "/livez", http.StatusMethodNotAllowed)
}

func TestOperatorMuxDoesNotExposeDebugRoutes(t *testing.T) {
	mux := operatorMux(newLifecycle(), nil)
	for _, path := range []string{"/debug/vars", "/debug/pprof/", "/debug/loglevel"} {
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", path, res.Code)
		}
	}
}

func TestDebugMuxRetainsPrivilegedRoutes(t *testing.T) {
	mux := debugMux(nil, nil)
	for _, path := range []string{"/debug/vars", "/debug/pprof/", "/debug/loglevel", "/debug/conflict-census"} {
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code == http.StatusNotFound {
			t.Errorf("GET %s unexpectedly returned 404", path)
		}
	}
}

// The debug endpoint binds an ephemeral port; debug.addr in the log directory
// names the bound address so tools need not scrape the log.
func TestDebugAddrFileNamesBoundEndpoint(t *testing.T) {
	e, err := startHTTPEndpoint("debug", "127.0.0.1:0", debugMux(nil, nil))
	if err != nil {
		t.Fatalf("start endpoint: %v", err)
	}
	defer e.shutdown()
	if strings.HasSuffix(e.addr, ":0") || e.addr == "" {
		t.Fatalf("endpoint addr = %q, want the bound address", e.addr)
	}

	dir := t.TempDir()
	writeDebugAddr(dir, e.addr)
	data, err := os.ReadFile(filepath.Join(dir, "debug.addr"))
	if err != nil {
		t.Fatalf("read debug.addr: %v", err)
	}
	if strings.TrimSpace(string(data)) != e.addr {
		t.Errorf("debug.addr = %q, want %q", data, e.addr)
	}
}

func TestRunStartupReturnsWrappedLoadError(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "missing.db")
	cfg.DebugAddr = "off"
	cfg.Listen = []string{"tcp://127.0.0.1:0"}
	err := Run(context.Background(), cfg, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "load database") {
		t.Fatalf("Run error = %v, want wrapped load database error", err)
	}
}

func TestRunInspectionReturnsErrorRatherThanExiting(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DatabasePath = filepath.Join("..", "..", "Test.db")
	cfg.ObjectInfo = "not-an-object"
	err := Run(context.Background(), cfg, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("Run inspection succeeded, want parse error")
	}
}

func TestRunInspectionRefusesPendingCheckpointPublication(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "Test_fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"eval", "dump", "memory"} {
		t.Run(flag, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, "x.db")
			if err := os.WriteFile(path, source, 0600); err != nil {
				t.Fatal(err)
			}
			journal := path + ".publication"
			if err := os.WriteFile(journal, []byte("{}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := DefaultConfig()
			cfg.DatabasePath = path
			cfg.DebugAddr = "off"
			switch flag {
			case "eval":
				cfg.Eval = "1 + 2"
			case "dump":
				cfg.DumpPath = filepath.Join(directory, "copy.db")
			case "memory":
				cfg.MemoryReport = true
			}
			err := Run(context.Background(), cfg, &bytes.Buffer{}, &bytes.Buffer{})
			if !errors.Is(err, dbformat.ErrCheckpointRecoveryPending) {
				t.Fatalf("Run error = %v, want ErrCheckpointRecoveryPending", err)
			}
			if _, err := os.Stat(journal); err != nil {
				t.Fatalf("inspection removed the publication journal: %v", err)
			}
		})
	}
}

func TestRunReplayCaptureStartsWithLoadedRuntime(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "Test_fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	cfg := DefaultConfig()
	cfg.DatabasePath = filepath.Join(directory, "x.db")
	if err := os.WriteFile(cfg.DatabasePath, source, 0600); err != nil {
		t.Fatal(err)
	}
	cfg.LogDir = directory
	cfg.Listen = []string{"tcp://127.0.0.1:0"}
	cfg.DebugAddr, cfg.OperatorAddr = "off", "off"
	cfg.ReplayCapture = true
	loaded := errors.New("loaded")
	cfg.AfterLoad = func(*server.Server) error {
		if _, err := os.Stat(filepath.Join(directory, "replay")); err != nil {
			t.Errorf("replay capture is not configured after the load: %v", err)
		}
		return loaded
	}
	if err := Run(context.Background(), cfg, &bytes.Buffer{}, &bytes.Buffer{}); !errors.Is(err, loaded) {
		t.Fatalf("Run error = %v, want %v", err, loaded)
	}
}
