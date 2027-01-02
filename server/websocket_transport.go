package server

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

var errWebSocketInvalidInput = errors.New("invalid websocket input")
var errWebSocketInvalidOutput = errors.New("invalid UTF-8 websocket output")

// wsConn is the subset of *websocket.Conn that WebSocketTransport depends on.
// It exists so the transport's read-interruption logic can be exercised
// in-process with a fake connection (no HTTP handshake / port bind).
type wsConn interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
	Close(code websocket.StatusCode, reason string) error
	CloseNow() error
}

// webSocketMessageLimit is the largest message a client may send.
const webSocketMessageLimit = 1 << 20

type WebSocketTransport struct {
	conn       wsConn
	remoteAddr string
	mu         sync.Mutex
	readMu     sync.Mutex
	writeMu    sync.Mutex // Output serialization is independent of read state.
	deadline   time.Time
	// readCancel cancels the context of the read currently blocked in
	// conn.Read, or nil when no read is in flight. Guarded by mu. readMu
	// serializes readers, so there is at most one in-flight read at a time.
	readCancel context.CancelFunc
	// parked is a read that outlived its deadline. The next read waits for it.
	// Guarded by readMu.
	parked chan webSocketMessage
}

type webSocketMessage struct {
	kind    websocket.MessageType
	payload []byte
	err     error
}

func NewWebSocketTransport(conn wsConn, remoteAddr string) *WebSocketTransport {
	return &WebSocketTransport{
		conn:       conn,
		remoteAddr: remoteAddr,
	}
}

func (t *WebSocketTransport) ReadLine() (string, error) {
	t.readMu.Lock()
	defer t.readMu.Unlock()

	messageType, payload, err := t.readMessage()
	if err != nil {
		return "", err
	}
	if messageType == websocket.MessageBinary {
		_ = t.conn.Close(websocket.StatusUnsupportedData, "binary messages are not MOO input")
		return "", errWebSocketInvalidInput
	}
	if messageType != websocket.MessageText {
		return "", errWebSocketInvalidInput
	}
	if !utf8.Valid(payload) {
		_ = t.conn.Close(websocket.StatusInvalidFramePayloadData, "invalid UTF-8")
		return "", errWebSocketInvalidInput
	}
	if bytes.ContainsAny(payload, "\r\n") {
		_ = t.conn.Close(websocket.StatusPolicyViolation, "embedded newlines are not MOO input")
		return "", errWebSocketInvalidInput
	}
	return string(payload), nil
}

// readMessage returns context.DeadlineExceeded at the read deadline. The
// WebSocket read stays active then, because a read whose context ends closes
// the connection, and a login that timed out still gets its message.
func (t *WebSocketTransport) readMessage() (websocket.MessageType, []byte, error) {
	deadline := t.readDeadline()
	if deadline.IsZero() && t.parked == nil {
		ctx, cancel := t.beginRead()
		defer t.endRead(cancel)
		return t.conn.Read(ctx)
	}
	if t.parked == nil {
		parked := make(chan webSocketMessage, 1)
		t.parked = parked
		ctx, cancel := t.beginRead()
		go func() {
			defer t.endRead(cancel)
			kind, payload, err := t.conn.Read(ctx)
			parked <- webSocketMessage{kind, payload, err}
		}()
	}
	var expired <-chan time.Time
	if !deadline.IsZero() {
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case message := <-t.parked:
		t.parked = nil
		return message.kind, message.payload, message.err
	case <-expired:
		return 0, nil, context.DeadlineExceeded
	}
}

func (t *WebSocketTransport) ValidateOutput(message string) error {
	if !utf8.ValidString(message) {
		return errWebSocketInvalidOutput
	}
	return nil
}

func (t *WebSocketTransport) WriteOutput(message string, newline bool) error {
	if err := t.ValidateOutput(message); err != nil {
		return err
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), outputWriteTimeout)
	defer cancel()
	return t.conn.Write(ctx, websocket.MessageText, []byte(message))
}

func (t *WebSocketTransport) Close() error {
	return t.conn.Close(websocket.StatusNormalClosure, "")
}

// CloseNow interrupts I/O without waiting for a peer's close acknowledgment.
// Shutdown uses it after the best-effort banner; ordinary disconnects use Close.
func (t *WebSocketTransport) CloseNow() error {
	return t.conn.CloseNow()
}

func (t *WebSocketTransport) RemoteAddr() string {
	return t.remoteAddr
}

func (t *WebSocketTransport) SetReadDeadline(deadline time.Time) error {
	t.mu.Lock()
	t.deadline = deadline
	t.mu.Unlock()
	return nil
}

// WakeReader explicitly cancels a read currently blocked in conn.Read.
// Binary-mode changes use Connection's read-strategy guard; shutdown uses CloseNow.
//
// Setting the deadline field alone is insufficient: it is only consulted when
// a read begins (beginRead), so it cannot interrupt a read that is already
// parked inside conn.Read(ctx). coder/websocket's Read returns as soon as its
// context is cancelled, so the genuine interrupt is to cancel that context.
// We also stamp the deadline so any read that starts after the wake (but before
// readCancel is observed) returns immediately too — matching TCPTransport's
// SetReadDeadline(time.Now()) semantics.
func (t *WebSocketTransport) WakeReader() {
	t.mu.Lock()
	t.deadline = time.Now()
	cancel := t.readCancel
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// beginRead builds the context for the next conn.Read and records its cancel
// func so WakeReader can interrupt the read while it is parked.
func (t *WebSocketTransport) beginRead() (context.Context, context.CancelFunc) {
	t.mu.Lock()
	defer t.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	t.readCancel = cancel
	return ctx, cancel
}

func (t *WebSocketTransport) endRead(cancel context.CancelFunc) {
	cancel()
	t.mu.Lock()
	t.readCancel = nil
	t.mu.Unlock()
}

func (t *WebSocketTransport) readDeadline() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.deadline
}
