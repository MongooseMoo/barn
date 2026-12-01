package server

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/coder/websocket"
)

func TestWebSocketAllowsConfiguredClients(t *testing.T) {
	cm := NewConnectionManager(0)
	defer cm.CloseConnections("test complete")
	defer cm.CloseListeners()
	spec := listener.Spec{
		Protocol: listener.ProtocolWebSocket, Interface: "127.0.0.1", Path: "/moo",
		OriginPatterns: []string{"https://client.example"},
	}
	if err := cm.BindListeners([]listener.Spec{spec}); err != nil {
		t.Fatal(err)
	}
	cm.StartAccepting()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(cm.GetListenPort()))
	for _, client := range []struct{ name, origin string }{
		{"native client", ""},
		{"matching host", "http://" + addr},
		{"configured web client", "https://client.example"},
	} {
		t.Run(client.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			headers := make(http.Header)
			if client.origin != "" {
				headers.Set("Origin", client.origin)
			}
			conn, _, err := websocket.Dial(ctx, "ws://"+addr+"/moo", &websocket.DialOptions{HTTPHeader: headers})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
		})
	}
}
