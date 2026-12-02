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

func newWebSocketTelnetTransport(conn *websocket.Conn, messageLimit int64) *webSocketTelnetTransport {
	tunnel := websocket.NetConn(context.Background(), conn, websocket.MessageBinary)
	conn.SetReadLimit(messageLimit) // NetConn disables the limit when it is created.
	reader, writer := net.Pipe()
	stream := &webSocketTelnetStream{
		Conn:   tunnel,
		reader: reader,
		done:   make(chan struct{}),
		socket: conn,
	}
	go func() {
		defer close(stream.done)
		defer func() { _ = writer.Close() }()
		stream.readErr = readWebSocketTelnet(context.Background(), conn, writer)
	}()
	return &webSocketTelnetTransport{TCPTransport: NewTCPTransport(stream), stream: stream}
}

func readWebSocketTelnet(ctx context.Context, conn *websocket.Conn, writer io.Writer) error {
	for {
		kind, payload, err := conn.Read(ctx)
		if err != nil {
			switch websocket.CloseStatus(err) {
			case websocket.StatusNormalClosure, websocket.StatusGoingAway:
				return nil
			default:
				return err
			}
		}
		if kind == websocket.MessageText && !utf8.Valid(payload) {
			_ = conn.Close(websocket.StatusInvalidFramePayloadData, "invalid UTF-8")
			return errWebSocketInvalidInput
		}
		if len(payload) != 0 {
			if _, err := writer.Write(payload); err != nil {
				return err
			}
		}
	}
}

func (t *webSocketTelnetTransport) CloseNow() error {
	return t.stream.close(true)
}

// The pipe lets Barn interrupt or time out a read while the WebSocket read
// stays active. A deadline on NetConn itself would close the WebSocket.
type webSocketTelnetStream struct {
	net.Conn
	reader    net.Conn
	done      chan struct{}
	readErr   error
	closeOnce sync.Once
	closeErr  error
	socket    *websocket.Conn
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

func (s *webSocketTelnetStream) SetReadDeadline(deadline time.Time) error {
	return s.reader.SetReadDeadline(deadline)
}

func (s *webSocketTelnetStream) SetDeadline(deadline time.Time) error {
	if err := s.SetReadDeadline(deadline); err != nil {
		return err
	}
	return s.SetWriteDeadline(deadline)
}

func (s *webSocketTelnetStream) Close() error {
	return s.close(false)
}

func (s *webSocketTelnetStream) close(immediate bool) error {
	s.closeOnce.Do(func() {
		_ = s.reader.Close()
		if immediate {
			s.closeErr = s.socket.CloseNow()
			_ = s.Conn.Close()
		} else {
			s.closeErr = s.Conn.Close()
		}
		<-s.done
	})
	return s.closeErr
}
