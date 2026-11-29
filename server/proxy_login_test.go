package server

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

type addrTransport struct {
	stubTransport
	addr string
}

func (t addrTransport) RemoteAddr() string { return t.addr }

type proxyLoginFixture struct {
	t         *testing.T
	store     *dbstore.Store
	processor *InputProcessor
	conn      *Connection
}

// newProxyLoginFixture builds a listener (#0) whose server_options (#6) trust
// 127.0.0.1. do_login_command records {args, argstr, connection_name(player),
// connection_name(player, 2)}; do_blank_command counts calls and returns
// blankResult.
func newProxyLoginFixture(t *testing.T, remoteAddr, blankResult string) *proxyLoginFixture {
	t.Helper()
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard|dbstore.FlagProgrammer)
	options := addTestObject(t, store, 6, 0)
	txn := store.DirectTxn()
	define := func(obj types.ObjID, name string, value types.Value) {
		if code := txn.DefineProperty(obj, name, dbstore.NewProperty(value, 2, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
			t.Fatalf("define %s: %v", name, code)
		}
	}
	define(system, "server_options", types.NewObj(options))
	define(options, "trusted_proxies", types.NewList([]types.Value{types.NewStr("127.0.0.1")}))
	define(system, "seen", types.NewList(nil))
	define(system, "blanks", types.NewInt(0))
	addProxyLoginVerbs(store, system, blankResult)

	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	manager := NewConnectionManager(7777)
	processor.SetConnectionManager(manager)
	setTestConnectionManager(rt.Session(), manager)
	conn := manager.NewConnectionFromTransport(addrTransport{addr: remoteAddr})
	conn.SetListener(system, 7777, true)
	return &proxyLoginFixture{t: t, store: store, processor: processor, conn: conn}
}

func addProxyLoginVerbs(store *dbstore.Store, listener types.ObjID, blankResult string) {
	addTestVerb(store, listener, "do_login_command",
		`#0.seen = {@#0.seen, {args, argstr, connection_name(player), connection_name(player, 2)}};`,
		`return 0;`,
	)
	addTestVerb(store, listener, "do_blank_command",
		`#0.blanks = #0.blanks + 1;`,
		`return `+blankResult+`;`,
	)
}

// send processes one pre-login line and waits for any login task it started.
func (f *proxyLoginFixture) send(line string) {
	f.t.Helper()
	f.processor.processInput(command.InputEvent{ConnID: f.conn.ID, Player: types.ObjID(-f.conn.ID), Line: line})
	deadline := time.Now().Add(3 * time.Second)
	for id := f.conn.GetLoginTaskID(); id != 0 && f.processor.runtime.IsTaskLive(id); id = f.conn.GetLoginTaskID() {
		if time.Now().After(deadline) {
			f.t.Fatalf("login task for %q did not finish", line)
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *proxyLoginFixture) property(name string) types.Value {
	f.t.Helper()
	value, code := f.store.DirectTxn().PropertyValue(0, name)
	if code != types.E_NONE {
		f.t.Fatalf("read %s: %v", name, code)
	}
	return value
}

func (f *proxyLoginFixture) wantSeen(want ...types.Value) {
	f.t.Helper()
	if got, wantList := f.property("seen"), types.NewList(want); !got.Equal(wantList) {
		f.t.Fatalf("do_login_command calls = %s, want %s", got.String(), wantList.String())
	}
}

func (f *proxyLoginFixture) wantBlanks(want int64) {
	f.t.Helper()
	if got := f.property("blanks"); !got.Equal(types.NewInt(want)) {
		f.t.Fatalf("do_blank_command calls = %s, want %d", got.String(), want)
	}
}

func loginCall(argstr, name, fullName string, args ...string) types.Value {
	words := make([]types.Value, len(args))
	for i, arg := range args {
		words[i] = types.NewStr(arg)
	}
	return types.NewList([]types.Value{types.NewList(words), types.NewStr(argstr), types.NewStr(name), types.NewStr(fullName)})
}

const trustedFullName = "port 7777 from 127.0.0.1 [127.0.0.1], port 7777"

// Toast tasks.cc do_login_task: an empty command from a trusted proxy is
// dropped unless the listener's do_blank_command returns true, so the
// connect-time welcome never reaches do_login_command.
func TestTrustedProxyWelcomeIsSuppressed(t *testing.T) {
	f := newProxyLoginFixture(t, "127.0.0.1:7777", "0")
	f.send("")
	f.wantBlanks(1)
	f.wantSeen()
}

func TestTrustedProxyBlankCommandTrueAdmitsWelcome(t *testing.T) {
	f := newProxyLoginFixture(t, "127.0.0.1:7777", "1")
	f.send("")
	f.wantBlanks(1)
	f.wantSeen(loginCall("", "127.0.0.1", trustedFullName))
}

// Toast proxy_connected/rewrite_connection_name: the source address becomes the
// connection name and address, the sixth field the server port, and
// do_login_command then runs with an empty command. The rewritten address is
// no longer trusted, so a later blank line reaches do_login_command directly.
func TestTrustedProxyLineRewritesNameThenRunsWelcome(t *testing.T) {
	f := newProxyLoginFixture(t, "127.0.0.1:7777", "0")
	f.send("")
	f.send("PROXY TCP4 198.51.100.9 203.0.113.1 4242 8888")
	rewritten := loginCall("", "198.51.100.9", "port 8888 from 198.51.100.9 [198.51.100.9], port 7777")
	f.wantSeen(rewritten)
	f.send("")
	f.wantBlanks(1)
	f.wantSeen(rewritten, rewritten)
}

// A PROXY line is recognized on any login-phase line, not only the first.
func TestTrustedProxyLineAfterOtherInput(t *testing.T) {
	f := newProxyLoginFixture(t, "127.0.0.1:7777", "0")
	f.send("hello")
	f.send("PROXY TCP6 2001:db8::1 2001:db8::2 4242 8888")
	f.wantSeen(
		loginCall("hello", "127.0.0.1", trustedFullName, "hello"),
		loginCall("", "2001:db8::1", "port 8888 from 2001:db8::1 [2001:db8::1], port 7777"),
	)
}

// proxy_connected tokenizes the command in place with strtok, so when parsing
// or the rewrite fails do_login_command sees only the first word.
func TestTrustedProxyFailedRewritePassesFirstWord(t *testing.T) {
	for line, first := range map[string]string{
		"PROXY TCP4 198.51.100.9":                       "PROXY",
		"PROXY TCP4 198.51.100.9 203.0.113.1 4242 88x8": "PROXY",
		"PROXY TCP4 198.51.100.9 203.0.113.1 4242 +":    "PROXY",
		"PROXYING now": "PROXYING",
	} {
		t.Run(line, func(t *testing.T) {
			f := newProxyLoginFixture(t, "127.0.0.1:7777", "0")
			f.send(line)
			f.wantSeen(loginCall(first, "127.0.0.1", trustedFullName, first))
		})
	}
}

// Toast is_trusted_proxy reads trusted_proxies through get_server_option on
// the connection's listener, which falls back to $server_options only when the
// listener has no server_options property.
func TestTrustedProxiesComeFromListenerServerOptions(t *testing.T) {
	f := newProxyLoginFixture(t, "127.0.0.1:7777", "0")
	txn := f.store.DirectTxn()
	if code := txn.SetPropertyValue(6, "trusted_proxies", types.NewList(nil)); code != types.E_NONE {
		t.Fatalf("clear #6.trusted_proxies: %v", code)
	}
	listener := addTestObject(t, f.store, 10, dbstore.FlagWizard)
	options := addTestObject(t, f.store, 11, 0)
	for obj, prop := range map[types.ObjID]struct {
		name  string
		value types.Value
	}{
		listener: {"server_options", types.NewObj(options)},
		options:  {"trusted_proxies", types.NewList([]types.Value{types.NewStr("127.0.0.1")})},
	} {
		if code := txn.DefineProperty(obj, prop.name, dbstore.NewProperty(prop.value, 2, dbstore.PropRead, false, true)); code != types.E_NONE {
			t.Fatalf("define %s: %v", prop.name, code)
		}
	}
	addProxyLoginVerbs(f.store, listener, "0")
	f.conn.SetListener(listener, 7777, true)
	f.send("")
	f.wantBlanks(1)
	f.wantSeen()
}

func TestUntrustedPeerProxyLineIsOrdinaryInput(t *testing.T) {
	const name = "port 7777 from 192.0.2.50 [192.0.2.50], port 5555"
	f := newProxyLoginFixture(t, "192.0.2.50:5555", "0")
	f.send("")
	f.send("PROXY TCP4 198.51.100.9 203.0.113.1 4242 8888")
	f.wantBlanks(0)
	f.wantSeen(
		loginCall("", "192.0.2.50", name),
		loginCall("PROXY TCP4 198.51.100.9 203.0.113.1 4242 8888", "192.0.2.50", name,
			"PROXY", "TCP4", "198.51.100.9", "203.0.113.1", "4242", "8888"),
	)
}

func TestParseProxyEndpoint(t *testing.T) {
	for _, test := range []struct {
		source, port string
		ip           string
		serverPort   int64
		ok           bool
	}{
		{"198.51.100.9", "7777", "198.51.100.9", 7777, true},
		{"198.51.100.9", "0", "198.51.100.9", 0, true},
		{"198.51.100.9", "70000", "198.51.100.9", 4464, true},
		{"198.51.100.9", "99999999999", "198.51.100.9", 59391, true},
		{"198.51.100.9", "+80", "198.51.100.9", 80, true},
		{"198.51.100.9", "http", "198.51.100.9", 0, true},
		{"198.51.100.9", "-1", "", 0, false},
		{"198.51.100.9", "4242x", "", 0, false},
		{"198.51.100.9", "+", "", 0, false},
		{"127.1", "80", "127.0.0.1", 80, true},
		{"0x7f.1", "80", "127.0.0.1", 80, true},
		{"0X1F.1", "80", "31.0.0.1", 80, true},
		{"010.1", "80", "8.0.0.1", 80, true},
		{"1.16777215", "80", "1.255.255.255", 80, true},
		{"4294967295", "80", "255.255.255.255", 80, true},
		{"fe80::1%lo", "80", "fe80::1", 80, true},
		{"::ffff:1.2.3.4", "80", "::ffff:1.2.3.4", 80, true},
		{"2001:db8::1", "443", "2001:db8::1", 443, true},
	} {
		ip, serverPort, ok := parseProxyEndpoint(test.source, test.port)
		if ip != test.ip || serverPort != test.serverPort || ok != test.ok {
			t.Errorf("parseProxyEndpoint(%q, %q) = %q, %d, %t, want %q, %d, %t",
				test.source, test.port, ip, serverPort, ok, test.ip, test.serverPort, test.ok)
		}
	}
}

func TestParseInetAton(t *testing.T) {
	for _, text := range []string{"08.1", "0x.1", "1.2.3.256", "1.16777216", "4294967296", "1..2", "1.2.3.4.", "", "a.1"} {
		if addr, ok := parseInetAton(text); ok {
			t.Errorf("parseInetAton(%q) = %s, want rejection", text, addr)
		}
	}
}
