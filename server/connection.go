package server

import (
	"context"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

type programmingMode struct {
	Player   types.ObjID
	Target   types.ObjID
	Verb     string
	Lines    []string
	Bytes    int
	Overflow bool
}

// Connection represents a player connection
type Connection struct {
	ID             int64
	transport      Transport
	localAddr      string // accepted socket endpoint, set before publication
	webSocket      bool   // accepted by an HTTP upgrade, with no TCP PROXY preamble
	player         types.ObjID
	disconnectHook *string // nil: client close; empty: notification already handled
	outputBuffer   []task.PendingNotification
	outputBytes    int
	outputPrefix   string // PREFIX/OUTPUTPREFIX command sets this
	outputSuffix   string // SUFFIX/OUTPUTSUFFIX command sets this
	resolvedName   string
	// proxiedIP is the client IP announced by a PROXY line from a trusted
	// proxy. When set, RemoteAddr() reports it as the connection's host (real
	// remote port preserved), matching ToastStunt's rewrite_connection_name:
	// connection_name and the trusted-proxy check both see the announced
	// client address from then on.
	proxiedIP       string
	loginTime       time.Time // Zero until a player has been assigned.
	lastInput       time.Time
	programming     *programmingMode
	listenerObject  types.ObjID
	listenerPort    int64
	listenerPortSet bool
	loggedIn        bool
	printMessages   bool
	// outbound marks a connection opened by open_network_connection(). It has
	// no connect timeout (Toast server.cc main loop skips h->outbound).
	outbound bool
	// noInitialInput: an outbound connection without a listener object gets no
	// initial empty login line (Toast server_new_connection).
	noInitialInput bool
	// loginTaskID is the engine task ID of an in-flight login-hook task for
	// this (not-yet-logged-in) connection, or 0 if none. Used to (a) avoid
	// spawning a parallel do_login_command while one is already running/reading
	// and (b) kill the reading login task on disconnect.
	loginTaskID int64
	// lastInputTaskID identifies the foreground task spawned for the most recent
	// command received on this connection. read_http() uses it to ensure that
	// only that input's wizard task can use the implicit connection form.
	lastInputTaskID int64
	inputBuffer     *transportInputBuffer
	pause           atomic.Pointer[readerPause] // set while the reader is to stop
	undelivered     *undeliveredInput           // owned by the reader, or by whoever paused it
	// disconnected is closed once processDisconnect has run for this
	// connection (hook included). Created lazily under mu.
	disconnected chan struct{}
	mu           sync.Mutex
	outputMu     sync.Mutex // owns outputBuffer/outputBytes and transport writes
	ctx          context.Context
	cancel       context.CancelFunc
}

// NewConnection creates a new connection with a transport
func NewConnection(id int64, transport Transport) *Connection {
	ctx, cancel := context.WithCancel(context.Background())

	return &Connection{
		ID:             id,
		transport:      transport,
		player:         types.ObjID(-1), // Not logged in yet
		loggedIn:       false,
		outputBuffer:   make([]task.PendingNotification, 0),
		inputBuffer:    newTransportInputBuffer(),
		listenerObject: 0,
		lastInput:      time.Now(),
		ctx:            ctx,
		cancel:         cancel,
	}
}

// ConnectionID is immutable across login and player switches.
func (c *Connection) ConnectionID() int64 { return c.ID }

// Done exposes the physical connection's existing lifetime.
func (c *Connection) Done() <-chan struct{} { return c.ctx.Done() }

// SetClientEcho negotiates echo through the ordered output path for Telnet streams.
func (c *Connection) SetClientEcho(enabled bool) {
	switch c.transport.(type) {
	case *TCPTransport, *webSocketTelnetTransport:
		verb := byte(tnWILL)
		if enabled {
			verb = tnWONT
		}
		_ = c.SendNotification(task.PendingNotification{
			Message: string([]byte{tnIAC, verb, tnEcho}), NoNewline: true,
		})
	}
}

// SetKeepAliveConfig applies TCP settings to a raw socket or its TLS wrapper.
func (c *Connection) SetKeepAliveConfig(config net.KeepAliveConfig) error {
	if transport, ok := c.transport.(*TCPTransport); ok {
		socket := transport.conn
		if encrypted, ok := socket.(interface{ NetConn() net.Conn }); ok {
			socket = encrypted.NetConn()
		}
		if tcp, ok := socket.(interface {
			SetKeepAliveConfig(net.KeepAliveConfig) error
		}); ok {
			return tcp.SetKeepAliveConfig(config)
		}
	}
	return nil
}

// Send flushes buffered output and sends a line to the connection.
func (c *Connection) Send(message string) error {
	return c.SendNotification(task.PendingNotification{Message: message})
}

func (c *Connection) sendCommandResponse(message string, diagnostic *metrics.Command) error {
	return c.SendNotification(task.PendingNotification{Message: message, CommandDiagnostic: diagnostic})
}

// A final response and its suffix are ready together. Keep the suffix out
// of first-response diagnostics while allowing one transport flush.
func (c *Connection) sendFinalResponse(message, suffix string, diagnostic *metrics.Command) error {
	if suffix == "" {
		return c.sendCommandResponse(message, diagnostic)
	}
	return c.SendNotification(
		task.PendingNotification{Message: message, CommandDiagnostic: diagnostic},
		task.PendingNotification{Message: suffix},
	)
}

// SendNotification queues notes in order and flushes through the last one
// that is not no-flush, so a run of lines leaves in as few writes as the
// transport allows. Trailing no-flush notes stay queued. A note the transport
// refuses is skipped; the first such error is returned.
func (c *Connection) SendNotification(notes ...task.PendingNotification) error {
	validator, _ := c.transport.(OutputValidator)
	var refused error
	accepted := make([]task.PendingNotification, 0, len(notes))
	for _, note := range notes {
		// A notification with no text and no newline cannot establish a response.
		if note.Message == "" && note.NoNewline {
			note.CommandDiagnostic = nil
		}
		if validator != nil {
			if err := validator.ValidateOutput(note.Message); err != nil {
				note.CommandDiagnostic.Output(c.ID, time.Now(), err)
				if refused == nil {
					refused = err
				}
				continue
			}
		}
		note.CommandDiagnostic.Committed(c.ID)
		accepted = append(accepted, note)
	}
	c.outputMu.Lock()
	defer c.outputMu.Unlock()
	flushThrough := -1
	for _, note := range accepted {
		c.outputBuffer = append(c.outputBuffer, note)
		c.outputBytes += note.ByteLength()
		if !note.NoFlush {
			flushThrough = len(c.outputBuffer)
		}
	}
	if flushThrough < 0 {
		return refused
	}
	held := slices.Clone(c.outputBuffer[flushThrough:])
	c.outputBuffer = c.outputBuffer[:flushThrough]
	err := c.flushLocked()
	c.outputBuffer = append(c.outputBuffer, held...)
	if refused != nil {
		return refused
	}
	return err
}

// Buffer adds a message to the output buffer (flushed later)
func (c *Connection) Buffer(message string) {
	c.outputMu.Lock()
	defer c.outputMu.Unlock()
	note := task.PendingNotification{Message: message}
	c.outputBuffer = append(c.outputBuffer, note)
	c.outputBytes += note.ByteLength()
}

// Flush flushes the output buffer
func (c *Connection) Flush() error {
	c.outputMu.Lock()
	defer c.outputMu.Unlock()
	return c.flushLocked()
}

// outputBatcher is a transport that can write several notes with one flush:
// TCPTransport and the transports that embed it, such as the telnet WebSocket.
type outputBatcher interface {
	outputBatchSize([]task.PendingNotification) int
	writeOutputBatch([]task.PendingNotification) (int, error)
}

// flushLocked requires outputMu.
func (c *Connection) flushLocked() error {
	tcp, _ := c.transport.(outputBatcher)
	for i := 0; i < len(c.outputBuffer); {
		msg := c.outputBuffer[i]
		var batchSize int
		if tcp != nil {
			batchSize = tcp.outputBatchSize(c.outputBuffer[i:])
		}
		var delivered int
		var err error
		if batchSize > 1 {
			batch := c.outputBuffer[i : i+batchSize]
			started := time.Now()
			delivered, err = tcp.writeOutputBatch(batch)
			for _, note := range batch[:delivered] {
				note.CommandDiagnostic.Output(c.ID, started, nil)
			}
			if err != nil && delivered < len(batch) {
				batch[delivered].CommandDiagnostic.Output(c.ID, started, err)
			}
		} else {
			var started time.Time
			if msg.CommandDiagnostic != nil {
				started = time.Now()
			}
			err = c.transport.WriteOutput(msg.Message, !msg.NoNewline)
			msg.CommandDiagnostic.Output(c.ID, started, err)
			if err == nil {
				delivered = 1
			}
		}
		for _, note := range c.outputBuffer[i : i+delivered] {
			c.outputBytes -= note.ByteLength()
		}
		clear(c.outputBuffer[i : i+delivered])
		i += delivered
		if err != nil {
			c.outputBuffer = c.outputBuffer[i:]
			return err
		}
	}
	c.outputBuffer = c.outputBuffer[:0]
	return nil
}

// ReadLine reads a line of input
func (c *Connection) ReadLine() (string, error) {
	line, err := c.transport.ReadLine()
	if err != nil {
		return "", err
	}
	c.recordInput(time.Now())
	return line, nil
}

func (c *Connection) recordInput(received time.Time) types.ObjID {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastInput = received
	return c.inputPlayerLocked()
}

// Close closes the connection
func (c *Connection) setDisconnectHook(hook string) {
	c.mu.Lock()
	c.disconnectHook = &hook
	c.mu.Unlock()
}

func (c *Connection) getDisconnectHook() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disconnectHook != nil {
		return *c.disconnectHook
	}
	return "user_client_disconnected"
}

func (c *Connection) Close() error {
	c.cancel()
	return c.transport.Close()
}

// closeForShutdown cancels connection work and interrupts transport I/O without
// a WebSocket close handshake extending the shared banner lifetime.
func (c *Connection) closeForShutdown() error {
	c.cancel()
	if closer, ok := c.transport.(interface{ CloseNow() error }); ok {
		return closer.CloseNow()
	}
	return c.transport.Close()
}

// RemoteAddr returns the remote address of the connection. After a trusted
// proxy's PROXY line rewrites it, it reports the announced client IP with the real remote port.
func (c *Connection) RemoteAddr() string {
	c.mu.Lock()
	proxied := c.proxiedIP
	c.mu.Unlock()

	real := c.transport.RemoteAddr()
	if proxied == "" {
		return real
	}
	if _, port, err := net.SplitHostPort(real); err == nil {
		return net.JoinHostPort(proxied, port)
	}
	return proxied
}

// LocalAddr returns the local endpoint recorded when the connection was accepted.
func (c *Connection) LocalAddr() string { return c.localAddr }

// RewriteProxyName applies a trusted proxy's PROXY line (Toast
// rewrite_connection_name): the announced client IP becomes the connection's
// address and name, and serverPort the reported server port. The real remote
// port is kept.
func (c *Connection) RewriteProxyName(ip string, serverPort int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.proxiedIP = ip
	c.resolvedName = ip
	c.listenerPort = serverPort
	c.listenerPortSet = true
}

// WakeInputReader reselects the read strategy after a binary-mode change.
// Transports without binary reads keep the same strategy and need no wake.
func (c *Connection) WakeInputReader() {
	if _, ok := c.transport.(BinaryTransport); !ok {
		return
	}
	if wakeTransport, ok := c.transport.(interface{ WakeReader() }); ok {
		wakeTransport.WakeReader()
		return
	}
	if deadlineTransport, ok := c.transport.(interface{ SetReadDeadline(time.Time) error }); ok {
		_ = deadlineTransport.SetReadDeadline(time.Now())
	}
}

// GetPlayer returns the player ObjID
func (c *Connection) GetPlayer() types.ObjID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.player
}

// SetPlayer sets the player ObjID and starts the login clock.
func (c *Connection) SetPlayer(player types.ObjID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.player != player {
		c.programming = nil
	}
	c.player = player
	c.loggedIn = true
	c.loginTime = time.Now()
}

func (c *Connection) loginTimestamp() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loginTime
}

// IsLoggedIn returns whether the connection is logged in
func (c *Connection) IsLoggedIn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loggedIn
}

// inputPlayer is the identity this connection's input runs as: its player once
// logged in, and its negative connection ID before.
func (c *Connection) inputPlayer() types.ObjID {
	player, _ := c.inputIdentity()
	return player
}

func (c *Connection) inputIdentity() (types.ObjID, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inputPlayerLocked(), c.loggedIn
}

func (c *Connection) inputPlayerLocked() types.ObjID {
	if c.loggedIn {
		return c.player
	}
	return types.ObjID(-c.ID)
}

// GetLoginTaskID returns the in-flight login-hook task ID (0 if none).
func (c *Connection) GetLoginTaskID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loginTaskID
}

// SetLoginTaskID records (or clears, with 0) the in-flight login-hook task ID.
func (c *Connection) SetLoginTaskID(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loginTaskID = id
}

// LastInputTaskID returns the task spawned by this connection's latest input.
func (c *Connection) LastInputTaskID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastInputTaskID
}

// InputSuspended reports that this connection's reader is waiting for capacity
// in the transport input buffer.
func (c *Connection) InputSuspended() bool {
	return c.inputBuffer != nil && c.inputBuffer.suspended()
}

// SetLastInputTaskID records the task spawned by this connection's latest input.
func (c *Connection) SetLastInputTaskID(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastInputTaskID = id
}

func (c *Connection) outputDelimiters() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outputPrefix, c.outputSuffix
}

// GetOutputPrefix returns the connection's output prefix
func (c *Connection) GetOutputPrefix() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outputPrefix
}

// GetOutputSuffix returns the connection's output suffix
func (c *Connection) GetOutputSuffix() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outputSuffix
}

// BufferedOutputLength returns the number of queued MOO output bytes.
func (c *Connection) BufferedOutputLength() int {
	c.outputMu.Lock()
	defer c.outputMu.Unlock()
	return c.outputBytes
}

// ConnectedSeconds returns the elapsed seconds since login or player switch.
// A negative result means there is no active logged-in connection.
func (c *Connection) ConnectedSeconds() int64 {
	since := c.loginTimestamp()
	if since.IsZero() || c.ctx.Err() != nil {
		return -1
	}
	elapsed := time.Since(since)
	if elapsed < 0 {
		return -1
	}
	return int64(elapsed / time.Second)
}

// IdleSeconds returns how long since the last input was received.
func (c *Connection) IdleSeconds() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	seconds := time.Since(c.lastInput).Seconds()
	if seconds < 0 {
		return 0
	}
	return int64(seconds)
}

func (c *Connection) GetResolvedName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolvedName
}

func (c *Connection) SetResolvedName(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolvedName = name
}

func (c *Connection) SetListener(object types.ObjID, port int64, printMessages bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listenerObject = object
	c.listenerPort = port
	c.listenerPortSet = true
	c.printMessages = printMessages
}

func (c *Connection) ListenerObject() types.ObjID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listenerObject
}

func (c *Connection) ListenerPort() (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listenerPort, c.listenerPortSet
}

func (c *Connection) PrintMessages() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.printMessages
}

// IsOutbound reports a connection opened by open_network_connection(). It is
// set before the connection is published and never changes.
func (c *Connection) IsOutbound() bool {
	return c.outbound
}

func (c *Connection) disconnectedLocked() chan struct{} {
	if c.disconnected == nil {
		c.disconnected = make(chan struct{})
	}
	return c.disconnected
}

// Disconnected is closed once the server has processed this connection's
// disconnect: the disconnect hook has returned and its reader was woken.
func (c *Connection) Disconnected() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.disconnectedLocked()
}

func (c *Connection) markDisconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := c.disconnectedLocked()
	select {
	case <-ch:
	default:
		close(ch)
	}
}
