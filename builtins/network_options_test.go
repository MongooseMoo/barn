package builtins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/types"
)

func wizardNetworkCtx(cm ConnectionManager) *Execution {
	ctx := ctxWithConnManager(cm)
	setProgrammerWizard(ctx.Context, true)
	ctx.RuntimeOptions = config.Options{OutboundNetwork: true}
	return ctx
}

func optionMap(pairs ...types.Value) types.Value {
	entries := make([][2]types.Value, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		entries = append(entries, [2]types.Value{pairs[i], pairs[i+1]})
	}
	return types.NewMap(entries)
}

// Toast server.cc bf_listen looks the TLS keys up with maplookup(..., 0),
// which ignores case, and makes the listener TLS when "TLS" is true.
func TestListenTLSKeyInAnyCaseMakesTLSListener(t *testing.T) {
	cm := &stubConnManager{}
	ctx := wizardNetworkCtx(cm)
	addTxnObject(t, ctx.Store, 0, 0)
	result := builtinListen(ctx, []types.Value{
		types.NewObj(0), types.NewInt(7000),
		optionMap(types.NewStr("TLS"), types.NewInt(1),
			types.NewStr("Certificate"), types.NewStr("c.pem"),
			types.NewStr("KEY"), types.NewStr("k.pem")),
	})
	if !result.IsNormal() {
		t.Fatalf("listen raised %s", result.Error)
	}
	if cm.added.Protocol != listener.ProtocolTLS || cm.added.TLSCertificatePath != "c.pem" || cm.added.TLSKeyPath != "k.pem" {
		t.Fatalf("listener spec = %+v, want TLS with c.pem/k.pem", cm.added)
	}
}

// Toast keeps certificate and key paths but uses them only when TLS is on.
func TestListenCertificateAndKeyWithoutTLSAreIgnored(t *testing.T) {
	cm := &stubConnManager{}
	ctx := wizardNetworkCtx(cm)
	addTxnObject(t, ctx.Store, 0, 0)
	result := builtinListen(ctx, []types.Value{
		types.NewObj(0), types.NewInt(7000),
		optionMap(types.NewStr("certificate"), types.NewStr("c.pem"),
			types.NewStr("key"), types.NewStr("k.pem")),
	})
	if !result.IsNormal() {
		t.Fatalf("listen raised %s", result.Error)
	}
	if cm.added.Protocol != listener.ProtocolTCP || cm.added.TLSCertificatePath != "" || cm.added.TLSKeyPath != "" {
		t.Fatalf("listener spec = %+v, want plain TCP without paths", cm.added)
	}
}

func TestListenPortOutOfRange(t *testing.T) {
	for port, want := range map[int64]types.ErrorCode{
		-1: types.E_QUOTA, -65536: types.E_QUOTA,
		65536: types.E_INVARG, 70000: types.E_INVARG,
	} {
		cm := &stubConnManager{}
		ctx := wizardNetworkCtx(cm)
		addTxnObject(t, ctx.Store, 0, 0)
		got := builtinListen(ctx, []types.Value{types.NewObj(0), types.NewInt(port)})
		if !got.IsError() || got.Error != want || cm.added.Port != 0 {
			t.Errorf("listen(#0, %d) = %+v, added %+v, want %v without binding", port, got, cm.added, want)
		}
	}
}

func TestListenMapsNativeBindFailure(t *testing.T) {
	winsockError := types.E_QUOTA
	if runtime.GOOS == "windows" {
		winsockError = types.E_PERM
	}
	for _, test := range []struct {
		name string
		err  error
		want types.ErrorCode
	}{
		{"permission", syscall.EACCES, types.E_PERM},
		{"winsock permission", syscall.Errno(10013), winsockError},
		{"occupied", syscall.EADDRINUSE, types.E_QUOTA},
	} {
		t.Run(test.name, func(t *testing.T) {
			cm := &stubConnManager{listenErr: &net.OpError{Op: "listen", Err: &os.SyscallError{Syscall: "bind", Err: test.err}}}
			ctx := wizardNetworkCtx(cm)
			addTxnObject(t, ctx.Store, 0, 0)
			result := builtinListen(ctx, []types.Value{types.NewObj(0), types.NewInt(7000)})
			if !result.IsError() || result.Error != test.want {
				t.Fatalf("listen = %+v, want %v", result, test.want)
			}
		})
	}
}

// Toast raises (E_INVARG, message, 0) for a non-string path; with both bad,
// the key message is the one left, because the key is examined last.
func TestListenNonStringCertificateOrKeyRaisesInvargMessage(t *testing.T) {
	cases := []struct {
		name    string
		options types.Value
		message string
	}{
		{"certificate", optionMap(types.NewStr("tls"), types.NewInt(1), types.NewStr("certificate"), types.NewInt(1), types.NewStr("key"), types.NewStr("k.pem")), "Certificate path should be a string"},
		{"key", optionMap(types.NewStr("tls"), types.NewInt(1), types.NewStr("certificate"), types.NewStr("c.pem"), types.NewStr("key"), types.NewList(nil)), "Private key path should be a string"},
		{"both", optionMap(types.NewStr("key"), types.NewInt(2), types.NewStr("certificate"), types.NewInt(1)), "Private key path should be a string"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := builtinListen(wizardNetworkCtx(&stubConnManager{}), []types.Value{types.NewObj(0), types.NewInt(7000), tc.options})
			want := types.NewList([]types.Value{types.NewErr(types.E_INVARG), types.NewStr(tc.message), types.NewInt(0)})
			if result.Flow != types.FlowException || result.Error != types.E_INVARG || !result.Val.Equal(want) {
				t.Fatalf("result = %+v, want raise %s", result, want.String())
			}
		})
	}
}

// Toast server.cc bf_open_network_connection passes the ipv6 option (any case)
// to getaddrinfo as the address family.
func TestOpenNetworkConnectionPassesIPv6Option(t *testing.T) {
	cm := &stubConnManager{}
	ctx := wizardNetworkCtx(cm)
	if result := builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("::1"), types.NewInt(7000), optionMap(types.NewStr("IPv6"), types.NewInt(1))}); !result.IsNormal() {
		t.Fatalf("open_network_connection raised %s", result.Error)
	}
	if !cm.dialed.IPv6 {
		t.Fatal("ipv6 option was not passed to the connection manager")
	}
	if result := builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("127.0.0.1"), types.NewInt(7000)}); !result.IsNormal() {
		t.Fatalf("open_network_connection raised %s", result.Error)
	}
	if cm.dialed.IPv6 || cm.dialed.TLS || cm.dialed.HasListener {
		t.Fatalf("options requested without the options map: %+v", cm.dialed)
	}
}

// Toast reads "tls" and "listener" without regard to case; a listener that is
// not an object raises (E_TYPE, "listener should be an object", value) before
// any connection is attempted, even when outbound connections are disabled.
func TestOpenNetworkConnectionPassesTLSAndListenerOptions(t *testing.T) {
	cm := &stubConnManager{}
	ctx := wizardNetworkCtx(cm)
	options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = 127.0.0.1:18416"), "fixture policy")
	if err != nil {
		t.Fatal(err)
	}
	ctx.RuntimeOptions.OutboundAllowlist = options.OutboundAllowlist
	result := builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("example.org"), types.NewInt(443),
		optionMap(types.NewStr("TLS"), types.NewInt(1), types.NewStr("Listener"), types.NewObj(42), types.NewStr("tls_verify"), types.NewInt(1))})
	if !result.IsNormal() {
		t.Fatalf("open_network_connection raised %s", result.Error)
	}
	if !cm.dialed.TLS || !cm.dialed.HasListener || cm.dialed.Listener != 42 {
		t.Fatalf("request = %+v, want TLS with listener #42", cm.dialed)
	}
	if cm.dialed.Policy != options.OutboundAllowlist {
		t.Fatal("request omitted the runtime's outbound policy")
	}

	cm = &stubConnManager{}
	ctx = wizardNetworkCtx(cm)
	ctx.RuntimeOptions = config.Options{OutboundNetwork: false}
	result = builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("127.0.0.1"), types.NewInt(1), optionMap(types.NewStr("listener"), types.NewStr("x"))})
	want := types.NewList([]types.Value{types.NewErr(types.E_TYPE), types.NewStr("listener should be an object"), types.NewStr("x")})
	if result.Flow != types.FlowException || result.Error != types.E_TYPE || !result.Val.Equal(want) {
		t.Fatalf("result = %+v, want raise %s", result, want.String())
	}
	if cm.dialed.Host != "" {
		t.Fatal("connection attempted with a non-object listener")
	}
}

func TestOpenNetworkConnectionTLSFailureRaisesTLSConnectionFailed(t *testing.T) {
	cm := &stubConnManager{dialErr: &TLSHandshakeError{Detail: "x509: certificate signed by unknown authority", Err: net.ErrClosed}}
	result := builtinOpenNetworkConnection(wizardNetworkCtx(cm), []types.Value{types.NewStr("127.0.0.1"), types.NewInt(7000), optionMap(types.NewStr("tls"), types.NewInt(1))})
	want := types.NewList([]types.Value{types.NewErr(types.E_INVARG), types.NewStr("TLS connection failed"), types.NewStr("x509: certificate signed by unknown authority")})
	if result.Flow != types.FlowException || result.Error != types.E_INVARG || !result.Val.Equal(want) {
		t.Fatalf("result = %+v, want raise %s", result, want.String())
	}
}

// Toast network.cc open_connection raises (E_INVARG, "getaddrinfo error",
// detail) when the host does not resolve in the requested family.
func TestOpenNetworkConnectionLookupFailureRaisesGetaddrinfoError(t *testing.T) {
	cm := &stubConnManager{dialErr: &HostLookupError{Detail: "no suitable address found", Err: &net.AddrError{Err: "no suitable address found", Addr: "::1"}}}
	result := builtinOpenNetworkConnection(wizardNetworkCtx(cm), []types.Value{types.NewStr("::1"), types.NewInt(7000)})
	want := types.NewList([]types.Value{types.NewErr(types.E_INVARG), types.NewStr("getaddrinfo error"), types.NewStr("no suitable address found")})
	if result.Flow != types.FlowException || result.Error != types.E_INVARG || !result.Val.Equal(want) {
		t.Fatalf("result = %+v, want raise %s", result, want.String())
	}
}

// Issue #416: a destination the operator policy refuses raises E_PERM, as
// open_network_connection does when outbound networking is off, and is logged
// once at warn level with the builtin, the destination and the programmer.
func TestOpenNetworkConnectionRefusedDestinationRaisesEPERM(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	cm := &stubConnManager{dialErr: fmt.Errorf("%w: 127.0.0.1:7777", config.ErrOutboundDestination)}
	ctx := wizardNetworkCtx(cm)
	ctx.Programmer = 3
	setProgrammerWizard(ctx.Context, true)
	result := builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("localhost"), types.NewInt(7777)})
	if result.Flow != types.FlowException || result.Error != types.E_PERM {
		t.Fatalf("result = %+v, want E_PERM", result)
	}
	var record map[string]any
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &record) != nil {
		t.Fatalf("log = %q, want one JSON record", logs.String())
	}
	if record["level"] != "WARN" || record["msg"] != "outbound destination refused" ||
		record["builtin"] != "open_network_connection" || record["destination"] != "localhost:7777" ||
		record["programmer"] != float64(3) {
		t.Fatalf("log record = %v", record)
	}
}
