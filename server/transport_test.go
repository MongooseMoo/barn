package server

import (
	"bytes"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// connFromReader wraps a bytes.Reader to satisfy net.Conn for testing
type fakeConn struct {
	*bytes.Reader
}

func (f *fakeConn) Write(b []byte) (int, error)        { return 0, nil }
func (f *fakeConn) Close() error                       { return nil }
func (f *fakeConn) LocalAddr() net.Addr                { return nil }
func (f *fakeConn) RemoteAddr() net.Addr               { return &net.TCPAddr{} }
func (f *fakeConn) SetDeadline(t time.Time) error      { return nil }
func (f *fakeConn) SetReadDeadline(t time.Time) error  { return nil }
func (f *fakeConn) SetWriteDeadline(t time.Time) error { return nil }

func newTestTransport(data []byte) *TCPTransport {
	conn := &fakeConn{bytes.NewReader(data)}
	return NewTCPTransport(conn)
}

func TestBufferedCRLFConsumedWithLine(t *testing.T) {
	transport := newTestTransport([]byte("first\r\nsecond\r\n"))
	if err := transport.WaitInput(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"first", "second"} {
		line, oob, complete, err := transport.ReadBufferedInput()
		if err != nil || !complete || oob || line != want {
			t.Fatalf("read %q, oob=%v complete=%v err=%v, want %q", line, oob, complete, err, want)
		}
	}
	if n := transport.reader.Buffered(); n != 0 {
		t.Fatalf("CRLF left %d buffered bytes", n)
	}
}

func TestBufferedTextLineLimit(t *testing.T) {
	transport := newTestTransport([]byte("ab\r\n"))
	transport.lineBuf.Write(bytes.Repeat([]byte{'x'}, maxLineBytes-2))
	if err := transport.WaitInput(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := transport.ReadBufferedInput(); !errors.Is(err, errMaxLineBytes) {
		t.Fatalf("terminator after MAX_LINE_BYTES = %v", err)
	}
}

func TestBufferedTextPreservesModeBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, text, next, want string
	}{
		{"buffered", "a\x01b\t\x80\x7f\r\n\x00x", "", "~00x"},
		{"split", "a\x01b\t\x80\x7f\r", "\n\x00x", "~0A~00x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := newTestTransport([]byte(tc.text))
			if err := transport.WaitInput(); err != nil {
				t.Fatal(err)
			}
			line, oob, complete, err := transport.ReadBufferedInput()
			if err != nil || !complete || oob || line != "ab\t" {
				t.Fatalf("read %q, oob=%v complete=%v err=%v", line, oob, complete, err)
			}
			if tc.next != "" {
				transport.reader.Reset(bytes.NewReader([]byte(tc.next)))
			}
			if got, err := transport.ReadChunk(); err != nil || got != tc.want {
				t.Fatalf("chunk %q, err=%v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestFinalResponseAndSuffixShareOneWrite(t *testing.T) {
	socket := &batchOutputSocket{}
	conn := NewConnection(1, NewTCPTransport(socket))
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.sendFinalResponse("answer", "end", nil); err != nil {
		t.Fatal(err)
	}
	if socket.calls != 1 || socket.bytes.String() != "answer\r\nend\r\n" || len(socket.deadline) != 2 {
		t.Fatalf("writes=%d payload=%q deadlines=%v", socket.calls, socket.bytes.String(), socket.deadline)
	}
}

func BenchmarkBufferedCRLF(b *testing.B) {
	const lines = 128
	payload := bytes.Repeat([]byte("say The quick brown fox jumps over the lazy dog.\r\n"), lines)
	transport := newTestTransport(nil)
	var reader bytes.Reader
	b.SetBytes(int64(len(payload)))
	for b.Loop() {
		reader.Reset(payload)
		transport.reader.Reset(&reader)
		for n := 0; n < lines; {
			line, oob, complete, err := transport.ReadBufferedInput()
			if err != nil || oob || complete && len(line) != len(payload)/lines-2 {
				b.Fatalf("read %q, oob=%v complete=%v err=%v", line, oob, complete, err)
			}
			if complete {
				n++
			}
		}
	}
}

func TestPipeTransportConcurrentSendAndClose(t *testing.T) {
	transport := NewPipeTransport()

	const senders = 256
	var wg sync.WaitGroup
	wg.Add(senders)
	for range senders {
		go func() {
			defer wg.Done()
			_ = transport.Send("input")
		}()
	}
	wg.Add(senders)
	for range senders {
		go func() {
			defer wg.Done()
			_ = transport.WriteOutput("output", true)
		}()
	}

	if err := transport.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	wg.Wait()

	if err := transport.Send("after close"); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Send() after Close() error = %v, want %v", err, net.ErrClosed)
	}
	if err := transport.WriteOutput("after close", true); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("WriteLine() after Close() error = %v, want %v", err, net.ErrClosed)
	}
}

func TestTextErase(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"lookk\b here\x7f\x7f\x7f\x7fme\r\n", "look me"},
		{"ab\b\b\bc\r\n", "c"},
		{"\b\bx\r\n", "x"},
		{"é界\b🌐\x7f!\n", "é!"},
		{"a\x80\bb\n", "ab"},
	} {
		for _, chunks := range [][]byte{nil, {0}} {
			transport := NewTCPTransport(&tcpFuzzConn{
				fakeConn: &fakeConn{bytes.NewReader([]byte(tc.input))},
				chunks:   chunks,
			})
			if got, err := transport.ReadLine(); err != nil || got != tc.want {
				t.Errorf("input %q, chunks %v: got %q, %v, want %q", tc.input, chunks, got, err, tc.want)
			}
		}
	}
}

func TestBinaryPreservesEraseBytes(t *testing.T) {
	transport := newTestTransport([]byte("a\bb\x7f"))
	if got, err := transport.ReadChunk(); err != nil || got != "a~08b~7F" {
		t.Fatalf("binary chunk = %q, %v", got, err)
	}
}

func TestReadLinePlainText(t *testing.T) {
	transport := newTestTransport([]byte("hello world\r\n"))
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "hello world" {
		t.Errorf("expected %q, got %q", "hello world", line)
	}
}

func TestReadLineLFOnly(t *testing.T) {
	transport := newTestTransport([]byte("hello\n"))
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "hello" {
		t.Errorf("expected %q, got %q", "hello", line)
	}
}

func TestReadLineCROnly(t *testing.T) {
	transport := newTestTransport([]byte("hello\r"))
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "hello" {
		t.Errorf("expected %q, got %q", "hello", line)
	}
}

func TestReadLineCRLFDoesNotDoubleDeliver(t *testing.T) {
	// CR\nLF should produce one line, not two
	transport := newTestTransport([]byte("first\r\nsecond\r\n"))
	line1, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line1 != "first" {
		t.Errorf("expected %q, got %q", "first", line1)
	}

	line2, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line2 != "second" {
		t.Errorf("expected %q, got %q", "second", line2)
	}
}

func TestReadLineStripsIACWILL(t *testing.T) {
	// IAC WILL ECHO followed by normal text
	data := []byte{0xFF, 0xFB, 0x01, 'h', 'e', 'l', 'l', 'o', '\n'}
	transport := newTestTransport(data)
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "hello" {
		t.Errorf("expected %q, got %q", "hello", line)
	}
}

func TestTelnetReadOrder(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		chunks     []byte
		want       []readInput
	}{
		{"negotiation and subnegotiation", "x\xff\xfb\x1fy\r\n\xff\xfa\x1f\x00P\x00\x18\xff\xf0z\r\nend\r\n", nil,
			[]readInput{{"xy", false}, {"z", false}, {"end", false}, {"~FF~FB~1F~FF~FA~1F~00P~00~18~FF~F0", true}}},
		{"leading command", "\xff\xfb\x01hi\n", nil,
			[]readInput{{"hi", false}, {"~FF~FB~01", true}}},
		{"mid-line command", "he\xff\xfb\x01llo\n", nil,
			[]readInput{{"hello", false}, {"~FF~FB~01", true}}},
		{"no terminator", "\xff\xf1\xff\xfd\x03", nil,
			[]readInput{{"~FF~F1~FF~FD~03", true}}},
		// The first read ends with a partial WILL. It belongs to the
		// second read, where its option byte arrives.
		{"split command", "a\xff\xf1\xff\xfb\x01b\n", []byte{4, 2},
			[]readInput{{"~FF~F1", true}, {"ab", false}, {"~FF~FB~01", true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := NewTCPTransport(&tcpFuzzConn{
				fakeConn: &fakeConn{bytes.NewReader([]byte(tc.data))},
				chunks:   tc.chunks,
			})
			for _, want := range tc.want {
				line, oob, err := transport.ReadInput()
				if err != nil || line != want.line || oob != want.outOfBand {
					t.Fatalf("got %q, OOB=%v, err=%v, want %+v", line, oob, err, want)
				}
			}
			if line, _, err := transport.ReadInput(); err != io.EOF {
				t.Fatalf("got %q, %v, want EOF", line, err)
			}
		})
	}
}

func TestBufferedTelnetSurvivesMove(t *testing.T) {
	transport := newTestTransport([]byte("\xff\xf1one\n\xff\xfb\x01two\n"))
	if err := transport.WaitInput(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []readInput{{"one", false}, {"two", false}, {"~FF~F1~FF~FB~01", true}} {
		moved, err := restoreTCPTransport(&fakeConn{bytes.NewReader(nil)}, transport.inputState())
		if err != nil {
			t.Fatal(err)
		}
		transport = moved
		line, oob, complete, err := transport.ReadBufferedInput()
		if err != nil || !complete || line != want.line || oob != want.outOfBand {
			t.Fatalf("got %q, OOB=%v, complete=%v, err=%v, want %+v", line, oob, complete, err, want)
		}
	}
}

func TestReadLineStripsIACWONT(t *testing.T) {
	// IAC WONT ECHO
	data := []byte{0xFF, 0xFC, 0x01, 'h', 'i', '\n'}
	transport := newTestTransport(data)
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "hi" {
		t.Errorf("expected %q, got %q", "hi", line)
	}
}

func TestReadLineStripsIACDO(t *testing.T) {
	// IAC DO SGA (suppress go ahead)
	data := []byte{0xFF, 0xFD, 0x03, 't', 'e', 's', 't', '\n'}
	transport := newTestTransport(data)
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "test" {
		t.Errorf("expected %q, got %q", "test", line)
	}
}

func TestReadLineStripsIACDONT(t *testing.T) {
	// IAC DONT ECHO
	data := []byte{0xFF, 0xFE, 0x01, 'o', 'k', '\n'}
	transport := newTestTransport(data)
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "ok" {
		t.Errorf("expected %q, got %q", "ok", line)
	}
}

func TestReadLineStripsSubnegotiation(t *testing.T) {
	// IAC SB NAWS <4 bytes> IAC SE followed by text
	data := []byte{
		0xFF, 0xFA, 0x1F, 0x00, 0x50, 0x00, 0x18, 0xFF, 0xF0, // IAC SB NAWS 0 80 0 24 IAC SE
		'h', 'i', '\n',
	}
	transport := newTestTransport(data)
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "hi" {
		t.Errorf("expected %q, got %q", "hi", line)
	}
}

func TestReadLineMultipleIACInRow(t *testing.T) {
	// Multiple IAC sequences before text
	data := []byte{
		0xFF, 0xFB, 0x01, // IAC WILL ECHO
		0xFF, 0xFD, 0x03, // IAC DO SGA
		0xFF, 0xFB, 0x1F, // IAC WILL NAWS
		'c', 'o', 'n', 'n', 'e', 'c', 't', ' ', 'w', 'i', 'z', 'a', 'r', 'd', '\n',
	}
	transport := newTestTransport(data)
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "connect wizard" {
		t.Errorf("expected %q, got %q", "connect wizard", line)
	}
}

func TestReadLineIACMidLine(t *testing.T) {
	// IAC sequence in the middle of a line
	data := []byte{'h', 'e', 0xFF, 0xFB, 0x01, 'l', 'l', 'o', '\n'}
	transport := newTestTransport(data)
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "hello" {
		t.Errorf("expected %q, got %q", "hello", line)
	}
}

func TestReadLineEOFNoNewline(t *testing.T) {
	// ToastStunt drops a last line without a line end (network.cc pull_input).
	for _, buffered := range []bool{false, true} {
		transport := newTestTransport([]byte("whole\npartial"))
		var lines []string
		for {
			line, complete := "", true
			var err error
			if buffered {
				line, _, complete, err = transport.ReadBufferedInput()
			} else {
				line, err = transport.ReadLine()
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if complete {
				lines = append(lines, line)
			}
		}
		if len(lines) != 1 || lines[0] != "whole" {
			t.Errorf("buffered %v: got lines %q, want only the whole one", buffered, lines)
		}
	}
}

func TestReadLineEmptyInput(t *testing.T) {
	transport := newTestTransport([]byte{})
	_, err := transport.ReadLine()
	if err != io.EOF {
		t.Errorf("expected io.EOF, got %v", err)
	}
}

func TestReadLineOnlyIAC(t *testing.T) {
	// Only IAC sequences with no text, then newline
	data := []byte{0xFF, 0xFB, 0x01, 0xFF, 0xFD, 0x03, '\n'}
	transport := newTestTransport(data)
	line, err := transport.ReadLine()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if line != "" {
		t.Errorf("expected empty string, got %q", line)
	}
}
