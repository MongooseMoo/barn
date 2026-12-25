package server

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"

	"github.com/coder/websocket"
)

// badAddrTransport is a Transport whose RemoteAddr returns an unparseable address.
// Used to probe error-handling paths in ConnectionNameLookup.
type badAddrTransport struct{}

func (badAddrTransport) ReadLine() (string, error)      { return "", io.EOF }
func (badAddrTransport) WriteOutput(string, bool) error { return nil }
func (badAddrTransport) Close() error                   { return nil }
func (badAddrTransport) RemoteAddr() string             { return "not-a-valid-addr" }

func TestLoginWithoutCallbackStaysPrelogin(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	// Listener object (#10) intentionally has NO do_login_command verb.
	addTestObject(t, store, 10, dbstore.FlagWizard)

	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	s := NewInputProcessor(store, rt)
	cm := NewConnectionManager(0)
	s.SetConnectionManager(cm)
	conn := cm.NewConnectionFromTransport(stubTransport{})
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetListener(10, 7789, true)

	s.dispatchLoginCommand(conn, types.ObjID(-conn.ID), "hello")
	if player := conn.inputPlayer(); conn.IsLoggedIn() || player != types.ObjID(-conn.ID) {
		t.Fatalf("connection with no login callback has player #%d, want pre-login connection identity", player)
	}
}

// TestReview_ConnectionNameLookupFailedLookupDoesNotRewrite pins the true
// ToastStunt contract for connection_name_lookup when reverse DNS fails:
//   - the call returns the deterministic numeric fallback (the raw host) with
//     NO error surfaced to MOO (Toast: network.cc:985,1593 — get_ntop / keep
//     existing name; only a missing connection is an error), and
//   - the cached connection name is NOT rewritten on a failed lookup (Toast
//     gates the rewrite on lookup success, server.cc:2980 `status == 0`).
//
// The previous code silently discarded net.LookupAddr's error and rewrote the
// stored name to the numeric fallback on EVERY failure, corrupting the value
// later returned by connection_name(). This test fails against that code.
func TestReview_ConnectionNameLookupFailedLookupDoesNotRewrite(t *testing.T) {
	cm := NewConnectionManager(7777)
	conn := cm.NewConnectionFromTransport(badAddrTransport{})

	// The remote addr "not-a-valid-addr" makes net.SplitHostPort and the
	// reverse net.LookupAddr fail in-process (no network).
	name, err := cm.ConnectionNameLookup(context.Background(), types.ObjID(-conn.ID), true /* rewrite */)
	if err != nil {
		t.Fatalf(
			"ConnectionNameLookup surfaced an error for a failed reverse lookup: %v; "+
				"Toast falls back to the numeric host without raising to MOO "+
				"(only a missing connection is an error)",
			err,
		)
	}
	if name != "not-a-valid-addr" {
		t.Fatalf(
			"ConnectionNameLookup returned %q; expected the deterministic numeric "+
				"fallback %q on a failed reverse lookup", name, "not-a-valid-addr",
		)
	}

	// The decisive assertion: a FAILED lookup must not overwrite the cached
	// connection name (Toast skips the rewrite unless status == 0). Old code
	// called SetResolvedName(resolved) unconditionally, leaving it set here.
	if got := conn.GetResolvedName(); got != "" {
		t.Fatalf(
			"failed reverse lookup rewrote the cached connection name to %q: "+
				"net.LookupAddr's error was silently discarded and the rewrite ran "+
				"anyway (connection_manager.go), diverging from Toast which only "+
				"rewrites on a successful lookup (server.cc:2980)", got,
		)
	}
}

// blockingWSConn is an in-process stand-in for *websocket.Conn whose Read
// parks until its context is cancelled — exactly how coder/websocket's real
// Read behaves. It lets us assert the wake contract without an HTTP handshake
// or a real port bind.
type blockingWSConn struct {
	reading chan struct{} // closed when Read first parks
	once    sync.Once
}

func (c *blockingWSConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	c.once.Do(func() { close(c.reading) })
	<-ctx.Done()
	return websocket.MessageText, nil, ctx.Err()
}

func (c *blockingWSConn) Write(context.Context, websocket.MessageType, []byte) error { return nil }
func (c *blockingWSConn) Close(websocket.StatusCode, string) error                   { return nil }
func (c *blockingWSConn) CloseNow() error                                            { return nil }

// TestReview_WebSocketWakeReaderInterruptsBlockedRead pins the transport's
// explicit cancellation contract independently of connection mode selection.
func TestReview_WebSocketWakeReaderInterruptsBlockedRead(t *testing.T) {
	fake := &blockingWSConn{reading: make(chan struct{})}
	wst := NewWebSocketTransport(fake, "test:1234")

	done := make(chan error, 1)
	go func() {
		_, err := wst.ReadLine()
		done <- err
	}()

	// Ensure the read is actually parked inside conn.Read(ctx) before we wake it.
	select {
	case <-fake.reading:
	case <-time.After(2 * time.Second):
		t.Fatal("read never started")
	}

	wst.WakeReader()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("blocked WebSocket read returned nil error after WakeReader; expected interruption")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WakeReader did not cancel the blocked WebSocket read context")
	}

	// Secondary: the deadline is stamped so a read starting after the wake also
	// returns immediately (matches TCPTransport's SetReadDeadline(time.Now())).
	if d := wst.readDeadline(); d.IsZero() {
		t.Fatal("WakeReader left readDeadline at zero")
	}
}
