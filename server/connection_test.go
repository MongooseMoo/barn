package server

import (
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/types"
)

type stubTransport struct{}

func (stubTransport) ReadLine() (string, error)      { return "", io.EOF }
func (stubTransport) WriteOutput(string, bool) error { return nil }
func (stubTransport) Close() error                   { return nil }
func (stubTransport) RemoteAddr() string             { return "127.0.0.1:7777" }

type failOnceTransport struct {
	failAt int
	writes []string
}

func (t *failOnceTransport) ReadLine() (string, error) { return "", io.EOF }
func (t *failOnceTransport) WriteOutput(line string, newline bool) error {
	t.writes = append(t.writes, line)
	if len(t.writes) == t.failAt {
		return errors.New("transient write failure")
	}
	return nil
}
func (t *failOnceTransport) Close() error       { return nil }
func (t *failOnceTransport) RemoteAddr() string { return "127.0.0.1:7777" }

func TestFlushResumesAfterPartialWriteFailure(t *testing.T) {
	transport := &failOnceTransport{failAt: 3}
	conn := NewConnection(1, transport)
	for _, line := range []string{"one", "two", "three", "four"} {
		conn.Buffer(line)
	}

	if err := conn.Flush(); err == nil {
		t.Fatal("first Flush() error = nil, want transient write failure")
	}
	if got := conn.BufferedOutputLength(); got != 13 {
		t.Fatalf("buffered bytes after failed Flush() = %d, want 13", got)
	}

	if err := conn.Flush(); err != nil {
		t.Fatalf("second Flush(): %v", err)
	}
	if got := conn.BufferedOutputLength(); got != 0 {
		t.Fatalf("buffered bytes after successful retry = %d, want 0", got)
	}
	wantWrites := []string{"one", "two", "three", "three", "four"}
	if !reflect.DeepEqual(transport.writes, wantWrites) {
		t.Fatalf("WriteLine() calls = %q, want %q", transport.writes, wantWrites)
	}
}

func TestSwitchPlayerDisconnectDoesNotRestoreClosedConnection(t *testing.T) {
	_, cm, processor := connectionOptionIdentityFixture(t)
	player := types.ObjID(2)

	mainConn := cm.NewConnectionFromTransport(stubTransport{})
	t.Cleanup(func() { _ = mainConn.Close() })
	if err := cm.SwitchPlayer(types.ObjID(-mainConn.ID), player); err != nil {
		t.Fatalf("switch main connection: %v", err)
	}

	secondConn := cm.NewConnectionFromTransport(stubTransport{})
	t.Cleanup(func() { _ = secondConn.Close() })
	if err := cm.SwitchPlayer(types.ObjID(-secondConn.ID), player); err != nil {
		t.Fatalf("switch second connection: %v", err)
	}

	if got := cm.GetConnection(player); got != secondConn {
		t.Fatalf("active connection = %v, want second connection", got)
	}

	if mainConn.ctx.Err() == nil {
		t.Fatal("superseded connection remains open")
	}
	processor.processDisconnect(command.InputEvent{ConnID: mainConn.ID, IsDisconnect: true})
	if got := cm.GetConnection(player); got != secondConn {
		t.Fatalf("active connection after stale disconnect = %v, want second connection", got)
	}
	processor.processDisconnect(command.InputEvent{ConnID: secondConn.ID, IsDisconnect: true})
	if got := cm.GetConnection(player); got != nil {
		t.Fatalf("active connection after disconnect = %v, want none", got)
	}
}

// TestProxiedIPRewritesRemoteAddr: after a trusted proxy's PROXY line,
// RemoteAddr reports the announced client IP with the real remote port, and
// the name and server port are rewritten (Toast rewrite_connection_name).
func TestProxiedIPRewritesRemoteAddr(t *testing.T) {
	conn := NewConnection(1, stubTransport{})
	if got := conn.RemoteAddr(); got != "127.0.0.1:7777" {
		t.Fatalf("pre-proxy RemoteAddr = %q, want 127.0.0.1:7777", got)
	}
	conn.RewriteProxyName("203.0.113.5", 8888)
	if got := conn.RemoteAddr(); got != "203.0.113.5:7777" {
		t.Fatalf("post-proxy RemoteAddr = %q, want 203.0.113.5:7777", got)
	}
	if got := conn.GetResolvedName(); got != "203.0.113.5" {
		t.Fatalf("post-proxy name = %q, want 203.0.113.5", got)
	}
	if got, ok := conn.ListenerPort(); !ok || got != 8888 {
		t.Fatalf("post-proxy server port = %d, %t, want 8888, true", got, ok)
	}
}

func TestBufferedOutputLengthTracksQueuedBytes(t *testing.T) {
	conn := NewConnection(1, stubTransport{})

	if err := conn.Send("immediate"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if got := conn.BufferedOutputLength(); got != 0 {
		t.Fatalf("BufferedOutputLength after Send = %d, want 0", got)
	}

	conn.Buffer("first")
	conn.Buffer("second")
	if got := conn.BufferedOutputLength(); got != 15 {
		t.Fatalf("BufferedOutputLength before Flush = %d, want 15", got)
	}

	if err := conn.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if got := conn.BufferedOutputLength(); got != 0 {
		t.Fatalf("BufferedOutputLength after Flush = %d, want 0", got)
	}
}
