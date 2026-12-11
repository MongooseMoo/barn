package builtins

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func curlTestOptions(name string, value types.Value) types.Value {
	return types.NewMap([][2]types.Value{{types.NewStr(name), value}})
}

func requireCurlWorkerError(t *testing.T, result types.Value, code types.ErrorCode, text string) {
	t.Helper()
	if result.Type() != types.TYPE_MAP {
		t.Fatalf("curl value = %v, want an error map", result)
	}
	err, _ := result.MapGet(types.NewStr("error"))
	message, _ := result.MapGet(types.NewStr("message"))
	if err != types.NewErr(code) || message.Type() != types.TYPE_STR || message.Str() == "" || !strings.Contains(message.Str(), text) {
		t.Fatalf("curl error map = %v, want %v and a message containing %q", result, code, text)
	}
}

func allowCurlTestEndpoint(t *testing.T, ctx *Execution, server *httptest.Server) {
	t.Helper()
	options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = "+server.Listener.Addr().String()), "curl test")
	if err != nil {
		t.Fatal(err)
	}
	ctx.RuntimeOptions = options
}

func TestCurlTimeoutValidatesBeforeConversion(t *testing.T) {
	ctx := newTestExecution()
	args := []types.Value{types.NewStr("http://fixture.invalid"), types.NewInt(0), types.NewInt(300)}
	if got, result := parseCurlOptions(ctx, args); result.IsError() || got.timeout != 300*time.Second {
		t.Fatalf("maximum timeout = %v, %+v", got.timeout, result)
	}
	for _, seconds := range []int64{0, 301, math.MaxInt64} {
		args[2] = types.NewInt(seconds)
		if _, result := parseCurlOptions(ctx, args); !result.IsError() || result.Error != types.E_INVARG || result.Val.Get(3).Int() != seconds {
			t.Fatalf("curl timeout for %d seconds = %+v, want E_INVARG with supplied value", seconds, result)
		}
	}
	if got, result := parseCurlOptions(ctx, args[:1]); result.IsError() || got.timeout != 60*time.Second {
		t.Fatalf("default curl timeout = %v, %+v", got.timeout, result)
	}
}

func TestCurlUsesEffectiveStringQuota(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Path[1:])
	}))
	defer server.Close()

	t.Run("cached, inline", func(t *testing.T) {
		ctx, _ := threadedCtx()
		allowCurlTestEndpoint(t, ctx, server)
		ctx.ThreadMode = false
		ctx.BeforeIrreversibleEffect = nil
		ctx.Session.applyServerOptionsSnapshot(&task.PendingServerOptions{MaxStringConcat: 3})
		atLimit := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(server.URL + "/abc")})
		if atLimit.Flow != types.FlowNormal || atLimit.Val.Type() != types.TYPE_STR || atLimit.Val.Str() != "abc" {
			t.Fatalf("body at limit = %+v, want abc", atLimit)
		}
		overLimit := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(server.URL + "/abcd")})
		if !overLimit.IsError() || overLimit.Error != types.E_QUOTA {
			t.Fatalf("body above cached limit = %+v, want E_QUOTA", overLimit)
		}
	})

	t.Run("staged, threaded", func(t *testing.T) {
		ctx, caller := threadedCtx()
		allowCurlTestEndpoint(t, ctx, server)
		ctx.Session.applyServerOptionsSnapshot(&task.PendingServerOptions{MaxStringConcat: 100})
		deferServerOptions(ctx, &task.PendingServerOptions{MaxStringConcat: 3})
		result := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(server.URL + "/abcd")})
		if result.Flow != types.FlowSuspend {
			t.Fatalf("curl flow = %v, want suspend", result.Flow)
		}
		// Leave the shared cache at 100 and clear the local options view,
		// as a committed slice does before the background work runs.
		start := ctx.PendingEffects[1].Start
		ctx.PendingEffects = nil
		ctx.ServerOptions = nil
		start()
		waitForSQLiteResume(t, caller)
		if got := caller.WakeValue; got.Type() != types.TYPE_ERR || got.ErrCode() != types.E_QUOTA {
			t.Fatalf("body above staged limit = %v, want E_QUOTA", got)
		}
	})
}

func TestCurlOptionsRedirectAndJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/final":
			_, _ = io.WriteString(w, "final")
		case "/json":
			body, err := io.ReadAll(r.Body)
			if err != nil || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || string(body) != `{"item":3}` {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, "accepted")
		}
	}))
	defer server.Close()
	ctx, _ := threadedCtx()
	allowCurlTestEndpoint(t, ctx, server)
	ctx.ThreadMode = false
	ctx.BeforeIrreversibleEffect = nil
	for _, tc := range []struct {
		follow int64
		status int64
		path   string
	}{{0, 302, "/redirect"}, {1, 200, "/final"}} {
		options := curlTestOptions("full", types.NewInt(1)).MapSet(types.NewStr("follow_redirects"), types.NewInt(tc.follow))
		got := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(server.URL + "/redirect"), options})
		if !got.IsNormal() || got.Val.Type() != types.TYPE_MAP {
			t.Fatalf("follow_redirects=%d returned %+v, want response map", tc.follow, got)
		}
		code, _ := got.Val.MapGet(types.NewStr("status"))
		url, _ := got.Val.MapGet(types.NewStr("url"))
		if code.Int() != tc.status || url.Str() != server.URL+tc.path {
			t.Fatalf("follow_redirects=%d returned %v, want status %d and path %s", tc.follow, got.Val, tc.status, tc.path)
		}
	}
	options := curlTestOptions("json", curlTestOptions("item", types.NewInt(3)))
	if got := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(server.URL + "/json"), options}); !got.IsNormal() || got.Val.Str() != "accepted" {
		t.Fatalf("JSON request returned %+v, want accepted", got)
	}
}

func TestThreadedCurlCancelsInFlightRequest(t *testing.T) {
	for _, reason := range []string{"task kill", "runtime stop"} {
		t.Run(reason, func(t *testing.T) {
			started := make(chan struct{})
			canceled := make(chan struct{})
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.(http.Flusher).Flush()
				close(started)
				select {
				case <-r.Context().Done():
					close(canceled)
				case <-release:
				}
			}))
			defer server.Close()
			defer close(release)

			ctx, caller := threadedCtx()
			allowCurlTestEndpoint(t, ctx, server)
			runtimeCtx, stopRuntime := context.WithCancel(context.Background())
			defer stopRuntime()
			host := ctx.Session.Host()
			host.RuntimeContext = runtimeCtx
			ctx.Session.ConfigureHost(host)
			result := admitTestBuiltin("curl", ctx, []types.Value{
				types.NewStr(server.URL), types.NewInt(0), types.NewInt(300),
			})
			if result.Flow != types.FlowSuspend {
				t.Fatalf("curl flow = %v, want suspend", result.Flow)
			}
			FlushPendingEffects(ctx)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("request did not reach the server")
			}
			if reason == "task kill" {
				caller.Kill()
			} else {
				stopRuntime()
			}
			select {
			case <-canceled:
			case <-time.After(5 * time.Second):
				t.Fatal("client did not cancel the in-flight request")
			}
		})
	}
}
