package server

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

type deadlineProbeTransport struct {
	deadline   time.Time
	recordedAt time.Time
}

func (t *deadlineProbeTransport) ReadLine() (string, error)      { return "", io.EOF }
func (t *deadlineProbeTransport) WriteOutput(string, bool) error { return nil }
func (t *deadlineProbeTransport) Close() error                   { return nil }
func (t *deadlineProbeTransport) RemoteAddr() string             { return "127.0.0.1:7777" }

func (t *deadlineProbeTransport) SetReadDeadline(deadline time.Time) error {
	t.deadline = deadline
	t.recordedAt = time.Now()
	return nil
}

func TestUnauthenticatedReadDeadlineUsesToastStrictSecondBoundary(t *testing.T) {
	store := dbstore.NewStore()
	rt := engine.NewRuntime(store)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	cm.connectTimeout = 3 * time.Second
	processor.SetConnectionManager(cm)
	processor.Start()
	defer processor.Stop()

	transport := &deadlineProbeTransport{}
	conn := cm.NewConnectionFromTransport(transport)
	processor.HandleConnection(conn)

	remaining := transport.deadline.Sub(transport.recordedAt)
	if remaining <= cm.connectTimeout || remaining > cm.connectTimeout+time.Second {
		t.Fatalf("read deadline remaining = %v, want Toast strict-second window (%v, %v]",
			remaining, cm.connectTimeout, cm.connectTimeout+time.Second)
	}
}

func TestUnauthenticatedReadDeadlineUsesListenerServerOptions(t *testing.T) {
	for _, test := range []struct {
		name   string
		option types.Value
		want   time.Duration
	}{
		{name: "system fallback", option: types.None, want: 9 * time.Second},
		{name: "listener override", option: types.NewInt(2), want: 2 * time.Second},
		{name: "zero disables timeout", option: types.NewInt(0)},
		{name: "negative integer disables timeout", option: types.NewInt(-1)},
		{name: "non-integer disables timeout", option: types.NewStr("2")},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := dbstore.NewStore()
			system := addTestObject(t, store, 0, dbstore.FlagWizard)
			listener := addTestObject(t, store, 10, 0)
			tx := store.DirectTxn()
			for object, timeout := range map[types.ObjID]types.Value{system: types.NewInt(9), listener: test.option} {
				if timeout.IsNone() {
					continue
				}
				for name, value := range map[string]types.Value{"server_options": types.NewObj(object), "connect_timeout": timeout} {
					if code := tx.DefineProperty(object, name, dbstore.NewProperty(value, system, dbstore.PropRead, false, true)); code != types.E_NONE {
						t.Fatalf("define %s on #%d: %v", name, object, code)
					}
				}
			}
			rt := engine.NewRuntime(store)
			defer rt.Stop()
			processor := NewInputProcessor(store, rt)
			cm := NewConnectionManager(7777)
			processor.SetConnectionManager(cm)
			processor.Start()
			defer processor.Stop()

			transport := &deadlineProbeTransport{}
			conn := cm.NewConnectionFromTransport(transport)
			conn.SetListener(listener, 7777, true)
			conn.noInitialInput = true
			processor.HandleConnection(conn)

			if test.want == 0 {
				if !transport.deadline.IsZero() {
					t.Fatalf("deadline = %v, want no deadline", transport.deadline)
				}
				return
			}
			if remaining := transport.deadline.Sub(transport.recordedAt); remaining <= test.want || remaining > test.want+time.Second {
				t.Fatalf("deadline remaining = %v, want (%v, %v]", remaining, test.want, test.want+time.Second)
			}
		})
	}
}

type countingReadDeadlineConn struct {
	net.Conn
	zeroCalls int
	clearErr  error
}

func (c *countingReadDeadlineConn) SetReadDeadline(deadline time.Time) error {
	if deadline.IsZero() {
		c.zeroCalls++
		if c.clearErr != nil {
			return c.clearErr
		}
	}
	return c.Conn.SetReadDeadline(deadline)
}

func TestTCPReadDeadlineClearsAfterLoginAndBinaryWake(t *testing.T) {
	socket := &countingReadDeadlineConn{Conn: &fakeConn{bytes.NewReader(nil)}}
	transport := NewTCPTransport(socket)
	conn := NewConnection(1, transport)
	defer conn.Close()

	if err := transport.SetReadDeadline(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	transport.clearReadDeadline()
	transport.clearReadDeadline()
	if socket.zeroCalls != 1 {
		t.Fatalf("clears after login deadline = %d, want 1", socket.zeroCalls)
	}

	conn.WakeInputReader()
	socket.clearErr = errors.New("temporary clear failure")
	transport.clearReadDeadline()
	socket.clearErr = nil
	transport.clearReadDeadline()
	transport.clearReadDeadline()
	if socket.zeroCalls != 3 {
		t.Fatalf("clears after wake and failed clear = %d, want 3", socket.zeroCalls)
	}
}

func TestInputClearsTCPReadDeadlineOnlyOnce(t *testing.T) {
	for _, outbound := range []bool{false, true} {
		name := "logged in"
		if outbound {
			name = "outbound"
		}
		t.Run(name, func(t *testing.T) {
			store := dbstore.NewStore()
			runtime := engine.NewRuntime(store)
			defer runtime.Stop()
			processor := NewInputProcessor(store, runtime)
			manager := NewConnectionManager(7777)
			processor.SetConnectionManager(manager)
			processor.Start()
			defer processor.Stop()

			socket := &countingReadDeadlineConn{Conn: &fakeConn{bytes.NewReader([]byte("x\ny\nz\n"))}}
			conn := manager.NewConnectionFromTransport(NewTCPTransport(socket))
			conn.noInitialInput = true
			conn.outbound = outbound
			if !outbound {
				conn.SetPlayer(2)
			}
			processor.HandleConnection(conn)
			if socket.zeroCalls != 1 {
				t.Fatalf("socket deadline clears = %d, want 1", socket.zeroCalls)
			}
		})
	}
}

func TestLoginTimeoutRoutesThroughConnectionLane(t *testing.T) {
	store := dbstore.NewStore()
	rt := engine.NewRuntime(store)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	processor.Start()
	defer processor.Stop()

	transport := newRecordingTransport("client")
	conn := cm.NewConnectionFromTransport(transport)
	done := make(chan struct{})
	processor.dispatch(command.InputEvent{
		ConnID:    conn.ID,
		Player:    types.ObjID(-conn.ID),
		IsTimeout: true,
		Done:      done,
	})

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("login timeout did not complete on its connection lane")
	}

	processor.workersMu.Lock()
	_, laneExists := processor.workers[conn.ID]
	processor.workersMu.Unlock()
	if !laneExists {
		t.Fatal("login timeout bypassed its connection lane")
	}
}
