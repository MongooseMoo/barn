package builtins

import (
	"context"
	"crypto/tls"
	"strings"
	"sync"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestConnectionOptionsConcurrentReadWrite(t *testing.T) {
	player := types.ObjID(424242)
	r := NewSession(NewRegistry(), NoHost())

	r.setConnectionOption(int64(player), nil, "binary", types.NewInt(0))
	start := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		<-start
		for i := 0; i < 10000; i++ {
			_ = r.getConnectionOptions(int64(player))
		}
	}()
	go func() {
		defer workers.Done()
		<-start
		for i := 0; i < 10000; i++ {
			r.setConnectionOption(int64(player), nil, "binary", types.NewInt(int64(i&1)))
		}
	}()
	close(start)
	workers.Wait()
}

// ctxWithConnManager returns a task context whose registry has the given
// connection manager wired, mirroring how the server wires its registry.
func ctxWithConnManager(cm ConnectionManager) *Execution {
	r := NewSession(NewRegistry(), NoHost())
	configureTestHost(r, func(host *Host) { host.ConnManager = cm })
	ctx := newTestExecutionForSession(r)
	ctx.Store = dbstore.NewStore()
	ctx.StoreTxn = ctx.Store.DirectTxn()
	return ctx
}

type stubConn struct {
	id              int64
	remote          string
	local           string
	listenerPort    int64
	listenerPortSet bool
	sent            []string
	buffered        []string
	outbound        bool
	lastInputTaskID int64
	// notificationCalls is the number of notes in each SendNotification call.
	notificationCalls []int
}

func (c *stubConn) ConnectionID() int64 { return c.id }

// Recording connections remain live for their fixture; cancellation tests
// override Done with a controlled lifetime channel.
func (c *stubConn) Done() <-chan struct{} { return nil }

func (c *stubConn) Send(message string) error {
	c.sent = append(c.sent, message)
	return nil
}
func (c *stubConn) SendNotification(notes ...task.PendingNotification) error {
	c.notificationCalls = append(c.notificationCalls, len(notes))
	for _, note := range notes {
		if note.NoFlush {
			c.Buffer(note.Message)
			continue
		}
		if err := c.Send(note.Message); err != nil {
			return err
		}
	}
	return nil
}
func (c *stubConn) Buffer(message string) {
	c.buffered = append(c.buffered, message)
}
func (c *stubConn) Flush() error              { return nil }
func (c *stubConn) RemoteAddr() string        { return c.remote }
func (c *stubConn) LocalAddr() string         { return c.local }
func (c *stubConn) GetOutputPrefix() string   { return "" }
func (c *stubConn) GetOutputSuffix() string   { return "" }
func (c *stubConn) BufferedOutputLength() int { return len(c.buffered) }
func (c *stubConn) ConnectedSeconds() int64   { return 0 }
func (c *stubConn) IdleSeconds() int64        { return 0 }
func (c *stubConn) GetResolvedName() string   { return "" }
func (c *stubConn) ListenerPort() (int64, bool) {
	return c.listenerPort, c.listenerPortSet
}
func (c *stubConn) LastInputTaskID() int64 { return c.lastInputTaskID }
func (c *stubConn) IsOutbound() bool       { return c.outbound }

type stubConnManager struct {
	conn        Connection
	listen      int
	infos       []listener.Info
	added       listener.Spec
	listenErr   error
	removed     listener.Descriptor
	boots       []types.ObjID
	switches    []stubSwitch
	switchedOld types.ObjID
	switchedNew types.ObjID
	dialed      OutboundConnection
	dialErr     error
	dial        func(context.Context) error
	nameLookups int
	lookup      func(context.Context) (string, error)
}

type stubSwitch struct {
	oldPlayer types.ObjID
	newPlayer types.ObjID
	silent    bool
}

func (m *stubConnManager) GetConnection(player types.ObjID) Connection { return m.conn }
func (m *stubConnManager) ConnectedPlayers(showAll bool) []types.ObjID { return []types.ObjID{7} }
func (m *stubConnManager) BootPlayer(player types.ObjID) error {
	m.boots = append(m.boots, player)
	if m.conn != nil {
		_ = m.conn.Send("*** Disconnected ***")
	}
	return nil
}
func (m *stubConnManager) RecyclePlayer(player types.ObjID) error { return nil }
func (m *stubConnManager) SwitchPlayerWithOptions(oldPlayer, newPlayer types.ObjID, silent bool) error {
	m.switches = append(m.switches, stubSwitch{oldPlayer: oldPlayer, newPlayer: newPlayer, silent: silent})
	m.switchedOld = oldPlayer
	m.switchedNew = newPlayer
	return nil
}
func (m *stubConnManager) GetListenPort() int { return m.listen }
func (m *stubConnManager) ListenerInfos() []listener.Info {
	if m.infos != nil {
		return m.infos
	}
	return []listener.Info{{
		Object:   0,
		Port:     int64(m.listen),
		Protocol: listener.ProtocolTCP,
	}}
}
func (m *stubConnManager) AddListener(spec listener.Spec) (listener.Descriptor, error) {
	m.added = spec
	if m.listenErr != nil {
		return listener.Descriptor{}, m.listenErr
	}
	return listener.Descriptor{
		Protocol: listener.NormalizeProtocol(spec.Protocol),
		Port:     spec.Port,
		IPv6:     spec.IPv6,
		Path:     spec.Path,
	}, nil
}
func (m *stubConnManager) RemoveListener(desc listener.Descriptor) error {
	m.removed = desc
	return nil
}
func (m *stubConnManager) OpenNetworkConnection(ctx context.Context, request OutboundConnection) (types.ObjID, error) {
	m.dialed = request
	if m.dial != nil {
		return types.ObjNothing, m.dial(ctx)
	}
	if m.dialErr != nil {
		return types.ObjNothing, m.dialErr
	}
	return types.ObjID(-8), nil
}
func (m *stubConnManager) ConnectionNameLookup(ctx context.Context, player types.ObjID, rewrite bool) (string, error) {
	if m.lookup != nil {
		return m.lookup(ctx)
	}
	m.nameLookups++
	return "lookup", nil
}

func TestNotifyReturnAndProgrammerPermissions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		connected  bool
		deferred   bool
		wizard     bool
		programmer types.ObjID
		wantError  types.ErrorCode
	}{
		{name: "connected self", connected: true, programmer: 7},
		{name: "connected wizard", connected: true, wizard: true, programmer: 3},
		{name: "deferred self", connected: true, deferred: true, programmer: 7},
		{name: "connected other programmer", connected: true, programmer: 3, wantError: types.E_PERM},
		{name: "deferred other programmer", connected: true, deferred: true, programmer: 3, wantError: types.E_PERM},
		{name: "disconnected self", programmer: 7},
		{name: "disconnected wizard", wizard: true, programmer: 3},
		{name: "disconnected other programmer", programmer: 3, wantError: types.E_PERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &stubConn{id: 7}
			var manager ConnectionManager
			if tc.connected {
				manager = &stubConnManager{conn: conn}
			}
			ctx := ctxWithConnManager(manager)
			ctx.Player = 7 // Authority must follow Programmer, even on this player's socket.
			ctx.Programmer = tc.programmer
			setProgrammerWizard(ctx.Context, tc.wizard)
			if tc.deferred {
				ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
			}
			res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(7), types.NewStr("hello")})
			if res.Error != tc.wantError {
				t.Fatalf("notify error = %v, want %v", res.Error, tc.wantError)
			}
			if tc.wantError != types.E_NONE {
				if len(conn.sent) != 0 || len(ctx.PendingEffects) != 0 {
					t.Fatal("denied notification produced output or pending effects")
				}
				return
			}
			if res.Val.Type() != types.TYPE_INT || res.Val.Int() != 1 {
				t.Fatalf("notify = %v, want integer 1", res.Val)
			}
			if tc.connected {
				FlushPendingEffects(ctx)
				if len(conn.sent) != 1 || conn.sent[0] != "hello" {
					t.Fatalf("sent = %#v, want hello", conn.sent)
				}
			}
		})
	}
}

// A task's committed lines for one connection reach it in one call, so the
// transport can write them together (one WebSocket message per command).
func TestCommittedNotificationsReachConnectionTogether(t *testing.T) {
	conn := &stubConn{id: 7}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	ctx.Player = 7
	ctx.Programmer = 7
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	for _, line := range []string{"one", "two", "three"} {
		if res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(7), types.NewStr(line)}); res.IsError() {
			t.Fatalf("notify failed: %v", res.Error)
		}
	}
	FlushPendingEffects(ctx)
	if len(conn.notificationCalls) != 1 || conn.notificationCalls[0] != 3 {
		t.Fatalf("SendNotification calls = %v, want one call with 3 notes", conn.notificationCalls)
	}
	if strings.Join(conn.sent, ",") != "one,two,three" {
		t.Fatalf("sent = %#v", conn.sent)
	}
}

func TestConnectionOptionReadYourWritesAndDiscard(t *testing.T) {
	conn := &stubConn{id: 7}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	ctx.Player, ctx.Programmer = 7, 7
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()
	args := []types.Value{types.NewObj(7), types.NewStr("binary")}
	set := func() {
		t.Helper()
		if res := admitTestBuiltin("set_connection_option", ctx, append(args, types.NewInt(1))); res.IsError() || ctx.IrreversibleSideEffect {
			t.Fatalf("write crossed the boundary: %+v", res)
		}
		for _, name := range []string{"connection_option", "connection_options"} {
			if res := admitTestBuiltin(name, ctx, args); res.IsError() || !res.Val.Truthy() {
				t.Fatalf("%s missed staged binary mode: %+v", name, res)
			}
		}
		if ctx.Session.ConnectionOptionTruthy(7, "binary") {
			t.Fatal("uncommitted write visible to another task")
		}
	}
	set()
	DiscardPendingEffects(ctx)
	if res := admitTestBuiltin("connection_option", ctx, args); res.IsError() || res.Val.Truthy() {
		t.Fatalf("discard did not restore binary mode: %+v", res)
	}
	set()
	FlushPendingEffects(ctx)
	if !ctx.Session.ConnectionOptionTruthy(7, "binary") {
		t.Fatal("committed binary mode missing")
	}
}

func TestNotifyDefersOutputUntilTransactionFlush(t *testing.T) {
	conn := &stubConn{id: 7}
	store := dbstore.NewStore()
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	ctx.Player = 7
	ctx.Programmer = 7
	ctx.StoreTxn = store.BeginSnapshot(0)

	res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(7), types.NewStr("hello")})
	if res.IsError() {
		t.Fatalf("notify failed: %v", res.Error)
	}
	if len(conn.sent) != 0 {
		t.Fatalf("sent before flush = %#v, want none", conn.sent)
	}
	if len(ctx.PendingEffects) != 1 || ctx.PendingEffects[0].Kind != task.PendingEffectNotification {
		t.Fatalf("pending effects = %#v, want one notification", ctx.PendingEffects)
	}

	FlushPendingEffects(ctx)
	if len(conn.sent) != 1 || conn.sent[0] != "hello" {
		t.Fatalf("sent after flush = %#v, want hello", conn.sent)
	}
	if len(ctx.PendingEffects) != 0 {
		t.Fatalf("pending effects after flush = %d, want 0", len(ctx.PendingEffects))
	}
}

func TestBufferedOutputLengthIncludesPendingNotifications(t *testing.T) {
	for _, test := range []struct {
		name      string
		message   string
		noNewline int64
		binary    int64
		wantBytes int64
	}{
		{name: "CRLF", message: "abc", wantBytes: 5},
		{name: "no newline", message: "abc", noNewline: 1, wantBytes: 3},
		{name: "UTF-8 bytes", message: "\u00e9", wantBytes: 4},
		{name: "empty line", wantBytes: 2},
		{name: "empty unframed", noNewline: 1},
		{name: "decoded binary", message: "~41~42", binary: 1, wantBytes: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			conn := &stubConn{id: 7}
			ctx := ctxWithConnManager(&stubConnManager{conn: conn})
			ctx.Player = -8
			setProgrammerWizard(ctx.Context, true)
			ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
			ctx.Session.setConnectionOption(conn.ConnectionID(), nil, "binary", types.NewInt(test.binary))
			for i := int64(1); i <= 2; i++ {
				res := admitTestBuiltin("notify", ctx, []types.Value{
					types.NewObj(-8), types.NewStr(test.message), types.NewInt(1), types.NewInt(test.noNewline),
				})
				if res.IsError() {
					t.Fatalf("notify %d failed: %v", i, res.Error)
				}
				after := admitTestBuiltin("buffered_output_length", ctx, []types.Value{types.NewObj(-8)})
				if after.IsError() || after.Val.Int() != i*test.wantBytes {
					t.Fatalf("buffered_output_length after notify %d = %v, error %v, want %d", i, after.Val, after.Error, i*test.wantBytes)
				}
			}
			ctx.Session.setConnectionOption(conn.ConnectionID(), nil, "binary", types.NewInt(0))
			if res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(-9), types.NewStr("other player")}); res.IsError() {
				t.Fatalf("other-player notify failed: %v", res.Error)
			}
			after := admitTestBuiltin("buffered_output_length", ctx, []types.Value{types.NewObj(-8)})
			if after.IsError() || after.Val.Int() != 2*test.wantBytes {
				t.Fatalf("buffered_output_length after option change and other-player notify = %v, error %v, want %d", after.Val, after.Error, 2*test.wantBytes)
			}
			if len(conn.sent) != 0 || len(conn.buffered) != 0 {
				t.Fatalf("output before transaction flush: sent=%q buffered=%q", conn.sent, conn.buffered)
			}
		})
	}
}

func TestNoFlushNotifyDropsLineThatOverflowsQueuedOutput(t *testing.T) {
	conn := &stubConn{id: 7}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	ctx.Player = 7
	ctx.Programmer = 7
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	// 65536 bytes plus CRLF exceed the default max_queued_output of 65536.
	big := types.NewStr(strings.Repeat("x", 65536))
	notify := func(message types.Value, noFlush int64) int64 {
		t.Helper()
		res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(7), message, types.NewInt(noFlush)})
		if res.IsError() {
			t.Fatalf("notify failed: %v", res.Error)
		}
		return res.Val.Int()
	}

	if got := notify(big, 1); got != 1 {
		t.Fatalf("oversized no_flush notify on empty queue = %d, want 1", got)
	}
	if got := notify(big, 1); got != 0 {
		t.Fatalf("oversized no_flush notify on non-empty queue = %d, want 0", got)
	}
	if got := notify(types.NewStr("small"), 1); got != 1 {
		t.Fatalf("small no_flush notify on non-empty queue = %d, want 1", got)
	}
	if got := notify(big, 0); got != 1 {
		t.Fatalf("oversized flushing notify on non-empty queue = %d, want 1", got)
	}
	if len(ctx.PendingEffects) != 3 {
		t.Fatalf("pending effects = %d, want 3 (the dropped line is not queued)", len(ctx.PendingEffects))
	}

	FlushPendingEffects(ctx)
	if len(conn.buffered) != 0 || len(conn.sent) != 3 || conn.sent[0] != big.Str() || conn.sent[1] != "small" || conn.sent[2] != big.Str() {
		t.Fatalf("after publication: sent=%d buffered=%d, want all three accepted lines in order", len(conn.sent), len(conn.buffered))
	}
}

func TestNoFlushNotifyCountsConnectionBufferAsQueuedOutput(t *testing.T) {
	conn := &stubConn{id: 7, buffered: []string{"waiting"}}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	ctx.Player = 7
	ctx.Programmer = 7
	big := types.NewStr(strings.Repeat("x", 65536))

	res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(7), big, types.NewInt(1)})
	if res.IsError() || res.Val.Int() != 0 {
		t.Fatalf("oversized no_flush notify behind buffered output = %v, error %v, want 0", res.Val, res.Error)
	}
	if len(conn.buffered) != 1 {
		t.Fatalf("buffered = %d lines, want only the earlier line", len(conn.buffered))
	}
}

func TestNotifySendsAcceptedNoFlushOutputAtPublication(t *testing.T) {
	conn := &stubConn{id: 7}
	store := dbstore.NewStore()
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	ctx.Player = 7
	ctx.Programmer = 7
	ctx.StoreTxn = store.BeginSnapshot(0)

	res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(7), types.NewStr("held"), types.NewInt(1)})
	if res.IsError() {
		t.Fatalf("notify failed: %v", res.Error)
	}
	if len(conn.sent) != 0 || len(conn.buffered) != 0 {
		t.Fatalf("before publication: sent=%q buffered=%q, want no output", conn.sent, conn.buffered)
	}

	FlushPendingEffects(ctx)
	if len(conn.buffered) != 0 || len(conn.sent) != 1 || conn.sent[0] != "held" {
		t.Fatalf("after publication: sent=%q buffered=%q, want held delivered", conn.sent, conn.buffered)
	}
}

func TestDiscardPendingNotificationsDropsDeferredNotify(t *testing.T) {
	conn := &stubConn{id: 7}
	store := dbstore.NewStore()
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	ctx.Player = 7
	ctx.Programmer = 7
	ctx.StoreTxn = store.BeginSnapshot(0)

	res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(7), types.NewStr("discard")})
	if res.IsError() {
		t.Fatalf("notify failed: %v", res.Error)
	}

	DiscardPendingEffects(ctx)
	if len(ctx.PendingEffects) != 0 {
		t.Fatalf("pending effects after discard = %d, want 0", len(ctx.PendingEffects))
	}
	if len(conn.sent) != 0 || len(conn.buffered) != 0 {
		t.Fatalf("connection output after discard sent=%#v buffered=%#v, want none", conn.sent, conn.buffered)
	}
}

func TestBootPlayerDefersUntilAfterNotifications(t *testing.T) {
	conn := &stubConn{id: 7}
	manager := &stubConnManager{conn: conn}
	store := dbstore.NewStore()
	ctx := ctxWithConnManager(manager)
	ctx.Player = 7
	ctx.Programmer = 7
	setProgrammerWizard(ctx.Context, true)
	ctx.StoreTxn = store.BeginSnapshot(0)

	res := admitTestBuiltin("notify", ctx, []types.Value{types.NewObj(7), types.NewStr("before")})
	if res.IsError() {
		t.Fatalf("notify failed: %v", res.Error)
	}
	res = admitTestBuiltin("boot_player", ctx, []types.Value{types.NewObj(7)})
	if res.IsError() {
		t.Fatalf("boot_player failed: %v", res.Error)
	}
	if len(conn.sent) != 0 {
		t.Fatalf("sent before flush = %#v, want none", conn.sent)
	}
	if len(manager.boots) != 0 {
		t.Fatalf("boots before flush = %#v, want none", manager.boots)
	}

	FlushPendingEffects(ctx)
	if len(manager.boots) != 1 || manager.boots[0] != 7 {
		t.Fatalf("boots after flush = %#v, want [7]", manager.boots)
	}
	if len(conn.sent) != 2 || conn.sent[0] != "before" || conn.sent[1] != "*** Disconnected ***" {
		t.Fatalf("sent after flush = %#v, want notify then disconnect", conn.sent)
	}
}

func TestSwitchPlayerDefersUntilTransactionFlush(t *testing.T) {
	manager := &stubConnManager{conn: &stubConn{id: 7}}
	store := dbstore.NewStore()
	addTxnObject(t, store, 8, 8, dbstore.FlagUser)
	addTxnObject(t, store, testWizardProgrammer, testWizardProgrammer, dbstore.FlagWizard)
	ctx := ctxWithConnManager(manager)
	ctx.Programmer = testWizardProgrammer
	ctx.StoreTxn = store.BeginSnapshot(0)

	res := admitTestBuiltin("switch_player", ctx, []types.Value{types.NewObj(7), types.NewObj(8), types.NewInt(1)})
	if res.IsError() {
		t.Fatalf("switch_player failed: %v", res.Error)
	}
	if len(manager.switches) != 0 {
		t.Fatalf("switches before flush = %#v, want none", manager.switches)
	}
	if len(ctx.PendingEffects) != 1 || ctx.PendingEffects[0].Kind != task.PendingEffectConnectionSwitch {
		t.Fatalf("pending effects = %#v, want one switch", ctx.PendingEffects)
	}

	FlushPendingEffects(ctx)
	if len(manager.switches) != 1 {
		t.Fatalf("switches after flush = %#v, want one", manager.switches)
	}
	if manager.switches[0] != (stubSwitch{oldPlayer: 7, newPlayer: 8, silent: true}) {
		t.Fatalf("switch = %#v, want silent 7->8", manager.switches[0])
	}
	if len(ctx.PendingEffects) != 0 {
		t.Fatalf("pending effects after flush = %d, want 0", len(ctx.PendingEffects))
	}
}

func TestDiscardPendingConnectionSwitchesDropsDeferredSwitch(t *testing.T) {
	manager := &stubConnManager{conn: &stubConn{id: 7}}
	store := dbstore.NewStore()
	addTxnObject(t, store, 8, 8, dbstore.FlagUser)
	addTxnObject(t, store, testWizardProgrammer, testWizardProgrammer, dbstore.FlagWizard)
	ctx := ctxWithConnManager(manager)
	ctx.Programmer = testWizardProgrammer
	ctx.StoreTxn = store.BeginSnapshot(0)

	res := admitTestBuiltin("switch_player", ctx, []types.Value{types.NewObj(7), types.NewObj(8)})
	if res.IsError() {
		t.Fatalf("switch_player failed: %v", res.Error)
	}

	DiscardPendingEffects(ctx)
	if len(ctx.PendingEffects) != 0 {
		t.Fatalf("pending effects after discard = %d, want 0", len(ctx.PendingEffects))
	}
	if len(manager.switches) != 0 {
		t.Fatalf("switches after discard = %#v, want none", manager.switches)
	}
}

func TestSwitchPlayerReturnsNoValueOnSuccess(t *testing.T) {
	// switch_player requires the old player to have a live connection (it swaps
	// the player bound to that connection), so the stub must resolve one.
	manager := &stubConnManager{conn: &stubConn{id: 7}}

	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)
	addTxnObject(t, ctx.Store, 3, 3, dbstore.FlagUser)

	res := admitTestBuiltin("switch_player", ctx, []types.Value{
		types.NewObj(2),
		types.NewObj(3),
	})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_INT {
		t.Fatalf("got %T, want int no-value representation", res.Val)
	}
	if res.Val.Int() != 0 {
		t.Fatalf("got %d, want 0", res.Val.Int())
	}
	if manager.switchedOld != 2 || manager.switchedNew != 3 {
		t.Fatalf("switch called with (%d, %d), want (2, 3)", manager.switchedOld, manager.switchedNew)
	}
}

func TestConnectionNameFormats(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{
		conn: &stubConn{id: 7,
			remote:          "[::1]:4567",
			listenerPort:    7777,
			listenerPortSet: true,
		},
		listen: 7777,
	})
	ctx.Player = 7
	ctx.Programmer = 7

	// Contract per Toast bf_connection_name (server.cc), verified live
	// 2026-07-01 and captured in conformance connection_name_semantics.yaml:
	// no method → bare resolved name; method 1 → numeric IP; any other
	// method → "port <listen-port> from <host> [<ip>], port <remote-port>".
	cases := []struct {
		name string
		args []types.Value
		want string
	}{
		{
			name: "no_method_bare_name",
			args: []types.Value{types.NewObj(7)},
			want: "::1",
		},
		{
			name: "method_1_numeric_ip",
			args: []types.Value{types.NewObj(7), types.NewInt(1)},
			want: "::1",
		},
		{
			name: "method_0_full_legacy",
			args: []types.Value{types.NewObj(7), types.NewInt(0)},
			want: "port 7777 from ::1 [::1], port 4567",
		},
		{
			name: "method_2_full_legacy",
			args: []types.Value{types.NewObj(7), types.NewInt(2)},
			want: "port 7777 from ::1 [::1], port 4567",
		},
		{
			name: "method_negative_full_legacy",
			args: []types.Value{types.NewObj(7), types.NewInt(-1)},
			want: "port 7777 from ::1 [::1], port 4567",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := admitTestBuiltin("connection_name", ctx, tc.args)
			if res.IsError() {
				t.Fatalf("unexpected error: %v", res.Error)
			}
			if res.Val.Type() != types.TYPE_STR {
				t.Fatalf("expected string result, got %T", res.Val)
			}
			if res.Val.Str() != tc.want {
				t.Fatalf("got %q, want %q", res.Val.Str(), tc.want)
			}
		})
	}
}

func TestConnectionMetadataDistinguishesExplicitZeroListenerPort(t *testing.T) {
	tests := []struct {
		name            string
		listenerPortSet bool
		wantName        string
		wantSourcePort  int64
	}{
		{
			name:            "explicit descriptor zero",
			listenerPortSet: true,
			wantName:        "port 0 from 127.0.0.1 [127.0.0.1], port 4567",
			wantSourcePort:  0,
		},
		{
			name:            "unset metadata uses startup listener",
			listenerPortSet: false,
			wantName:        "port 7777 from 127.0.0.1 [127.0.0.1], port 4567",
			wantSourcePort:  7777,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := ctxWithConnManager(&stubConnManager{
				conn: &stubConn{id: 7,
					remote:          "127.0.0.1:4567",
					listenerPort:    0,
					listenerPortSet: tt.listenerPortSet,
				},
				listen: 7777,
			})

			nameResult := admitTestBuiltin("connection_name", ctx, []types.Value{
				types.NewObj(-1),
				types.NewInt(0),
			})
			if nameResult.IsError() {
				t.Fatalf("connection_name: unexpected error: %v", nameResult.Error)
			}
			if got := nameResult.Val.Str(); got != tt.wantName {
				t.Errorf("connection_name = %q, want %q", got, tt.wantName)
			}

			infoResult := admitTestBuiltin("connection_info", ctx, []types.Value{types.NewObj(-1)})
			if infoResult.IsError() {
				t.Fatalf("connection_info: unexpected error: %v", infoResult.Error)
			}
			sourcePort, ok := infoResult.Val.MapGet(types.NewStr("source_port"))
			if !ok {
				t.Fatal("connection_info omitted source_port")
			}
			if got := sourcePort.Int(); got != tt.wantSourcePort {
				t.Errorf("connection_info source_port = %d, want %d", got, tt.wantSourcePort)
			}
		})
	}
}

func TestListenBuildsListenerSpecFromOptions(t *testing.T) {
	manager := &stubConnManager{}

	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)
	addTxnObject(t, ctx.Store, 42, 42)

	res := builtinListen(ctx, []types.Value{
		types.NewObj(42),
		types.NewInt(8888),
		types.NewMap([][2]types.Value{
			{types.NewStr("protocol"), types.NewStr("tcp")},
			{types.NewStr("interface"), types.NewStr("127.0.0.1")},
			{types.NewStr("ipv6"), types.NewInt(0)},
			{types.NewStr("print-messages"), types.NewInt(1)},
		}),
	})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_INT || res.Val.Int() != 8888 {
		t.Fatalf("got %v (%T), want TCP port 8888", res.Val, res.Val)
	}
	if manager.added.Object != 42 ||
		manager.added.Port != 8888 ||
		manager.added.Protocol != listener.ProtocolTCP ||
		manager.added.Interface != "127.0.0.1" ||
		manager.added.IPv6 ||
		!manager.added.PrintMessages {
		t.Fatalf("unexpected spec: %+v", manager.added)
	}
}

func TestRuntimeListenerZeroDescriptorFlowsThroughBuiltins(t *testing.T) {
	manager := &stubConnManager{
		infos: []listener.Info{{
			Object:   42,
			Port:     0,
			Protocol: listener.ProtocolTCP,
		}},
	}
	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)
	addTxnObject(t, ctx.Store, 42, 42)

	t.Run("listen returns requested descriptor", func(t *testing.T) {
		res := builtinListen(ctx, []types.Value{
			types.NewObj(42),
			types.NewInt(0),
			types.NewMap([][2]types.Value{{
				types.NewStr("interface"), types.NewStr("127.0.0.1"),
			}}),
		})
		if res.IsError() {
			t.Fatalf("listen(player, 0, options): %v", res.Error)
		}
		if res.Val.Type() != types.TYPE_INT || res.Val.Int() != 0 {
			t.Errorf("listen(player, 0, options) = %v, want descriptor 0", res.Val)
		}
	})

	t.Run("listeners exposes requested descriptor", func(t *testing.T) {
		res := admitTestBuiltin("listeners", ctx, []types.Value{types.NewInt(0)})
		if res.IsError() {
			t.Fatalf("listeners(0): %v", res.Error)
		}
		if res.Val.Type() != types.TYPE_LIST || res.Val.Len() != 1 {
			t.Fatalf("listeners(0) = %v, want one entry", res.Val)
		}
		port, ok := res.Val.Get(1).MapGet(types.NewStr("port"))
		if !ok || port.Int() != 0 {
			t.Errorf("listeners(0) port = %v, want 0", port)
		}
	})

	t.Run("unlisten accepts requested descriptor", func(t *testing.T) {
		res := builtinUnlisten(ctx, []types.Value{types.NewInt(0)})
		if res.IsError() {
			t.Fatalf("unlisten(0): %v", res.Error)
		}
		want := listener.Descriptor{Protocol: listener.ProtocolTCP, Port: 0}
		if !listenerDescriptorEqual(manager.removed, want) {
			t.Errorf("unlisten(0) removed %+v, want %+v", manager.removed, want)
		}
	})
}

func TestListenBuildsIPv6ListenerSpec(t *testing.T) {
	manager := &stubConnManager{}

	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)
	addTxnObject(t, ctx.Store, 42, 42)

	res := builtinListen(ctx, []types.Value{
		types.NewObj(42),
		types.NewInt(8888),
		types.NewMap([][2]types.Value{
			{types.NewStr("ipv6"), types.NewInt(1)},
		}),
	})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_MAP {
		t.Fatalf("got %T, want descriptor map", res.Val)
	}
	ipv6, _ := res.Val.MapGet(types.NewStr("ipv6"))
	if ipv6.Int() != 1 || !manager.added.IPv6 {
		t.Fatalf("unexpected ipv6 descriptor/spec: %s %+v", res.Val.String(), manager.added)
	}
}

func TestListenBuildsTLSListenerSpec(t *testing.T) {
	manager := &stubConnManager{}

	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)
	addTxnObject(t, ctx.Store, 42, 42)

	res := builtinListen(ctx, []types.Value{
		types.NewObj(42),
		types.NewInt(8889),
		types.NewMap([][2]types.Value{
			{types.NewStr("protocol"), types.NewStr(string(listener.ProtocolTLS))},
			{types.NewStr("certificate"), types.NewStr("server.crt")},
			{types.NewStr("key"), types.NewStr("server.key")},
		}),
	})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_MAP {
		t.Fatalf("got %T, want descriptor map", res.Val)
	}
	desc := res.Val
	protocol, _ := desc.MapGet(types.NewStr("protocol"))
	port, _ := desc.MapGet(types.NewStr("port"))
	if protocol.Str() != string(listener.ProtocolTLS) || port.Int() != 8889 {
		t.Fatalf("unexpected descriptor: %s", desc.String())
	}
	if manager.added.Protocol != listener.ProtocolTLS ||
		manager.added.TLSCertificatePath != "server.crt" ||
		manager.added.TLSKeyPath != "server.key" {
		t.Fatalf("unexpected spec: %+v", manager.added)
	}
}

func TestListenBuildsWebSocketListenerSpec(t *testing.T) {
	manager := &stubConnManager{}

	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)
	addTxnObject(t, ctx.Store, 42, 42)

	res := builtinListen(ctx, []types.Value{
		types.NewObj(42),
		types.NewInt(8890),
		types.NewMap([][2]types.Value{
			{types.NewStr("protocol"), types.NewStr(string(listener.ProtocolWebSocket))},
			{types.NewStr("path"), types.NewStr("/moo")},
		}),
	})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_MAP {
		t.Fatalf("got %T, want descriptor map", res.Val)
	}
	desc := res.Val
	protocol, _ := desc.MapGet(types.NewStr("protocol"))
	port, _ := desc.MapGet(types.NewStr("port"))
	path, _ := desc.MapGet(types.NewStr("path"))
	if protocol.Str() != string(listener.ProtocolWebSocket) ||
		port.Int() != 8890 ||
		path.Str() != "/moo" {
		t.Fatalf("unexpected descriptor: %s", desc.String())
	}
	if manager.added.Protocol != listener.ProtocolWebSocket || manager.added.Path != "/moo" {
		t.Fatalf("unexpected spec: %+v", manager.added)
	}
}

func TestUnlistenAcceptsListenerDescriptorMap(t *testing.T) {
	manager := &stubConnManager{}

	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)

	res := builtinUnlisten(ctx, []types.Value{
		types.NewMap([][2]types.Value{
			{types.NewStr("protocol"), types.NewStr(string(listener.ProtocolWebSocket))},
			{types.NewStr("port"), types.NewInt(8888)},
			{types.NewStr("path"), types.NewStr("/moo")},
		}),
	})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	want := listener.Descriptor{Protocol: listener.ProtocolWebSocket, Port: 8888, Path: "/moo"}
	if !listenerDescriptorEqual(manager.removed, want) {
		t.Fatalf("removed %+v, want %+v", manager.removed, want)
	}
}

func TestUnlistenSecondArgumentSelectsIPv6Descriptor(t *testing.T) {
	manager := &stubConnManager{}

	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)

	res := builtinUnlisten(ctx, []types.Value{types.NewInt(8888), types.NewInt(1)})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	want := listener.Descriptor{Protocol: listener.ProtocolTCP, Port: 8888, IPv6: true}
	if !listenerDescriptorEqual(manager.removed, want) {
		t.Fatalf("removed %+v, want %+v", manager.removed, want)
	}
}

// Toast gives an outbound handle the remote end as its destination and no
// source: "" and port 0 (network.cc network_open_connection, new_nhandle).
type tlsInfoConn struct {
	*stubConn
	version, cipher uint16
}

func (c tlsInfoConn) NegotiatedTLS() (uint16, uint16) { return c.version, c.cipher }

func TestConnectionInfoTLS(t *testing.T) {
	for _, tc := range []struct {
		version, cipher uint16
		protocol, suite string
	}{
		{tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, "TLSv1.3", "TLS_AES_128_GCM_SHA256"},
		{tls.VersionTLS12, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384, "TLSv1.2", "ECDHE-RSA-AES256-GCM-SHA384"},
		{tls.VersionTLS12, tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256, "TLSv1.2", "ECDHE-ECDSA-CHACHA20-POLY1305"},
		{tls.VersionTLS12, tls.TLS_RSA_WITH_AES_128_CBC_SHA, "TLSv1.2", "AES128-SHA"},
	} {
		conn := tlsInfoConn{&stubConn{id: 7}, tc.version, tc.cipher}
		ctx := ctxWithConnManager(&stubConnManager{conn: conn})
		res := admitTestBuiltin("connection_info", ctx, []types.Value{types.NewObj(-1)})
		info, ok := res.Val.MapGet(types.NewStr("TLS"))
		want := types.NewMap([][2]types.Value{
			{types.NewStr("active"), types.NewInt(1)},
			{types.NewStr("version"), types.NewStr(tc.protocol)},
			{types.NewStr("cyphersuite"), types.NewStr(tc.suite)},
		})
		if !ok || !info.Equal(want) {
			t.Fatalf("TLS = %v, want %v", info, want)
		}
	}
}

func TestConnectionInfoUsesOutboundEndpointMetadata(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{
		conn: &stubConn{id: 7,
			remote:   "127.0.0.1:8888",
			local:    "192.0.2.10:4567",
			outbound: true,
		},
		listen: 7777,
	})

	res := admitTestBuiltin("connection_info", ctx, []types.Value{types.NewObj(-1)})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	info := res.Val
	outbound, _ := info.MapGet(types.NewStr("outbound"))
	if tlsInfo, ok := info.MapGet(types.NewStr("TLS")); !ok || !tlsInfo.Equal(types.NewMap([][2]types.Value{{types.NewStr("active"), types.NewInt(0)}})) {
		t.Fatalf("plaintext TLS = %v", tlsInfo)
	}
	destinationPort, _ := info.MapGet(types.NewStr("destination_port"))
	sourcePort, _ := info.MapGet(types.NewStr("source_port"))
	sourceIP, _ := info.MapGet(types.NewStr("source_ip"))
	if outbound.Int() != 1 || destinationPort.Int() != 8888 || sourcePort.Int() != 0 || sourceIP.Str() != "" {
		t.Fatalf("unexpected outbound info: %s", info.String())
	}
}

func TestConnectionInfoReportsInboundLocalAddress(t *testing.T) {
	for _, tc := range []struct {
		name   string
		local  string
		remote string
		host   string
	}{
		{name: "IPv4", local: "192.0.2.10:8888", remote: "192.0.2.20:45555", host: "192.0.2.10"},
		{name: "IPv6", local: "[2001:db8::10]:8888", remote: "[2001:db8::20]:45555", host: "2001:db8::10"},
		{name: "no socket", remote: "pipe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &stubConn{id: 7, local: tc.local, remote: tc.remote, listenerPort: 0, listenerPortSet: true}
			ctx := ctxWithConnManager(&stubConnManager{conn: conn, listen: 7777})
			result := admitTestBuiltin("connection_info", ctx, []types.Value{types.NewObj(-1)})
			if result.IsError() {
				t.Fatalf("connection_info: %v", result.Error)
			}
			sourcePort, _ := result.Val.MapGet(types.NewStr("source_port"))
			sourceAddress, _ := result.Val.MapGet(types.NewStr("source_address"))
			sourceIP, _ := result.Val.MapGet(types.NewStr("source_ip"))
			if sourceAddress.Str() != tc.host || sourceIP.Str() != tc.host || sourcePort.Int() != 0 {
				t.Fatalf("connection_info = %s, want source host %q and explicit port 0", result.Val, tc.host)
			}
		})
	}
}

func TestListenersIncludesProtocolMetadataAndFiltersByDescriptor(t *testing.T) {
	manager := &stubConnManager{
		infos: []listener.Info{
			{
				Object:        5,
				Port:          8888,
				Protocol:      listener.ProtocolWebSocket,
				Path:          "/moo",
				PrintMessages: true,
			},
			{
				Object:   6,
				Port:     8888,
				Protocol: listener.ProtocolTCP,
			},
		},
	}

	ctx := ctxWithConnManager(manager)
	res := admitTestBuiltin("listeners", ctx, []types.Value{
		types.NewMap([][2]types.Value{
			{types.NewStr("protocol"), types.NewStr(string(listener.ProtocolWebSocket))},
			{types.NewStr("port"), types.NewInt(8888)},
			{types.NewStr("path"), types.NewStr("/moo")},
		}),
	})
	if res.IsError() {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_LIST {
		t.Fatalf("got %T, want list", res.Val)
	}
	list := res.Val
	if list.Len() != 1 {
		t.Fatalf("got %d entries, want 1", list.Len())
	}
	if list.Get(1).Type() != types.TYPE_MAP {
		t.Fatalf("got %T, want map", list.Get(1))
	}
	entry := list.Get(1)
	protocol, _ := entry.MapGet(types.NewStr("protocol"))
	path, _ := entry.MapGet(types.NewStr("path"))
	tlsValue, _ := entry.MapGet(types.NewStr("TLS"))
	if protocol.Str() != string(listener.ProtocolWebSocket) ||
		path.Str() != "/moo" ||
		tlsValue.Int() != 0 {
		t.Fatalf("unexpected listener entry: %s", entry.String())
	}
}

func TestFlushCommandMatchesCaseInsensitivelyAndClearsPendingCommands(t *testing.T) {
	player := types.ObjID(424243)
	r := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: int64(player)}}).Session

	r.setConnectionOption(int64(player), nil, "hold-input", types.NewInt(1))
	r.setConnectionOption(int64(player), nil, "flush-command", types.NewStr(".flush"))
	if handled, _ := r.HandleHeldInput(player, int64(player), "auditflush first", false); !handled {
		t.Fatal("first command was not held")
	}
	if handled, _ := r.HandleHeldInput(player, int64(player), "auditflush second", false); !handled {
		t.Fatal("second command was not held")
	}
	handled, flushed := r.HandleHeldInput(player, int64(player), ".FlUsH", false)
	if !handled {
		t.Fatal("mixed-case flush command was not handled")
	}
	if len(flushed) != 2 || flushed[0] != "auditflush first" || flushed[1] != "auditflush second" {
		t.Fatalf("flushed commands = %q, want queued commands in input order", flushed)
	}
	if pending := r.drainHeldCommands(player); len(pending) != 0 {
		t.Fatalf("pending commands after mixed-case flush = %q, want none", pending)
	}
}
