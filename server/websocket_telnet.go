package server

import (
	"context"
	"io"
	"net"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

type webSocketTelnetTransport struct {
	*TCPTransport
	stream *webSocketTelnetStream
}

func newWebSocketTelnetTransport(conn wsConn, local, remote net.Addr) *webSocketTelnetTransport {
	stream := newWebSocketTelnetStream(conn, local, remote)
	return &webSocketTelnetTransport{TCPTransport: NewTCPTransport(stream), stream: stream}
}

func newWebSocketTelnetStream(conn wsConn, local, remote net.Addr) *webSocketTelnetStream {
	reader, writer := net.Pipe()
	stream := &webSocketTelnetStream{
		reader: reader,
		done:   make(chan struct{}),
		socket: conn,
		local:  local,
		remote: remote,
	}
	go func() {
		defer close(stream.done)
		defer func() { _ = writer.Close() }()
		stream.rest, stream.readErr = readWebSocketTelnet(context.Background(), conn, writer)
	}()
	return stream
}

// readWebSocketTelnet returns what is left of a message when writer closes.
func readWebSocketTelnet(ctx context.Context, conn wsConn, writer io.Writer) (rest []byte, err error) {
	for {
		kind, payload, err := conn.Read(ctx)
		if err != nil {
			switch websocket.CloseStatus(err) {
			case websocket.StatusNormalClosure, websocket.StatusGoingAway:
				return nil, nil
			default:
				return nil, err
			}
		}
		if kind == websocket.MessageText && !utf8.Valid(payload) {
			_ = conn.Close(websocket.StatusInvalidFramePayloadData, "invalid UTF-8")
			return nil, errWebSocketInvalidInput
		}
		if len(payload) != 0 {
			if n, err := writer.Write(payload); err != nil {
				return payload[n:], err
			}
		}
	}
}

func (t *webSocketTelnetTransport) CloseNow() error {
	return t.stream.close(true)
}

// webSocketTelnetStream is a WebSocket connection as a stream of bytes. The
// pipe lets Barn interrupt or time out a read while the WebSocket read stays
// active: a WebSocket read that is interrupted closes the connection.
type webSocketTelnetStream struct {
	reader        net.Conn
	done          chan struct{}
	rest          []byte // set before done is closed, like readErr
	readErr       error
	closeOnce     sync.Once
	closeErr      error
	socket        wsConn
	local, remote net.Addr

	mu       sync.Mutex
	writeEnd time.Time
}

func (s *webSocketTelnetStream) Read(data []byte) (int, error) {
	n, err := s.reader.Read(data)
	if err == io.EOF {
		<-s.done
		if s.readErr != nil {
			return n, s.readErr
		}
	}
	return n, err
}

// Write sends one binary message. The connection closes at the write deadline.
func (s *webSocketTelnetStream) Write(data []byte) (int, error) {
	s.mu.Lock()
	end := s.writeEnd
	s.mu.Unlock()
	ctx := context.Background()
	if !end.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, end)
		defer cancel()
	}
	if err := s.socket.Write(ctx, websocket.MessageBinary, data); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (s *webSocketTelnetStream) LocalAddr() net.Addr  { return s.local }
func (s *webSocketTelnetStream) RemoteAddr() net.Addr { return s.remote }

func (s *webSocketTelnetStream) SetReadDeadline(deadline time.Time) error {
	return s.reader.SetReadDeadline(deadline)
}

func (s *webSocketTelnetStream) SetWriteDeadline(deadline time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeEnd = deadline
	return nil
}

func (s *webSocketTelnetStream) SetDeadline(deadline time.Time) error {
	if err := s.SetReadDeadline(deadline); err != nil {
		return err
	}
	return s.SetWriteDeadline(deadline)
}

// takeRest ends the stream after its WebSocket has moved, and returns what it
// received before that and nobody has read.
func (s *webSocketTelnetStream) takeRest() []byte {
	_ = s.reader.Close()
	<-s.done
	return s.rest
}

func (s *webSocketTelnetStream) Close() error {
	return s.close(false)
}

func (s *webSocketTelnetStream) close(immediate bool) error {
	s.closeOnce.Do(func() {
		_ = s.reader.Close()
		if immediate {
			s.closeErr = s.socket.CloseNow()
		} else {
			s.closeErr = s.socket.Close(websocket.StatusNormalClosure, "")
		}
		<-s.done
	})
	return s.closeErr
}

// textAddr is the address of a client as the HTTP server gives it.
type textAddr string

func (textAddr) Network() string  { return "tcp" }
func (a textAddr) String() string { return string(a) }
