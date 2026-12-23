package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/internal/listener"
)

type lifecycleState uint32

const (
	lifecycleStarting lifecycleState = iota
	lifecycleReady
	lifecycleDraining
	lifecycleStopped
	lifecycleFailed
)

// lifecycle is deliberately per Run invocation: parallel servers must never
// observe or mutate one another's probe state.
type lifecycle struct{ state atomic.Uint32 }

func newLifecycle() *lifecycle {
	l := &lifecycle{}
	l.state.Store(uint32(lifecycleStarting))
	return l
}

func (l *lifecycle) Ready()    { l.state.Store(uint32(lifecycleReady)) }
func (l *lifecycle) Draining() { l.state.Store(uint32(lifecycleDraining)) }
func (l *lifecycle) Stopped()  { l.state.Store(uint32(lifecycleStopped)) }
func (l *lifecycle) Failed()   { l.state.Store(uint32(lifecycleFailed)) }

func (l *lifecycle) live() bool {
	s := lifecycleState(l.state.Load())
	return s == lifecycleStarting || s == lifecycleReady || s == lifecycleDraining
}

func (l *lifecycle) ready() bool { return lifecycleState(l.state.Load()) == lifecycleReady }

func probeHandler(ok func() bool, success, unavailable string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		body, status := unavailable, http.StatusServiceUnavailable
		if ok() {
			body, status = success, http.StatusOK
		}
		w.WriteHeader(status)
		if r.Method == http.MethodGet {
			fmt.Fprintln(w, body)
		}
	}
}

func operatorMux(state *lifecycle, scrape http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/livez", probeHandler(state.live, "ok", "stopped"))
	mux.HandleFunc("/readyz", probeHandler(state.ready, "ready", "not ready"))
	if scrape != nil {
		mux.Handle("GET /metrics", scrape)
	}
	return mux
}

type httpEndpoint struct {
	name string
	addr string // the bound address, with the real port when asked for :0
	srv  *http.Server
}

func startHTTPEndpoint(name, addr string, handler http.Handler) (*httpEndpoint, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	e := &httpEndpoint{name: name, addr: ln.Addr().String(), srv: &http.Server{Handler: handler, ReadHeaderTimeout: listener.HTTPReadHeaderTimeout}}
	slog.Info(name+" endpoint listening", slog.String("addr", e.addr))
	go func() {
		if err := e.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error(name+" endpoint serve failed", slog.Any("err", err))
		}
	}()
	return e, nil
}

// runHTTPEndpoint starts an endpoint and returns a function that stops it. In an
// upgrade the old server has the address until it exits, so this keeps trying.
func runHTTPEndpoint(name, addr string, handler http.Handler, upgrading bool, started func(addr string)) (stop func()) {
	e, err := startHTTPEndpoint(name, addr, handler)
	if err == nil {
		started(e.addr)
		return e.shutdown
	}
	if !upgrading {
		slog.Warn(name+" endpoint unavailable", slog.Any("err", err))
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			if e, err := startHTTPEndpoint(name, addr, handler); err == nil {
				started(e.addr)
				<-ctx.Done()
				e.shutdown()
				return
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// writeDebugAddr records the debug endpoint's bound address in
// <logDir>/debug.addr. A failure is logged, never fatal: the address is also in
// the "debug endpoint listening" record.
func writeDebugAddr(logDir, addr string) {
	path := filepath.Join(logDir, "debug.addr")
	if err := os.WriteFile(path, []byte(addr+"\n"), 0o644); err != nil {
		slog.Warn("write debug address file", slog.String("path", path), slog.String("err", err.Error()))
	}
}

func (e *httpEndpoint) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.srv.Shutdown(ctx); err != nil {
		slog.Warn(e.name+" endpoint shutdown failed", slog.Any("err", err))
		_ = e.srv.Close()
		return
	}
	slog.Info(e.name + " endpoint stopped")
}
