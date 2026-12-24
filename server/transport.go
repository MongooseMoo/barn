package server

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/task"
)

// maxLineBytes is ToastStunt's MAX_LINE_BYTES (include/options.h).
const maxLineBytes = 5242880

var errMaxLineBytes = errors.New("input exceeds MAX_LINE_BYTES")

// Telnet protocol constants (RFC 854, RFC 855)
const (
	tnIAC  = 255 // Interpret As Command
	tnDONT = 254
	tnDO   = 253
	tnWONT = 252
	tnWILL = 251
	tnSB   = 250 // Subnegotiation Begin
	tnSE   = 240 // Subnegotiation End
	tnEcho = 1
)

// Telnet state machine states, matching ToastStunt's implementation
type telnetState int

const (
	telnetStateNormal    telnetState = iota // Processing normal text
	telnetStateIAC                          // Just saw IAC
	telnetStateCommand                      // Reading option byte after WILL/WONT/DO/DONT
	telnetStateSubneg                       // In subnegotiation (after SB)
	telnetStateSubnegIAC                    // Saw IAC while in subnegotiation
)

// Transport is the interface for connection I/O
type Transport interface {
	ReadLine() (string, error)
	WriteOutput(message string, newline bool) error
	Close() error
	RemoteAddr() string
}

type BinaryTransport interface {
	// WaitInput blocks until input bytes are buffered, without consuming them.
	WaitInput() error
	ReadChunk() (string, error)
	// ReadBufferedInput is ReadInput limited to bytes already buffered. With
	// none buffered it waits for bytes and reports no input (complete false)
	// without interpreting them, so the caller chooses the mode again.
	ReadBufferedInput() (line string, isOutOfBand bool, complete bool, err error)
}

// OutputValidator checks transport-specific payload constraints before buffering.
type OutputValidator interface {
	ValidateOutput(message string) error
}

type InputTransport interface {
	ReadInput() (string, bool, error)
}

// Bound active output without imposing an idle-session deadline.
const outputWriteTimeout = 30 * time.Second

// TCPTransport wraps a net.Conn for TCP socket communication
type TCPTransport struct {
	conn      net.Conn
	reader    *bufio.Reader
	writer    *bufio.Writer
	mu        sync.Mutex
	closeOnce sync.Once
	closeErr  error
	closing   atomic.Bool
	tState    telnetState
	tCommand  []byte
	lineBuf   bytes.Buffer
	lastWasCR bool

	readDeadlineMu      sync.Mutex
	readDeadlineCleared bool // false until this transport clears the socket
}

// NewTCPTransport creates a new TCP transport from a net.Conn
func NewTCPTransport(conn net.Conn) *TCPTransport {
	return &TCPTransport{
		conn:   conn,
		reader: bufio.NewReader(conn),
		writer: bufio.NewWriter(conn),
		tState: telnetStateNormal,
	}
}

func (t *TCPTransport) ReadLine() (string, error) {
	for {
		line, isOOB, err := t.ReadInput()
		if err != nil {
			return line, err
		}
		if !isOOB {
			return line, nil
		}
	}
}

// ReadInput reads either a complete line or a complete telnet IAC command.
// Telnet commands are returned as out-of-band input immediately, without
// waiting for a CR/LF terminator.
func (t *TCPTransport) ReadInput() (string, bool, error) {
	line, isOutOfBand, _, err := t.readInput(false)
	return line, isOutOfBand, err
}

// ReadBufferedInput interprets as text only the bytes already read from the
// socket. Toast tests h->binary on the bytes each read() returns (network.cc
// pull_input); a text read that waited for more bytes here could return bytes
// sent after set_connection_option(player, "binary", 1) and keep them as text.
func (t *TCPTransport) ReadBufferedInput() (string, bool, bool, error) {
	if t.reader.Buffered() == 0 {
		if err := t.WaitInput(); err != nil {
			if err == io.EOF && t.lineBuf.Len() > 0 {
				return t.takeLine(), false, true, nil
			}
			return "", false, false, err
		}
		return "", false, false, nil
	}
	return t.readInput(true)
}

// readInput returns complete false only when bufferedOnly stops it at the end
// of the buffered bytes.
func (t *TCPTransport) readInput(bufferedOnly bool) (string, bool, bool, error) {
	for {
		if buffered := t.reader.Buffered(); buffered == 0 {
			if bufferedOnly {
				return "", false, false, nil
			}
		} else if t.tState == telnetStateNormal && t.lineBuf.Len() < maxLineBytes {
			// Peek only bytes already received in text mode. Stop at a control
			// or IAC and let the state machine below handle it. Leave the
			// byte after MAX_LINE_BYTES for the usual overflow check.
			data, _ := t.reader.Peek(min(buffered, maxLineBytes-t.lineBuf.Len()))
			n := 0
			for n < len(data) && textByte(data[n]) {
				n++
			}
			if n > 0 {
				t.lastWasCR = false
				t.lineBuf.Write(data[:n])
				_, _ = t.reader.Discard(n)
				if n == len(data) {
					continue
				}
			}
		}
		b, err := t.reader.ReadByte()
		if err != nil {
			// If we have partial data and hit EOF, return what we have
			if err == io.EOF && t.lineBuf.Len() > 0 {
				return t.takeLine(), false, true, nil
			}
			return "", false, true, err
		}
		// Toast closes a connection whose pending line or telnet command
		// reaches MAX_LINE_BYTES when more input arrives (network.cc).
		if t.lineBuf.Len() >= maxLineBytes {
			slog.Warn("connection closed for exceeding MAX_LINE_BYTES!",
				slog.String("remote", t.conn.RemoteAddr().String()), slog.Int("bytes", t.lineBuf.Len()))
			return "", false, true, errMaxLineBytes
		}
		if len(t.tCommand) >= maxLineBytes {
			slog.Warn("connection exceeded MAX_LINE_BYTES in telnet command!",
				slog.String("remote", t.conn.RemoteAddr().String()), slog.Int("bytes", len(t.tCommand)))
			return "", false, true, errMaxLineBytes
		}

		switch t.tState {
		case telnetStateNormal:
			if b == tnIAC {
				// Start of a telnet command - enter IAC state
				t.tState = telnetStateIAC
				t.tCommand = append(t.tCommand[:0], b)
			} else if b == '\r' {
				// Consume a buffered CRLF as one terminator, without waiting
				// for another read or interpreting future binary bytes.
				t.lastWasCR = true
				if t.reader.Buffered() > 0 {
					next, _ := t.reader.Peek(1)
					if next[0] == '\n' {
						_, _ = t.reader.Discard(1)
						t.lastWasCR = false
					}
				}
				return t.takeLine(), false, true, nil
			} else if b == '\n' {
				if t.lastWasCR {
					// LF after CR - ignore (CR already delivered the line)
					t.lastWasCR = false
					continue
				}
				// Bare LF also terminates a line
				return t.takeLine(), false, true, nil
			} else {
				t.lastWasCR = false
				if b == '\b' || b == 0x7f {
					// An empty line has width zero. A malformed trailing byte
					// consumes just itself, leaving earlier characters intact.
					_, width := utf8.DecodeLastRune(t.lineBuf.Bytes())
					t.lineBuf.Truncate(t.lineBuf.Len() - width)
				} else if textByte(b) {
					t.lineBuf.WriteByte(b)
				}
			}

		case telnetStateIAC:
			t.tCommand = append(t.tCommand, b)
			switch b {
			case tnIAC:
				// Escaped IAC (0xFF 0xFF) -> literal 0xFF in input
				t.tState = telnetStateNormal
				t.tCommand = t.tCommand[:0]
				// Don't add to line - literal 0xFF in text is unusual
			case tnSB:
				// Start of subnegotiation
				t.tState = telnetStateSubneg
			case tnWILL, tnWONT, tnDO, tnDONT:
				// Two-byte command (WILL/WONT/DO/DONT + option byte)
				t.tState = telnetStateCommand
			default:
				// Unknown command byte - consume and return to normal
				oob := formatTelnetCommand(t.tCommand)
				t.tCommand = t.tCommand[:0]
				t.tState = telnetStateNormal
				return oob, true, true, nil
			}

		case telnetStateCommand:
			// This is the option byte after WILL/WONT/DO/DONT - consume it
			// and return to normal state
			t.tCommand = append(t.tCommand, b)
			oob := formatTelnetCommand(t.tCommand)
			t.tCommand = t.tCommand[:0]
			t.tState = telnetStateNormal
			return oob, true, true, nil

		case telnetStateSubneg:
			t.tCommand = append(t.tCommand, b)
			// Inside subnegotiation - consume bytes until IAC SE
			if b == tnIAC {
				t.tState = telnetStateSubnegIAC
			}
			// All other bytes in subnegotiation are silently consumed

		case telnetStateSubnegIAC:
			t.tCommand = append(t.tCommand, b)
			switch b {
			case tnSE:
				// End of subnegotiation
				oob := formatTelnetCommand(t.tCommand)
				t.tCommand = t.tCommand[:0]
				t.tState = telnetStateNormal
				return oob, true, true, nil
			case tnIAC:
				// Escaped IAC within subnegotiation - stay in subneg
				t.tState = telnetStateSubneg
			default:
				// Unexpected byte after IAC in subneg - back to subneg
				t.tState = telnetStateSubneg
			}
		}
	}
}

func (t *TCPTransport) takeLine() string {
	line := t.lineBuf.String()
	// Don't retain a multi-megabyte line for the life of the connection.
	if t.lineBuf.Cap() > t.reader.Size() {
		t.lineBuf = bytes.Buffer{}
	} else {
		t.lineBuf.Reset()
	}
	return line
}

// Text admits tabs, printable ASCII and high bytes below IAC.
func textByte(b byte) bool {
	return b == '\t' || b >= 32 && b != 127 && b != tnIAC
}

// formatTelnetCommand renders a captured telnet IAC sequence as a MOO
// binary string ("~FF~F1"), matching Toast: OOB command dispatch sees the
// encoded text, never raw protocol bytes (gap_followups_toast_oracle pins).
func formatTelnetCommand(command []byte) string {
	return builtins.EncodeRawToBinary(command)
}

func (t *TCPTransport) WaitInput() error {
	_, err := t.reader.Peek(1)
	return err
}

func (t *TCPTransport) ReadChunk() (string, error) {
	if err := t.WaitInput(); err != nil {
		return "", err
	}
	n := t.reader.Buffered()
	data, err := t.reader.Peek(n)
	if err != nil {
		return "", err
	}
	var chunk strings.Builder
	chunk.Write(t.lineBuf.Bytes())
	builtins.AppendRawToBinary(&chunk, data)
	if _, err := t.reader.Discard(n); err != nil {
		return "", err
	}
	t.lineBuf = bytes.Buffer{}
	// A successful binary dispatch ends text-mode CRLF pairing.
	t.lastWasCR = false
	return chunk.String(), nil
}

// WriteOutput sends bytes with optional CRLF framing.
func (t *TCPTransport) WriteOutput(msg string, newline bool) error {
	return t.writeWithDeadline(func() error {
		if err := t.bufferOutput(msg, newline); err != nil {
			return err
		}
		return t.writer.Flush()
	})
}

func (t *TCPTransport) writeWithDeadline(write func() error) (err error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	defer func() {
		// A plain TCP socket has no other writer: the next output always
		// overwrites this deadline and idle readers use a separate deadline.
		// Keep clearing for wrappers (TLS reads can write) and on a close race
		// so the real socket reports its usual deadline error there.
		if _, plainTCP := t.conn.(*net.TCPConn); err == nil && (!plainTCP || t.closing.Load()) {
			err = t.conn.SetWriteDeadline(time.Time{})
		}
		if err != nil {
			// A buffered write failure is permanent; wake the reader for cleanup.
			_ = t.Close()
		}
	}()
	if err = t.conn.SetWriteDeadline(time.Now().Add(outputWriteTimeout)); err != nil {
		return err
	}

	return write()
}

func (t *TCPTransport) bufferOutput(msg string, newline bool) error {
	if _, err := t.writer.WriteString(msg); err != nil {
		return err
	}
	if newline {
		_, err := t.writer.WriteString("\r\n")
		return err
	}
	return nil
}

// outputBatchSize selects complete notes that fit a single writer flush.
// A command's first-output time is the time its batch was written.
func (t *TCPTransport) outputBatchSize(notes []task.PendingNotification) int {
	remaining := t.writer.Size()
	for i, note := range notes {
		size := note.ByteLength()
		if size == 0 || size > remaining {
			return i
		}
		remaining -= size
	}
	return len(notes)
}

func (t *TCPTransport) writeOutputBatch(notes []task.PendingNotification) (int, error) {
	delivered := 0
	err := t.writeWithDeadline(func() error {
		for _, note := range notes {
			if err := t.bufferOutput(note.Message, !note.NoNewline); err != nil {
				return err
			}
		}
		buffered := t.writer.Buffered()
		if err := t.writer.Flush(); err != nil {
			// Flush retains the unwritten suffix. Retire only whole notes
			// preceding the failed write position.
			written := buffered - t.writer.Buffered()
			for delivered < len(notes)-1 && written >= notes[delivered].ByteLength() {
				written -= notes[delivered].ByteLength()
				delivered++
			}
			return err
		}
		delivered = len(notes)
		return nil
	})
	if err != nil && delivered == len(notes) {
		// A failed deadline clear has the same retention rule as a failed
		// single write. The transport has already been retired.
		delivered--
	}
	return delivered, err
}

// Close interrupts I/O once, independently of the write mutex.
func (t *TCPTransport) Close() error {
	t.closeOnce.Do(func() {
		t.closing.Store(true)
		t.closeErr = t.conn.Close()
	})
	return t.closeErr
}

// RemoteAddr returns the remote address as a string
func (t *TCPTransport) RemoteAddr() string {
	return t.conn.RemoteAddr().String()
}

func (t *TCPTransport) SetReadDeadline(deadline time.Time) error {
	t.readDeadlineMu.Lock()
	defer t.readDeadlineMu.Unlock()
	return t.setReadDeadlineLocked(deadline)
}

// clearReadDeadline clears an inherited deadline on its first use, and
// clears any later deadline installed for login or a binary-mode wake.
func (t *TCPTransport) clearReadDeadline() {
	t.readDeadlineMu.Lock()
	defer t.readDeadlineMu.Unlock()
	if !t.readDeadlineCleared {
		_ = t.setReadDeadlineLocked(time.Time{})
	}
}

func (t *TCPTransport) setReadDeadlineLocked(deadline time.Time) error {
	if err := t.conn.SetReadDeadline(deadline); err != nil {
		return err
	}
	t.readDeadlineCleared = deadline.IsZero()
	return nil
}

// PipeTransport is an in-memory transport for testing
type PipeTransport struct {
	input     chan string // Lines to feed to server (from test)
	output    chan string // Lines received from server (to test)
	done      chan struct{}
	closeOnce sync.Once
}

// NewPipeTransport creates a new pipe transport for testing
func NewPipeTransport() *PipeTransport {
	return &PipeTransport{
		input:  make(chan string, 100),
		output: make(chan string, 100),
		done:   make(chan struct{}),
	}
}

// ReadLine reads a line from the input channel (blocks)
func (t *PipeTransport) ReadLine() (string, error) {
	select {
	case <-t.done:
		return "", io.EOF
	default:
	}

	select {
	case line := <-t.input:
		return line, nil
	case <-t.done:
		return "", io.EOF
	}
}

// WriteOutput writes a message to the in-memory output channel.
func (t *PipeTransport) WriteOutput(msg string, newline bool) error {
	select {
	case <-t.done:
		return net.ErrClosed
	default:
	}

	select {
	case t.output <- msg:
		return nil
	case <-t.done:
		return net.ErrClosed
	}
}

// Close closes the transport
func (t *PipeTransport) Close() error {
	t.closeOnce.Do(func() { close(t.done) })
	return nil
}

// RemoteAddr returns "test" for pipe transports
func (t *PipeTransport) RemoteAddr() string {
	return "test"
}

// Send sends a line to the server (called by test code)
func (t *PipeTransport) Send(line string) error {
	select {
	case <-t.done:
		return net.ErrClosed
	default:
	}

	select {
	case t.input <- line:
		return nil
	case <-t.done:
		return net.ErrClosed
	}
}

// Receive receives a line from the server (called by test code)
// Returns empty string if channel is closed
func (t *PipeTransport) Receive() string {
	select {
	case line := <-t.output:
		return line
	case <-t.done:
		return ""
	}
}

// TryReceive attempts to receive without blocking
// Returns the line and true if available, empty and false otherwise
func (t *PipeTransport) TryReceive() (string, bool) {
	select {
	case line := <-t.output:
		return line, true
	case <-t.done:
		return "", false
	default:
		return "", false
	}
}

// DrainOutput reads all available output without blocking
func (t *PipeTransport) DrainOutput() []string {
	var lines []string
	for {
		select {
		case line, ok := <-t.output:
			if !ok {
				return lines
			}
			lines = append(lines, line)
		default:
			return lines
		}
	}
}
