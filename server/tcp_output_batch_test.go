package server

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
)

type countedTCPOutput struct {
	net.Conn
	writes    int
	deadlines int
}

func (c *countedTCPOutput) Write(payload []byte) (int, error) {
	c.writes++
	return c.Conn.Write(payload)
}

func (c *countedTCPOutput) SetWriteDeadline(deadline time.Time) error {
	c.deadlines++
	return c.Conn.SetWriteDeadline(deadline)
}

func BenchmarkTCPOutputBatch(b *testing.B) {
	for _, test := range []struct {
		name   string
		lines  int
		native bool
	}{{"Single", 1, false}, {"Flush16", 16, false}, {"NativeSingle", 1, true}, {"NativeFlush16", 16, true}} {
		b.Run(test.name, func(b *testing.B) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				b.Fatal(err)
			}
			defer listener.Close()
			local, err := net.Dial("tcp4", listener.Addr().String())
			if err != nil {
				b.Fatal(err)
			}
			defer local.Close()
			remote, err := listener.Accept()
			if err != nil {
				b.Fatal(err)
			}
			defer remote.Close()
			drained := make(chan error, 1)
			go func() {
				_, err := io.Copy(io.Discard, remote)
				drained <- err
			}()

			socket := &countedTCPOutput{Conn: local}
			var output net.Conn = socket
			if test.native {
				output = local
			}
			conn := NewConnection(1, NewTCPTransport(output))
			line := strings.Repeat("x", 180)
			b.ReportAllocs()
			for b.Loop() {
				if test.lines == 1 {
					if err := conn.Send(line); err != nil {
						b.Fatal(err)
					}
					continue
				}
				for range test.lines {
					conn.Buffer(line)
				}
				if err := conn.Flush(); err != nil {
					b.Fatal(err)
				}
			}
			if err := conn.Close(); err != nil {
				b.Fatal(err)
			}
			if err := <-drained; err != nil {
				b.Fatal(err)
			}
			if !test.native {
				b.ReportMetric(float64(socket.writes)/float64(b.N), "writes/op")
				b.ReportMetric(float64(socket.deadlines)/float64(b.N), "deadline-calls/op")
			}
		})
	}
}

type batchOutputSocket struct {
	net.Conn
	calls    int
	bytes    strings.Builder
	deadline []time.Time
	failAt   int
	clearErr error
	closed   bool
}

func (c *batchOutputSocket) RemoteAddr() net.Addr { return &net.TCPAddr{} }
func (c *batchOutputSocket) Close() error {
	c.closed = true
	return nil
}
func (c *batchOutputSocket) SetWriteDeadline(deadline time.Time) error {
	if c.closed {
		return net.ErrClosed
	}
	c.deadline = append(c.deadline, deadline)
	if deadline.IsZero() {
		return c.clearErr
	}
	return nil
}

// A command's committed lines arrive in one SendNotification call and leave
// in one write, command timing included; a trailing no-flush line stays queued.
func TestTCPCommittedNotificationsShareOneWrite(t *testing.T) {
	socket := &batchOutputSocket{}
	conn := NewConnection(1, NewTCPTransport(socket))
	t.Cleanup(func() { _ = conn.Close() })
	diagnostic := &metrics.Command{ConnectionID: 1}
	err := conn.SendNotification(
		task.PendingNotification{Message: "one", CommandDiagnostic: diagnostic},
		task.PendingNotification{Message: "two", CommandDiagnostic: diagnostic},
		task.PendingNotification{Message: "three", CommandDiagnostic: diagnostic},
		task.PendingNotification{Message: "held", NoFlush: true, CommandDiagnostic: diagnostic},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := socket.bytes.String(); got != "one\r\ntwo\r\nthree\r\n" || socket.calls != 1 {
		t.Fatalf("wire output %q in %d writes, want three lines in one", got, socket.calls)
	}
	if len(conn.outputBuffer) != 1 || conn.outputBuffer[0].Message != "held" || conn.BufferedOutputLength() != 6 {
		t.Fatalf("pending output = %+v, want the no-flush line", conn.outputBuffer)
	}
}

// Batches split only where the writer buffer is full; a command-timed note
// joins its neighbours.
func TestTCPBufferedOutputSplitsAtWriterSize(t *testing.T) {
	socket := &batchOutputSocket{}
	conn := NewConnection(1, NewTCPTransport(socket))
	t.Cleanup(func() { _ = conn.Close() })
	first := strings.Repeat("a", 2000)
	second := strings.Repeat("b", 2000)
	third := strings.Repeat("c", 100)
	for _, message := range []string{first, second, third} {
		conn.Buffer(message)
	}
	if err := conn.SendNotification(task.PendingNotification{
		Message: "diagnosed", NoFlush: true, CommandDiagnostic: &metrics.Command{ConnectionID: 1},
	}); err != nil {
		t.Fatal(err)
	}
	conn.Buffer("last")
	conn.Buffer("two")
	if err := conn.Flush(); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{first, second, third, "diagnosed", "last", "two", ""}, "\r\n")
	if socket.bytes.String() != want || socket.calls != 2 || len(socket.deadline) != 4 {
		t.Fatalf("batched output wrote %d bytes in %d writes with %d deadline changes", socket.bytes.Len(), socket.calls, len(socket.deadline))
	}
}

func TestTCPBufferedOutputKeepsFailedDeadlineAsFirstPendingNote(t *testing.T) {
	clearErr := errors.New("cannot clear deadline")
	socket := &batchOutputSocket{clearErr: clearErr}
	conn := NewConnection(1, NewTCPTransport(socket))
	t.Cleanup(func() { _ = conn.Close() })
	conn.Buffer("first")
	conn.Buffer("second")
	if err := conn.Flush(); !errors.Is(err, clearErr) {
		t.Fatalf("Flush = %v, want deadline error", err)
	}
	if !socket.closed || socket.calls != 1 || socket.bytes.String() != "first\r\nsecond\r\n" {
		t.Fatalf("socket closed=%v after %d writes of %q", socket.closed, socket.calls, socket.bytes.String())
	}
	if len(conn.outputBuffer) != 1 || conn.outputBuffer[0].Message != "second" || conn.BufferedOutputLength() != 8 {
		t.Fatalf("pending output = %+v, want second note", conn.outputBuffer)
	}
}

func (c *batchOutputSocket) Write(payload []byte) (int, error) {
	c.calls++
	if c.failAt != 0 && c.failAt < len(payload) {
		n := c.failAt
		_, _ = c.bytes.Write(payload[:n])
		return n, io.ErrUnexpectedEOF
	}
	return c.bytes.Write(payload)
}

func TestTCPBufferedOutputBatchesAndPreservesPartialProgress(t *testing.T) {
	for _, test := range []struct {
		name    string
		failAt  int
		want    string
		pending int
	}{{"successful", 0, "first\r\nsecondthird\r\n", 0}, {"partial", 9, "first\r\nse", 13}} {
		t.Run(test.name, func(t *testing.T) {
			socket := &batchOutputSocket{failAt: test.failAt}
			conn := NewConnection(1, NewTCPTransport(socket))
			t.Cleanup(func() { _ = conn.Close() })
			conn.Buffer("first")
			if err := conn.SendNotification(task.PendingNotification{Message: "second", NoNewline: true, NoFlush: true}); err != nil {
				t.Fatal(err)
			}
			conn.Buffer("third")
			err := conn.Flush()
			if (test.failAt == 0 && err != nil) || (test.failAt != 0 && !errors.Is(err, io.ErrUnexpectedEOF)) {
				t.Fatalf("Flush: %v", err)
			}
			if got := socket.bytes.String(); got != test.want || socket.calls != 1 {
				t.Fatalf("wire output %q in %d writes, want %q in one", got, socket.calls, test.want)
			}
			if got := conn.BufferedOutputLength(); got != test.pending {
				t.Fatalf("buffered bytes = %d, want %d", got, test.pending)
			}
			if test.failAt == 0 {
				if len(socket.deadline) != 2 || socket.deadline[0].IsZero() || !socket.deadline[1].IsZero() {
					t.Fatalf("deadlines = %v, want one arm and one clear", socket.deadline)
				}
			} else {
				if !socket.closed || len(socket.deadline) != 1 || socket.deadline[0].IsZero() {
					t.Fatalf("partial write left closed=%v, deadlines=%v", socket.closed, socket.deadline)
				}
				if err := conn.Flush(); !errors.Is(err, net.ErrClosed) || socket.calls != 1 {
					t.Fatalf("second flush returned %v after %d wire writes", err, socket.calls)
				}
			}
		})
	}
}
