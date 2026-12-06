package server

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/coder/websocket"
)

// WEBSOCKET_COMPRESSION decides whether a WebSocket listener accepts a
// client's offer of permessage-deflate. Browsers make that offer on every
// connection, so the handshake answer is what turns compression on or off.
func TestWebSocketCompressionOptionNegotiatesDeflate(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(strconv.FormatBool(on), func(t *testing.T) {
			options := config.DefaultOptions()
			options.WebSocketCompression = on
			spec := listener.Spec{Protocol: listener.ProtocolWebSocket, Interface: "127.0.0.1", Path: "/moo"}
			s, err := NewServerWithOptions(filepath.Join(t.TempDir(), "unused.db"), []listener.Spec{spec}, 0, options)
			if err != nil {
				t.Fatal(err)
			}
			cm := s.connManager
			defer cm.CloseConnections("test complete")
			defer cm.CloseListeners()
			if err := cm.BindListeners([]listener.Spec{spec}); err != nil {
				t.Fatal(err)
			}
			cm.StartAccepting()

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(cm.GetListenPort()))
			conn, response, err := websocket.Dial(ctx, "ws://"+addr+"/moo",
				&websocket.DialOptions{CompressionMode: websocket.CompressionContextTakeover})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()

			extensions := response.Header.Get("Sec-WebSocket-Extensions")
			if got := strings.Contains(extensions, "permessage-deflate"); got != on {
				t.Fatalf("WEBSOCKET_COMPRESSION = %v: handshake extensions %q", on, extensions)
			}
		})
	}
}
