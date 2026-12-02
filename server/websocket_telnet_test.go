package server

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/coder/websocket"
)

func TestWebSocketTelnetAndTextListeners(t *testing.T) {
	manager := NewConnectionManager(0)
	t.Cleanup(manager.CloseListeners)
	connections := make(chan *Connection, 2)
	manager.setConnectionHandler(func(conn *Connection) { connections <- conn })
	specs := []listener.Spec{
		{Protocol: listener.ProtocolWebSocket, Interface: "127.0.0.1", Path: "/telnet", WebSocketTelnet: true},
		{Protocol: listener.ProtocolWebSocket, Interface: "127.0.0.1", Path: "/text"},
	}
	if err := manager.BindListeners(specs); err != nil {
		t.Fatal(err)
	}
	urls := make(map[string]string)
	for _, record := range manager.listeners {
		urls[record.path] = "ws://" + record.listener.Addr().String() + record.path
	}
	manager.StartAccepting()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dial := func(path string) (*websocket.Conn, *Connection) {
		t.Helper()
		client, _, err := websocket.Dial(ctx, urls[path], nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.CloseNow() })
		select {
		case conn := <-connections:
			t.Cleanup(func() { _ = conn.closeForShutdown() })
			return client, conn
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil, nil
		}
	}
	binaryClient, binaryConn := dial("/telnet")
	textClient, textConn := dial("/text")
	proxyLogin := newProxyLoginFixture(t, "127.0.0.1:7777", "0")
	for _, conn := range []*Connection{binaryConn, textConn} {
		if line, allowed := proxyLogin.processor.loginCommand(conn, ""); line != "" || !allowed {
			t.Fatalf("WebSocket from %s did not reach normal login: %q, %v", conn.RemoteAddr(), line, allowed)
		}
	}
	transport, ok := binaryConn.transport.(*webSocketTelnetTransport)
	if !ok {
		t.Fatalf("telnet listener transport: %T", binaryConn.transport)
	}

	// Mongoose toggles the binary connection option while sending its login negotiation.
	waiting := make(chan error, 1)
	go func() { waiting <- transport.WaitInput() }()
	binaryConn.WakeInputReader()
	select {
	case err := <-waiting:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("reader wake returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("reader did not wake")
	}
	if err := transport.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, part := range [][]byte{{0xff, 0xfb}, {0xc9, 'l', 'o'}} {
		if err := binaryClient.Write(ctx, websocket.MessageBinary, part); err != nil {
			t.Fatal(err)
		}
	}
	if err := binaryClient.Write(ctx, websocket.MessageText, []byte("ok\r")); err != nil {
		t.Fatal(err)
	}
	if command, oob, err := transport.ReadInput(); err != nil || !oob || command != "~FF~FB~C9" {
		t.Fatalf("telnet negotiation = %q, %v, %v", command, oob, err)
	}
	if line, err := transport.ReadLine(); err != nil || line != "look" {
		t.Fatalf("telnet line = %q, %v", line, err)
	}
	raw := []byte{0, 0xff, 0xfa, 0xc9, 0xff, 0xf0}
	if err := transport.WriteOutput(string(raw), false); err != nil {
		t.Fatal(err)
	}
	if kind, data, err := binaryClient.Read(ctx); err != nil || kind != websocket.MessageBinary || !bytes.Equal(data, raw) {
		t.Fatalf("telnet output = %v, %x, %v", kind, data, err)
	}
	if err := textClient.Write(ctx, websocket.MessageText, []byte("look")); err != nil {
		t.Fatal(err)
	}
	if line, err := textConn.ReadLine(); err != nil || line != "look" {
		t.Fatalf("text input = %q, %v", line, err)
	}
	if err := textConn.transport.WriteOutput("room", true); err != nil {
		t.Fatal(err)
	}
	if kind, data, err := textClient.Read(ctx); err != nil || kind != websocket.MessageText || string(data) != "room" {
		t.Fatalf("text output = %v, %q, %v", kind, data, err)
	}
}
