package builtins

import (
	"context"
	"syscall"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func runtimeOptionCtx(options config.Options) *Execution {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	ctx.RuntimeOptions = options
	return ctx
}

func TestServerVersionReportsBooleanOptions(t *testing.T) {
	tests := []struct {
		name    string
		options config.Options
		key     string
		want    string
	}{
		{name: "outbound dot disabled", key: "options.OUTBOUND_NETWORK", want: "OFF"},
		{name: "outbound slash disabled", key: "options/OUTBOUND_NETWORK", want: "OFF"},
		{name: "outbound dot enabled", options: config.Options{OutboundNetwork: true}, key: "options.OUTBOUND_NETWORK", want: "ON"},
		{name: "outbound slash enabled", options: config.Options{OutboundNetwork: true}, key: "options/OUTBOUND_NETWORK", want: "ON"},
		{name: "promote dot disabled", key: "options.PROMOTE_NUMBERS", want: "OFF"},
		{name: "promote slash disabled", key: "options/PROMOTE_NUMBERS", want: "OFF"},
		{name: "promote dot enabled", options: config.Options{PromoteNumbers: true}, key: "options.PROMOTE_NUMBERS", want: "ON"},
		{name: "promote slash enabled", options: config.Options{PromoteNumbers: true}, key: "options/PROMOTE_NUMBERS", want: "ON"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := builtinServerVersion(runtimeOptionCtx(test.options), []types.Value{types.NewStr(test.key)})
			if !result.IsNormal() {
				t.Fatalf("server_version(%q) returned error: %s", test.key, result.Error)
			}
			if got := result.Val.Type(); got != types.TYPE_STR {
				t.Fatalf("server_version(%q) type = %s, want STR", test.key, got)
			}
			if got := result.Val.Str(); got != test.want {
				t.Errorf("server_version(%q) = %q, want %q", test.key, got, test.want)
			}
		})
	}
}

// ToastStunt lists ONLY_32_BITS in every build's options group; a 64-bit build
// leaves it undefined, which version_options.h reports as #-1.
func TestServerVersionReportsOnly32BitsUndefined(t *testing.T) {
	for _, key := range []string{"options.ONLY_32_BITS", "options/ONLY_32_BITS"} {
		t.Run(key, func(t *testing.T) {
			result := builtinServerVersion(runtimeOptionCtx(config.Options{}), []types.Value{types.NewStr(key)})
			if !result.IsNormal() {
				t.Fatalf("server_version(%q) returned error: %s", key, result.Error)
			}
			if got := result.Val.Type(); got != types.TYPE_OBJ {
				t.Fatalf("server_version(%q) type = %s, want OBJ", key, got)
			}
			if got := result.Val.String(); got != "#-1" {
				t.Errorf("server_version(%q) = %s, want #-1", key, got)
			}
		})
	}
}

func TestServerVersionRejectsUnknownOption(t *testing.T) {
	for _, key := range []string{"options.UNKNOWN", "options/UNKNOWN"} {
		t.Run(key, func(t *testing.T) {
			result := builtinServerVersion(runtimeOptionCtx(config.Options{}), []types.Value{types.NewStr(key)})
			if result.Flow != types.FlowException || result.Error != types.E_INVARG {
				t.Errorf("server_version(%q) = flow %v error %s, want E_INVARG", key, result.Flow, result.Error)
			}
		})
	}
}

func TestServerVersionFeaturesHideDisabledOutboundNetwork(t *testing.T) {
	ctx := runtimeOptionCtx(config.Options{OutboundNetwork: false})

	result := builtinServerVersion(ctx, []types.Value{types.NewStr("features")})
	if !result.IsNormal() {
		t.Fatalf("server_version returned error: %s", result.Error)
	}
	features := result.Val
	for _, feature := range features.Elements() {
		if feature.Type() == types.TYPE_STR && feature.Str() == config.FeatureOutboundNetwork {
			t.Fatalf("disabled features unexpectedly include %s", config.FeatureOutboundNetwork)
		}
	}
}

func TestOpenNetworkConnectionDisabledReturnsPerm(t *testing.T) {
	ctx := runtimeOptionCtx(config.Options{OutboundNetwork: false})

	result := builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("127.0.0.1"), types.NewInt(1)})
	if result.Flow != types.FlowException || result.Error != types.E_PERM || result.ErrorMessage() != "Outbound network connections are disabled." {
		t.Fatalf("open_network_connection result = flow %v error %s %q", result.Flow, result.Error, result.ErrorMessage())
	}
}

// Toast reads $server_options.outbound_connect_timeout at call time
// (network.cc:1122) and raises {E_INVARG, "Connection failure", strerror}
// when the connect fails.
func TestOpenNetworkConnectionUsesServerTimeoutAndRaisesConnectionFailure(t *testing.T) {
	cm := &stubConnManager{dialErr: syscall.ECONNREFUSED}
	ctx := ctxWithConnManager(cm)
	ctx.RuntimeOptions = config.Options{OutboundNetwork: true}
	txn := ctx.Store.DirectTxn()
	system, errCode := txn.CreateObject([]types.ObjID{types.ObjNothing}, types.ObjNothing, false)
	if errCode != types.E_NONE || system != 0 {
		t.Fatalf("create system = %v, %s; want #0", system, errCode)
	}
	options, errCode := txn.CreateObject([]types.ObjID{types.ObjNothing}, system, false)
	if errCode != types.E_NONE {
		t.Fatalf("create options: %s", errCode)
	}
	if errCode := txn.DefineProperty(system, "server_options", dbstore.NewProperty(types.NewObj(options), system, dbstore.PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("define server_options: %s", errCode)
	}
	setProgrammerWizard(ctx.Context, true) // after #0 and its options, which must be #0 and #1
	want := types.NewList([]types.Value{types.NewErr(types.E_INVARG), types.NewStr("Connection failure"), types.NewStr(syscall.ECONNREFUSED.Error())})
	for i, tc := range []struct {
		setting types.Value
		seconds time.Duration
	}{
		{types.None, 5},
		{types.NewStr("30"), 5},
		{types.NewInt(30), 30},
		{types.NewInt(0), 5},
		{types.NewInt(-1), 5},
		{types.NewInt(300), 300},
		{types.NewInt(301), 300},
		{types.NewInt(1<<32 + 1), 300},
	} {
		const key = "outbound_connect_timeout"
		var code types.ErrorCode
		if i == 1 {
			code = txn.DefineProperty(options, key, dbstore.NewProperty(tc.setting, system, dbstore.PropRead, false, true))
		} else if i > 1 {
			code = txn.SetPropertyValue(options, key, tc.setting)
		}
		if code != types.E_NONE {
			t.Fatal(code)
		}
		result := builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("127.0.0.1"), types.NewInt(1)})
		if cm.dialed.Timeout != tc.seconds*time.Second || result.Flow != types.FlowException || result.Error != types.E_INVARG || !result.Val.Equal(want) {
			t.Errorf("setting %v: timeout = %v, result = %+v; want %vs and raise %s", tc.setting, cm.dialed.Timeout, result, tc.seconds, want.String())
		}
	}
}

func TestOpenNetworkConnectionCancelsWithTaskOrRuntime(t *testing.T) {
	for _, kind := range []string{"task kill", "shutdown"} {
		t.Run(kind, func(t *testing.T) {
			runtimeCtx, shutdown := context.WithCancel(t.Context())
			defer shutdown()
			manager := &stubConnManager{}
			ctx := wizardNetworkCtx(manager)
			ctx.Task = &task.State{}
			configureTestHost(ctx.Session, func(host *Host) { host.RuntimeContext = runtimeCtx })
			manager.dial = func(dialCtx context.Context) error {
				if kind == "task kill" {
					ctx.Task.Kill()
				} else {
					shutdown()
				}
				select {
				case <-dialCtx.Done():
					return dialCtx.Err()
				case <-time.After(time.Second):
					t.Fatal("dial context was not cancelled")
					return nil
				}
			}
			result := builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("127.0.0.1"), types.NewInt(1)})
			want := types.NewList([]types.Value{types.NewErr(types.E_INVARG), types.NewStr("Connection failure"), types.NewStr(syscall.ETIMEDOUT.Error())})
			if result.Error != types.E_INVARG || !result.Val.Equal(want) {
				t.Fatalf("result = %+v, want raise %s", result, want.String())
			}
		})
	}
}

type recordingExternalIO struct {
	names []string
}

func (r *recordingExternalIO) BeginExternalIO(builtin string) bool {
	r.names = append(r.names, builtin)
	return true
}

// Toast holds its whole single-threaded server for the connect
// (network.cc:1122 set_timer, connect, SSL_connect). Barn must not hold the
// exclusive commit gate for that time: a task that can checkpoint commits its
// prefix and releases the gate before the dial starts (issue #1486).
func TestOpenNetworkConnectionDialsOffTheCommitGate(t *testing.T) {
	manager := &stubConnManager{}
	ctx := wizardNetworkCtx(manager)
	ctx.CanSuspend = true
	io := &recordingExternalIO{}
	ctx.ExternalIO = io
	gateCrossings := 0
	ctx.BeforeIrreversibleEffect = func(string) bool {
		gateCrossings++
		return false
	}
	manager.dial = func(context.Context) error {
		if len(io.names) != 1 || io.names[0] != "open_network_connection" {
			t.Errorf("dial started before the prefix committed: external I/O boundaries = %v", io.names)
		}
		return nil
	}
	result := admitTestBuiltin("open_network_connection", ctx, []types.Value{types.NewStr("127.0.0.1"), types.NewInt(1)})
	if !result.IsNormal() || gateCrossings != 0 || !ctx.SplitIO {
		t.Fatalf("result = %+v, commit gate crossings = %d, split I/O = %v; want the dial outside the gate", result, gateCrossings, ctx.SplitIO)
	}
}

func TestCurlDisabledReturnsPerm(t *testing.T) {
	ctx := runtimeOptionCtx(config.Options{OutboundNetwork: false})

	result := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr("http://127.0.0.1/")})
	if result.Flow != types.FlowException || result.Error != types.E_PERM || result.ErrorMessage() != "Outbound network connections are disabled." {
		t.Fatalf("curl result = flow %v error %s %q", result.Flow, result.Error, result.ErrorMessage())
	}
}
