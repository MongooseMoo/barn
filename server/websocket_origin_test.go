package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/coder/websocket"
)

func TestWebSocketRefusesUnlistedOrigin(t *testing.T) {
	cm := NewConnectionManager(0)
	request := httptest.NewRequest(http.MethodGet, "http://listener.example/moo", nil)
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Sec-WebSocket-Version", "13")
	request.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	request.Header.Set("Origin", "https://unlisted.example")
	response := httptest.NewRecorder()

	cm.handleWebSocketRequest(&listenerRecord{
		path: "/moo", originPatterns: []string{"https://client.example"},
	}, response, request)

	if response.Code != http.StatusForbidden {
		t.Fatalf("unlisted origin: response status %d, want %d", response.Code, http.StatusForbidden)
	}
}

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
