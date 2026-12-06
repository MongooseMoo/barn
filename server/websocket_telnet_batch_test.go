package server

import (
	"context"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/task"
	"github.com/coder/websocket"
)

// Lines delivered together on a telnet WebSocket leave as one WebSocket
// message, so permessage-deflate can compress a command's whole output.
func TestWebSocketTelnetWritesDeliveredLinesAsOneMessage(t *testing.T) {
	manager := NewConnectionManager(0)
	t.Cleanup(manager.CloseListeners)
	connections := make(chan *Connection, 1)
	manager.setConnectionHandler(func(conn *Connection) { connections <- conn })
	spec := listener.Spec{Protocol: listener.ProtocolWebSocket, Interface: "127.0.0.1", Path: "/telnet", WebSocketTelnet: true}
	if err := manager.BindListeners([]listener.Spec{spec}); err != nil {
		t.Fatal(err)
	}
	var url string
	for _, record := range manager.listeners {
		url = "ws://" + record.listener.Addr().String() + record.path
	}
	manager.StartAccepting()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.CloseNow() })
	var conn *Connection
	select {
	case conn = <-connections:
		t.Cleanup(func() { _ = conn.closeForShutdown() })
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if err := conn.SendNotification(
		task.PendingNotification{Message: "one"},
		task.PendingNotification{Message: "two"},
		task.PendingNotification{Message: "three"},
	); err != nil {
		t.Fatal(err)
	}
	_, payload, err := client.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(payload); got != "one\r\ntwo\r\nthree\r\n" {
		t.Fatalf("first message %q, want all three lines", got)
	}
}
