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

func allowCurlTestEndpoint(t *testing.T, ctx *Execution, server *httptest.Server) {
	t.Helper()
	options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = "+server.Listener.Addr().String()), "curl test")
	if err != nil {
		t.Fatal(err)
	}
	ctx.RuntimeOptions = options
}

func TestCurlTimeoutCapsLargeValues(t *testing.T) {
	for _, seconds := range []int64{300, 301, math.MaxInt64} {
		if got := curlTimeout(seconds); got != 300*time.Second {
			t.Fatalf("curl timeout for %d seconds = %v", seconds, got)
		}
	}
	if got := curlTimeout(0); got != 5*time.Second {
		t.Fatalf("default curl timeout = %v", got)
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
		if atLimit.Flow != types.FlowNormal || atLimit.Val.Type() != types.TYPE_MAP {
			t.Fatalf("body at limit = %+v, want response map", atLimit)
		}
		if body, ok := atLimit.Val.MapGet(types.NewStr("body")); !ok || body.Str() != "abc" {
			t.Fatalf("body at limit = %v, want abc", body)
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
				types.NewStr(server.URL), types.NewInt(0), types.NewInt(math.MaxInt64),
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
