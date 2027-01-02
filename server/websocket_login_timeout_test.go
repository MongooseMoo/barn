package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A login timeout over a WebSocket runs user_disconnected and sends
// timeout_msg, as over TCP.
func TestWebSocketLoginTimeoutRunsHookAndSendsMessage(t *testing.T) {
	processor, cm, store := loginMessageSetup(t, nil)
	addTestVerb(store, 10, "user_disconnected", "notify(args[1], verb);")
	addTestVerb(store, 10, "user_client_disconnected", "notify(args[1], verb);")
	cm.connectTimeout = time.Millisecond
	processor.Start()
	defer processor.Stop()
	served := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(served)
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		conn := cm.NewConnectionFromTransport(NewWebSocketTransport(socket, "client"))
		conn.SetListener(10, 7789, true)
		processor.HandleConnection(conn)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseNow()
	for _, want := range []string{"user_disconnected", "*** Timed-out waiting for login. ***"} {
		_, got, err := client.Read(ctx)
		if err != nil || string(got) != want {
			t.Fatalf("read %q, %v; want %q", got, err, want)
		}
	}
	if _, _, err := client.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Errorf("close = %v, want a normal closure", err)
	}
	<-served
}
