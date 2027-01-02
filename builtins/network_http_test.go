package builtins

import (
	"runtime"
	"strconv"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func parseHTTPChunkedBody(data []byte, start int) (string, int, string) {
	parser := httpChunkedParser{pos: start}
	return parser.parse(data)
}

func newReadHTTPTestExecution(t *testing.T, owner, programmer types.ObjID, wizard bool, taskID, lastInputTaskID int64) *Execution {
	t.Helper()
	store := dbstore.NewStore()
	addTxnObject(t, store, 0, 0)
	addTxnObject(t, store, programmer, programmer)
	if owner != programmer {
		addTxnObject(t, store, owner, owner)
	}
	connection := types.ObjID(7)
	addTxnObject(t, store, connection, owner)

	manager := taskManagerStub{}
	session := NewSession(NewRegistry(), NoHost())
	configureTestHost(session, func(host *Host) {
		host.ConnManager = &stubConnManager{conn: &stubConn{id: 7, lastInputTaskID: lastInputTaskID}}
		host.TaskManager = manager
	})
	taskValue := task.NewState(taskID, connection, 1000, 5)
	ctx := session.NewExecution(&task.Context{
		Player:     connection,
		Programmer: programmer,
		Store:      store,
	}, taskValue)
	setProgrammerWizard(ctx.Context, wizard)
	return ctx
}

type competingReaders struct {
	taskManagerStub
	tasks []*task.State
}

func (m competingReaders) FindReadingTaskState(player types.ObjID) *task.State {
	for _, reader := range m.tasks {
		if reader.IsReadingFrom(player) {
			return reader
		}
	}
	// Give another caller a chance to check before this one registers.
	runtime.Gosched()
	return nil
}

func TestReadHTTPCompetesWithBlockingRead(t *testing.T) {
	ctx := newReadHTTPTestExecution(t, 2, 2, true, 41, 0)
	var readers competingReaders
	for i := range 32 {
		readers.tasks = append(readers.tasks, task.NewState(int64(i+1), 7, 1000, 5))
	}
	configureTestHost(ctx.Session, func(h *Host) { h.TaskManager = readers })
	start := make(chan struct{})
	results := make(chan types.Result, len(readers.tasks))
	for i, reader := range readers.tasks {
		go func() {
			call := ctx.Session.NewExecution(&task.Context{Player: 7, Programmer: ctx.Programmer, Store: ctx.Store}, reader)
			<-start
			if i%2 == 0 {
				results <- builtinRead(call, []types.Value{types.NewObj(7)})
			} else {
				results <- builtinReadHTTP(call, []types.Value{types.NewStr("request"), types.NewObj(7)})
			}
		}()
	}
	close(start)
	accepted := 0
	for range readers.tasks {
		result := <-results
		if result.Flow == types.FlowSuspend {
			accepted++
		} else if result.Error != types.E_INVARG {
			t.Errorf("unexpected read result: %+v", result)
		}
	}
	if accepted != 1 {
		t.Fatalf("one connection accepted %d competing readers", accepted)
	}
}

func TestReadHTTPExplicitConnectionAllowsOwner(t *testing.T) {
	ctx := newReadHTTPTestExecution(t, 2, 2, false, 41, 0)

	result := builtinReadHTTP(ctx, []types.Value{types.NewStr("request"), types.NewObj(7)})

	if result.Flow != types.FlowSuspend {
		t.Fatalf("read_http result = %#v, want suspend", result)
	}
	if ctx.Task.GetState() != task.TaskSuspended || !ctx.Session.HasPendingHTTPRead(7) {
		t.Fatal("authorized read_http did not install and suspend its reader")
	}
}

func TestReadHTTPExplicitConnectionDeniesUnrelatedProgrammerWithoutSideEffects(t *testing.T) {
	ctx := newReadHTTPTestExecution(t, 2, 3, false, 42, 0)

	result := builtinReadHTTP(ctx, []types.Value{types.NewStr("request"), types.NewObj(7)})

	if !result.IsError() || result.Error != types.E_PERM {
		t.Fatalf("read_http result = %#v, want E_PERM", result)
	}
	if ctx.Task.GetState() == task.TaskSuspended || ctx.Session.HasPendingHTTPRead(7) || ctx.Task.IsHTTPReadSuspended {
		t.Fatal("denied read_http installed or suspended a reader")
	}
}

func TestReadHTTPImplicitConnectionAllowsWizardLastInputTask(t *testing.T) {
	ctx := newReadHTTPTestExecution(t, 2, 2, true, 43, 43)

	result := builtinReadHTTP(ctx, []types.Value{types.NewStr("request")})

	if result.Flow != types.FlowSuspend {
		t.Fatalf("read_http result = %#v, want suspend", result)
	}
	if ctx.Task.GetState() != task.TaskSuspended || !ctx.Session.HasPendingHTTPRead(7) {
		t.Fatal("authorized read_http did not install and suspend its reader")
	}
}

func TestReadHTTPImplicitConnectionDeniesUnrelatedWizardTaskWithoutSideEffects(t *testing.T) {
	ctx := newReadHTTPTestExecution(t, 2, 2, true, 44, 99)

	result := builtinReadHTTP(ctx, []types.Value{types.NewStr("request")})

	if !result.IsError() || result.Error != types.E_PERM {
		t.Fatalf("read_http result = %#v, want E_PERM", result)
	}
	if ctx.Task.GetState() == task.TaskSuspended || ctx.Session.HasPendingHTTPRead(7) || ctx.Task.IsHTTPReadSuspended {
		t.Fatal("denied read_http installed or suspended a reader")
	}
}

func mustMapValue(t *testing.T, value types.Value) types.Value {
	t.Helper()
	if value.Type() != types.TYPE_MAP {
		t.Fatalf("expected map value, got %T", value)
	}
	return value
}

func mustStringAt(t *testing.T, m types.Value, key string) string {
	t.Helper()
	value, ok := m.MapGet(types.NewStr(key))
	if !ok {
		t.Fatalf("missing key %q", key)
	}
	if value.Type() != types.TYPE_STR {
		t.Fatalf("expected string at %q, got %T", key, value)
	}
	return value.Str()
}

func mustIntAt(t *testing.T, m types.Value, key string) int64 {
	t.Helper()
	value, ok := m.MapGet(types.NewStr(key))
	if !ok {
		t.Fatalf("missing key %q", key)
	}
	if value.Type() != types.TYPE_INT {
		t.Fatalf("expected int at %q, got %T", key, value)
	}
	return value.Int()
}

func TestHTTPPartialLines(t *testing.T) {
	for input, code := range map[string]string{
		"NONSENSE":                  "INVALID_METHOD",
		"GET / HTTP/1.1Host: x":     "INVALID_VERSION",
		"GET / HTTP/1.1\r\nBad\x00": "INVALID_HEADER_TOKEN",
	} {
		value, _, done := parseHTTPMessage("request", []byte(input))
		if !done || !value.Equal(newHTTPErrorValue(code)) {
			t.Errorf("%q returned %v, done %t", input, value, done)
		}
	}
	for kind, input := range map[string]string{
		"request":  "M-SEARCH * HTTP/1.1\r\nHost: x\r\n\r\n",
		"response": "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n",
	} {
		var parser httpMessageParser
		for i := range len(input) {
			if v, _, done := parser.parse(kind, []byte(input[:i])); done {
				t.Fatalf("completed at %q: %v", input[:i], v)
			}
		}
	}
}

func TestParseHTTPRequestContentLength(t *testing.T) {
	value, _, complete := parseHTTPMessage("request", []byte("GET /hello HTTP/1.1\r\nContent-Length: 5\r\n\r\nHELLO"))
	if !complete {
		t.Fatal("expected complete request parse")
	}

	result := mustMapValue(t, value)
	if got := mustStringAt(t, result, "method"); got != "GET" {
		t.Fatalf("got method %q", got)
	}
	if got := mustStringAt(t, result, "uri"); got != "/hello" {
		t.Fatalf("got uri %q", got)
	}
	if got := mustStringAt(t, result, "body"); got != "HELLO" {
		t.Fatalf("got body %q", got)
	}
	headersValue, ok := result.MapGet(types.NewStr("headers"))
	if !ok {
		t.Fatal("missing headers")
	}
	headers := mustMapValue(t, headersValue)
	if got := mustStringAt(t, headers, "Content-Length"); got != "5" {
		t.Fatalf("got content-length %q", got)
	}
}

func TestParseHTTPRequestWithoutVersion(t *testing.T) {
	value, _, complete := parseHTTPMessage("request", []byte("GET /legacy\r\nfoo: bar\r\n\r\n"))
	if !complete {
		t.Fatal("expected complete request parse")
	}

	result := mustMapValue(t, value)
	if got := mustStringAt(t, result, "method"); got != "GET" {
		t.Fatalf("got method %q", got)
	}
	if got := mustStringAt(t, result, "uri"); got != "/legacy" {
		t.Fatalf("got uri %q", got)
	}
	headersValue, ok := result.MapGet(types.NewStr("headers"))
	if !ok {
		t.Fatal("missing headers")
	}
	headers := mustMapValue(t, headersValue)
	if got := mustStringAt(t, headers, "foo"); got != "bar" {
		t.Fatalf("got foo header %q", got)
	}
	if _, ok := result.MapGet(types.NewStr("version")); ok {
		t.Fatal("did not expect version key")
	}
}

func TestParseHTTPRequestFoldedHeaders(t *testing.T) {
	data := []byte("GET / HTTP/1.1\r\nLine1:   abc\r\n\tdef\r\n ghi\r\n\t\tjkl\r\n  mno \r\n\t \tqrs\r\nLine2: \t line2\t\r\n\r\n")
	value, _, complete := parseHTTPMessage("request", data)
	if !complete {
		t.Fatal("expected complete request parse")
	}

	headersValue, ok := mustMapValue(t, value).MapGet(types.NewStr("headers"))
	if !ok {
		t.Fatal("missing headers")
	}
	headers := mustMapValue(t, headersValue)
	if got := mustStringAt(t, headers, "Line1"); got != "abcdefghijklmno qrs" {
		t.Fatalf("got Line1 %q", got)
	}
	if got := mustStringAt(t, headers, "Line2"); got != "line2~09" {
		t.Fatalf("got Line2 %q", got)
	}
}

func TestHTTPResponseUntilClose(t *testing.T) {
	for _, pieces := range [][]string{
		{"HTTP/1.0 200 OK~0D~0AA: b~0D~0A~0D~0A", "body"},
		{"HTTP/1.1 200 OK~0D~0AConnection: close~0D~0AA: b~0D~0A~0D~0Abody"},
	} {
		r := NewSession(NewRegistry(), NoHost())
		reader := task.NewState(101, 7, 1000, 5)
		r.prepareHTTPRead(7, 7, "response", reader)
		for _, piece := range pieces {
			if !r.FeedHTTPReader(7, 7, piece, nil) || !r.HasPendingHTTPRead(7) {
				t.Fatalf("returned before EOF after %q: %v", piece, reader.WakeValue)
			}
		}
		r.CloseHeldHTTPInput(7)
		result := mustMapValue(t, reader.WakeValue)
		headers, _ := result.MapGet(types.NewStr("headers"))
		if mustIntAt(t, result, "status") != 200 || mustStringAt(t, headers, "A") != "b" || mustStringAt(t, result, "body") != "body" {
			t.Fatal(result)
		}
	}
}

func TestParseHTTPResponseChunked(t *testing.T) {
	data := []byte("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nTransfer-Encoding: chunked\r\n\r\n25  \r\nThis is the data in the first chunk\r\n\r\n1C\r\nand this is the second one\r\n\r\n0  \r\n\r\n")
	value, _, complete := parseHTTPMessage("response", data)
	if !complete {
		t.Fatal("expected complete response parse")
	}

	result := mustMapValue(t, value)
	if got := mustIntAt(t, result, "status"); got != 200 {
		t.Fatalf("got status %d", got)
	}
	if got := mustStringAt(t, result, "body"); got != "This is the data in the first chunk~0D~0Aand this is the second one~0D~0A" {
		t.Fatalf("got body %q", got)
	}
}

func TestParseHTTPMessageRejectsInvalidChunkFraming(t *testing.T) {
	startLines := map[string]string{
		"request":  "POST / HTTP/1.1",
		"response": "HTTP/1.1 200 OK",
	}
	tests := []struct {
		name, chunk, code string
	}{
		{"empty size", "\r\n", "INVALID_CHUNK_SIZE"},
		{"invalid hex", "Z\r\n", "INVALID_CHUNK_SIZE"},
		{"invalid initial digit before line ending", "Z", "INVALID_CHUNK_SIZE"},
		{"invalid later digit before line ending", "1Z", "INVALID_CHUNK_SIZE"},
		{"negative size", "-1\r\n", "INVALID_CHUNK_SIZE"},
		{"signed zero", "+0\r\n", "INVALID_CHUNK_SIZE"},
		{"overflow", "FFFFFFFFFFFFFFFF\r\n", "INVALID_CHUNK_SIZE"},
		{"missing CR", "1\r\nx!", "STRICT"},
		{"missing LF", "1\r\nx\r!", "STRICT"},
	}
	for kind, startLine := range startLines {
		t.Run(kind, func(t *testing.T) {
			for _, test := range tests {
				t.Run(test.name, func(t *testing.T) {
					data := []byte(startLine + "\r\nTransfer-Encoding: chunked\r\n\r\n" + test.chunk)
					value, consumed, complete := parseHTTPMessage(kind, data)
					if !complete || consumed != len(data) {
						t.Fatalf("parse = %v, consumed %d, complete %t, want error consuming %d", value, consumed, complete, len(data))
					}
					if want := newHTTPErrorValue(test.code); !value.Equal(want) {
						t.Fatalf("parse = %v, want %v", value, want)
					}
				})
			}
		})
	}
}

// Toast's read_http() maps carry only method or status, uri, headers and body
// (src/tasks.cc on_message_complete_callback); no version or reason key.
func TestHTTPUpgradeStopsAtHeaders(t *testing.T) {
	for _, message := range []string{
		"GET / HTTP/1.1\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n",
		"GET / HTTP/1.1\r\nuPgRaDe: other\r\n\r\n",
		"CONNECT example.org:443 HTTP/1.1\r\n\r\n",
	} {
		result, used, complete := parseHTTPMessage("request", []byte(message+"extra"))
		if !complete || used != len(message) || mustIntAt(t, result, "upgrade") != 1 {
			t.Fatalf("%q consumed %d, complete %v: %v", message, used, complete, result)
		}
	}
}

func TestParseHTTPMessageHasOnlyToastKeys(t *testing.T) {
	tests := []struct {
		kind, data string
		want       []string
	}{
		{"request", "GET /x?y=1 HTTP/1.1\r\nHost: localhost\r\n\r\n", []string{"headers", "method", "uri"}},
		{"response", "HTTP/1.1 404 Not Found\r\nContent-Length: 2\r\n\r\nhi", []string{"body", "headers", "status"}},
	}
	for _, test := range tests {
		t.Run(test.kind, func(t *testing.T) {
			value, consumed, complete := parseHTTPMessage(test.kind, []byte(test.data))
			if !complete || consumed != len(test.data) {
				t.Fatalf("parse consumed %d, complete %t, want complete %s", consumed, complete, test.kind)
			}
			result := mustMapValue(t, value)
			if result.Len() != len(test.want) {
				t.Fatalf("%s map = %v, want only keys %v", test.kind, value, test.want)
			}
			for _, key := range test.want {
				if _, ok := result.MapGet(types.NewStr(key)); !ok {
					t.Fatalf("%s map = %v, missing key %q", test.kind, value, key)
				}
			}
		})
	}
}

func TestParseHTTPChunkedBodyWaitsForMissingData(t *testing.T) {
	tests := []struct {
		name string
		data string
	}{
		{
			name: "maximum int64",
			data: "7FFFFFFFFFFFFFFF\r\nAAAA\r\n0\r\n\r\n",
		},
		{
			name: "one byte beyond available data",
			data: "5\r\nAAAA",
		},
		{
			name: "partial Unicode whitespace after size",
			data: "1\xc2",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if body, consumed, framingError := parseHTTPChunkedBody([]byte(test.data), 0); consumed != 0 || framingError != "" {
				t.Fatalf("expected incomplete parse: body %q, consumed %d, error %q", body, consumed, framingError)
			}
		})
	}
}

func FuzzParseHTTPChunkedBody(f *testing.F) {
	f.Add([]byte("7FFFFFFFFFFFFFFF\r\nAAAA\r\n0\r\n\r\n"))
	f.Add([]byte("4\r\nWiki\r\n0\r\n\r\n"))
	f.Add([]byte("FFFFFFFFFFFFFFFF\r\n"))

	f.Fuzz(func(t *testing.T, data []byte) {
		parseHTTPChunkedBody(data, 0)
	})
}

// Style bits for buildValidChunkedEncoding.
const (
	chunkStyleUpperHex      = 1 << iota // A-F instead of a-f in chunk sizes
	chunkStyleLeadingZeros              // "00" before every chunk size
	chunkStyleExtensions                // ";ext=v" after every data chunk size
	chunkStyleLastExtension             // ";last" after the zero-size line's size
	chunkStyleTrailer                   // one trailer field before the final CRLF
)

// buildValidChunkedEncoding encodes body as an HTTP/1.1 chunked body
// (RFC 9112 section 7.1). Each byte of cuts sets the next chunk's length to
// byte+1 (clamped to what is left); once cuts runs out the rest of body is one
// chunk. Only forms accepted by both parseHTTPChunkedBody and Toast's
// http_parser.c are produced: hex size, optional ";" extension, CRLF, data,
// CRLF, then "0", optional trailer fields, and the final CRLF.
func buildValidChunkedEncoding(body, cuts []byte, style uint8) []byte {
	sizeText := func(n int) string {
		s := strconv.FormatInt(int64(n), 16)
		if style&chunkStyleUpperHex != 0 {
			s = strings.ToUpper(s)
		}
		if style&chunkStyleLeadingZeros != 0 {
			s = "00" + s
		}
		return s
	}

	var enc []byte
	rest := body
	for i := 0; len(rest) > 0; i++ {
		n := len(rest)
		if i < len(cuts) {
			n = min(int(cuts[i])+1, len(rest))
		}
		enc = append(enc, sizeText(n)...)
		if style&chunkStyleExtensions != 0 {
			enc = append(enc, ";ext=v"...)
		}
		enc = append(enc, "\r\n"...)
		enc = append(enc, rest[:n]...)
		enc = append(enc, "\r\n"...)
		rest = rest[n:]
	}
	enc = append(enc, sizeText(0)...)
	if style&chunkStyleLastExtension != 0 {
		enc = append(enc, ";last"...)
	}
	enc = append(enc, "\r\n"...)
	if style&chunkStyleTrailer != 0 {
		enc = append(enc, "Trailer-Field: value\r\n"...)
	}
	return append(enc, "\r\n"...)
}

// FuzzParseHTTPChunkedBodyValidEncoding checks decoding, not just termination:
// a valid chunked encoding placed after arbitrary bytes (start offset) and
// followed by arbitrary bytes (pipelined input) must decode to the original
// body, report the absolute end offset of the encoding as consumed, and be
// complete; every strict prefix of it must be reported not complete.
func FuzzParseHTTPChunkedBodyValidEncoding(f *testing.F) {
	f.Add([]byte(""), []byte("Wikipedia in\r\n\r\nchunks."), []byte{3, 4, 13}, []byte(""), uint8(0))
	f.Add([]byte("HTTP/1.1 200 OK\r\n\r\n"), []byte("hello"), []byte{}, []byte("GET / HTTP/1.1\r\n"), uint8(0x1f))
	f.Add([]byte("x"), []byte(""), []byte{}, []byte("0\r\n\r\n"), uint8(chunkStyleTrailer))
	f.Add([]byte(""), []byte("\x00\xff\r\n0\r\n\r\n~"), []byte{0, 0, 255}, []byte(""), uint8(chunkStyleExtensions|chunkStyleUpperHex))

	f.Fuzz(func(t *testing.T, prefix, body, cuts, suffix []byte, style uint8) {
		// The strict-prefix loop is quadratic in the encoding length.
		if len(body) > 1024 || len(prefix) > 64 || len(suffix) > 64 {
			return
		}
		enc := buildValidChunkedEncoding(body, cuts, style)
		data := make([]byte, 0, len(prefix)+len(enc)+len(suffix))
		data = append(data, prefix...)
		data = append(data, enc...)
		data = append(data, suffix...)
		start := len(prefix)
		end := start + len(enc)

		got, consumed, framingError := parseHTTPChunkedBody(data, start)
		if framingError != "" {
			t.Fatalf("valid encoding %q at offset %d rejected: %s", enc, start, framingError)
		}
		if want := EncodeRawToBinary(body); got != want {
			t.Fatalf("encoding %q decoded to %q, want %q", enc, got, want)
		}
		if consumed != end {
			t.Fatalf("encoding %q at offset %d consumed %d, want %d", enc, start, consumed, end)
		}

		for n := start; n < end; n++ {
			if got, consumed, framingError := parseHTTPChunkedBody(data[:n], start); consumed != 0 || framingError != "" {
				t.Fatalf("strict prefix %q of encoding %q reported body %q, consumed %d, error %q", data[start:n], enc, got, consumed, framingError)
			}
		}
	})
}

func TestPrepareHTTPReadReturnsZeroAfterInvalidBinaryInput(t *testing.T) {
	player := types.ObjID(7)
	r := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 7}}).Session

	r.setConnectionOption(int64(player), nil, "hold-input", types.NewInt(1))
	bufferHTTPInput(r.getOrCreateHeldHTTPInput(player), "~ZZ~!!")

	readTask := task.NewState(99, player, 1000, 5)
	value, complete := r.prepareHTTPRead(player, int64(player), "request", readTask)
	if !complete {
		t.Fatal("expected read to complete immediately")
	}

	if value.Type() != types.TYPE_INT {
		t.Fatalf("expected int result, got %T", value)
	}
	if value.Int() != 0 {
		t.Fatalf("got %d, want 0", value.Int())
	}
}

func TestPrepareHTTPReadPublishesSuspendedWaiter(t *testing.T) {
	ctx := newReadHTTPTestExecution(t, 2, 2, true, 99, 0)
	ctx.Task.SetState(task.TaskRunning)
	if _, complete := ctx.Session.prepareHTTPRead(7, 7, "request", ctx.Task); complete {
		t.Fatal("empty HTTP read completed")
	}

	const request = "GET /pending HTTP/1.1~0D~0A~0D~0A"
	if !ctx.Session.FeedHTTPReader(7, 7, request, nil) {
		t.Fatalf("input missed the registered waiter with task state %s", ctx.Task.GetState())
	}
	if got := ctx.Task.GetState(); got != task.TaskQueued {
		t.Fatalf("HTTP reader state = %s, want queued", got)
	}
	if got := mustStringAt(t, mustMapValue(t, ctx.Task.WakeValue), "uri"); got != "/pending" {
		t.Fatalf("HTTP reader resumed with URI %q, want /pending", got)
	}
}

func TestReadHTTPConcurrentInput(t *testing.T) {
	const request = "GET /concurrent HTTP/1.1~0D~0A~0D~0A"
	args := []types.Value{types.NewStr("request"), types.NewObj(7)}
	ctx := newReadHTTPTestExecution(t, 2, 2, true, 99, 0)
	ctx.Session.setConnectionOption(7, nil, "hold-input", types.NewInt(1))
	for i := range 100 {
		ctx.Task = task.NewState(int64(i+1), 7, 1000, 5)
		ctx.Task.SetState(task.TaskRunning)
		start := make(chan struct{})
		handled := make(chan bool)
		go func() {
			<-start
			// The queue keeps the line until a task reads.
			for !ctx.Session.FeedHTTPReader(7, 7, request, nil) {
				runtime.Gosched()
			}
			handled <- true
		}()

		close(start)
		result := builtinReadHTTP(ctx, args)
		if !<-handled {
			t.Fatalf("iteration %d: incoming input was not handled", i)
		}

		value := result.Val
		if result.Flow == types.FlowSuspend {
			if got := ctx.Task.GetState(); got != task.TaskQueued {
				t.Fatalf("iteration %d: HTTP reader state = %s, want queued", i, got)
			}
			value = ctx.Task.WakeValue
		} else if result.IsError() || ctx.Task.GetState() != task.TaskRunning {
			t.Fatalf("iteration %d: buffered read returned %+v with task state %s", i, result, ctx.Task.GetState())
		}
		if got := mustStringAt(t, mustMapValue(t, value), "uri"); got != "/concurrent" {
			t.Fatalf("iteration %d: HTTP reader got URI %q, want /concurrent", i, got)
		}
	}
}

// Toast resumes a read_http() waiter on a closed connection with E_INVARG
// (src/tasks.cc:1656-1670); conformance server/boot_keeps_tasks.yaml.
func TestCloseHeldHTTPInputWakesPendingReadTaskWithInvarg(t *testing.T) {
	player := types.ObjID(8)
	r := NewSession(NewRegistry(), NoHost())

	pending := task.NewState(101, player, 1000, 5)
	if value, complete := r.prepareHTTPRead(player, int64(player), "request", pending); complete {
		t.Fatalf("expected incomplete request to suspend, got %v", value)
	}
	r.CloseHeldHTTPInput(player)

	if got := pending.GetState(); got != task.TaskQueued {
		t.Fatalf("disconnected HTTP read state = %s, want queued", got)
	}
	if got := pending.WakeValue; got.Type() != types.TYPE_ERR || got.ErrCode() != types.E_INVARG {
		t.Fatalf("disconnected HTTP read wake value = %v, want E_INVARG", got)
	}
}

func TestKilledHTTPReadClearsBufferAndAllowsFreshParse(t *testing.T) {
	player := types.ObjID(8)
	r := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 8}}).Session

	r.setConnectionOption(int64(player), nil, "hold-input", types.NewInt(1))
	bufferHTTPInput(r.getOrCreateHeldHTTPInput(player), "GET /1~0D~0Aone: two~0D~0A")

	stalled := task.NewState(101, player, 1000, 5)
	if value, complete := r.prepareHTTPRead(player, int64(player), "request", stalled); complete {
		t.Fatalf("expected partial request to suspend, got %v", value)
	}
	r.CancelHTTPReadTask(stalled.ID)

	bufferHTTPInput(r.getOrCreateHeldHTTPInput(player), "GET /2~0D~0Afoo: bar~0D~0A~0D~0A")

	fresh := task.NewState(102, player, 1000, 5)
	value, complete := r.prepareHTTPRead(player, int64(player), "request", fresh)
	if !complete {
		t.Fatal("expected fresh request to parse immediately")
	}

	result := mustMapValue(t, value)
	if got := mustStringAt(t, result, "method"); got != "GET" {
		t.Fatalf("got method %q", got)
	}
	if got := mustStringAt(t, result, "uri"); got != "/2" {
		t.Fatalf("got uri %q", got)
	}
	headersValue, ok := result.MapGet(types.NewStr("headers"))
	if !ok {
		t.Fatal("missing headers")
	}
	headers := mustMapValue(t, headersValue)
	if got := mustStringAt(t, headers, "foo"); got != "bar" {
		t.Fatalf("got foo header %q", got)
	}
}

func TestReadHTTPCaseInsensitiveTypeAndPermBeforeInvarg(t *testing.T) {
	// Non-wizard targeting an unconnected object they do not own must get E_PERM
	// (not E_INVARG), even with uppercase type strings.
	ctx := newReadHTTPTestExecution(t, 2, 3, false, 50, 0)
	// Replace connection manager with one that has no connection for #7.
	configureTestHost(ctx.Session, func(host *Host) {
		host.ConnManager = &stubConnManager{}
	})

	for _, kind := range []string{"REQUEST", "RESPONSE", "Request", "rEsPoNsE"} {
		result := builtinReadHTTP(ctx, []types.Value{types.NewStr(kind), types.NewObj(7)})
		if !result.IsError() || result.Error != types.E_PERM {
			t.Fatalf("read_http(%q, #7) = %#v, want E_PERM", kind, result)
		}
	}

	// Invalid type still raises E_INVARG before permission checks.
	if result := builtinReadHTTP(ctx, []types.Value{types.NewStr("bogus"), types.NewObj(7)}); !result.IsError() || result.Error != types.E_INVARG {
		t.Fatalf("read_http(bogus, #7) = %#v, want E_INVARG", result)
	}

	// Uppercase type succeeds for an authorized live connection and normalizes kind.
	authCtx := newReadHTTPTestExecution(t, 2, 2, false, 51, 0)
	if result := builtinReadHTTP(authCtx, []types.Value{types.NewStr("REQUEST"), types.NewObj(7)}); result.Flow != types.FlowSuspend {
		t.Fatalf("read_http(REQUEST, #7) = %#v, want suspend", result)
	}
	if !authCtx.Session.FeedHTTPReader(7, 7, "GET /upper HTTP/1.1~0D~0A~0D~0A", nil) {
		t.Fatal("expected input to be handled by uppercase REQUEST waiter")
	}
	if got := mustStringAt(t, mustMapValue(t, authCtx.Task.WakeValue), "uri"); got != "/upper" {
		t.Fatalf("got uri %q, want /upper", got)
	}
}

// boot_player() leaves the connection to its task until the slice ends, so
// read_http() waits there. A later task finds the connection closed, as after
// Toast's main loop (server.cc main_loop, tasks.cc make_http_task).
func TestReadHTTPWaitsOnlyForTheTaskThatBooted(t *testing.T) {
	for _, args := range [][]types.Value{
		{types.NewStr("request"), types.NewObj(7)},
		{types.NewStr("request")},
	} {
		for _, test := range []struct {
			later bool
			want  types.ControlFlow
		}{{false, types.FlowSuspend}, {true, types.FlowException}} {
			ctx := newReadHTTPTestExecution(t, 2, 2, true, 52, 52)
			ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
			t.Cleanup(ctx.StoreTxn.Release)
			conn := &closableConn{stubConn: &stubConn{id: 7, lastInputTaskID: 52}, done: make(chan struct{})}
			configureTestHost(ctx.Session, func(host *Host) {
				host.ConnManager = &bootingConnManager{stubConnManager: &stubConnManager{}, conn: conn}
			})
			if result := builtinBootPlayer(ctx, []types.Value{types.NewObj(7)}); result.IsError() {
				t.Fatalf("boot_player = %#v", result)
			}
			if test.later {
				FlushPendingEffects(ctx)
			}
			if result := builtinReadHTTP(ctx, args); result.Flow != test.want {
				t.Errorf("read_http with %d arguments, in a later task %v = %#v, want flow %v", len(args), test.later, result, test.want)
			}
		}
	}
}

func TestParseHTTPEmptyBodyOmitsBodyKey(t *testing.T) {
	cases := []struct {
		name string
		kind string
		raw  string
	}{
		{"request content-length 0", "request", "POST / HTTP/1.1\r\nContent-Length: 0\r\n\r\n"},
		{"request empty chunked", "request", "POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n"},
		{"response content-length 0", "response", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"},
		{"response empty chunked", "response", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value, consumed, complete := parseHTTPMessage(tc.kind, []byte(tc.raw))
			if !complete || consumed != len(tc.raw) {
				t.Fatalf("complete=%v consumed=%d, want true %d", complete, consumed, len(tc.raw))
			}
			m := mustMapValue(t, value)
			if _, hasBody := m.MapGet(types.NewStr("body")); hasBody {
				t.Fatalf("expected empty body to omit body key, got %v", value)
			}
		})
	}
}

func TestParseHTTPVersionValidation(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		raw     string
		wantErr string
	}{
		{"valid request 1.1", "request", "GET / HTTP/1.1\r\n\r\n", ""},
		{"valid request 2.0", "request", "GET / HTTP/2.0\r\n\r\n", ""},
		{"invalid request non-HTTP", "request", "GET / NOT_HTTP\r\n\r\n", "INVALID_CONSTANT"},
		{"invalid request major 0", "request", "GET / HTTP/0.9\r\n\r\n", "INVALID_VERSION"},
		{"invalid request minor alpha", "request", "GET / HTTP/1.x\r\n\r\n", "INVALID_VERSION"},
		{"invalid request major too large", "request", "GET / HTTP/1000.0\r\n\r\n", "INVALID_VERSION"},
		{"invalid request missing dot", "request", "GET / HTTP/11\r\n\r\n", "INVALID_VERSION"},
		{"valid response 1.1", "response", "HTTP/1.1 200 OK\r\n\r\n", ""},
		{"persistent 1.0", "response", "HTTP/1.0 200 OK\r\nConnection: keep-alive\r\n\r\n", ""},
		{"interim", "response", "HTTP/1.1 100 Continue\r\n\r\n", ""},
		{"no content", "response", "HTTP/1.1 204 No Content\r\n\r\n", ""},
		{"not modified", "response", "HTTP/1.1 304 Not Modified\r\n\r\n", ""},
		{"invalid response major 0", "response", "HTTP/0.9 200 OK\r\n\r\n", "INVALID_VERSION"},
		{"invalid response minor alpha", "response", "HTTP/1.x 200 OK\r\n\r\n", "INVALID_VERSION"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value, _, complete := parseHTTPMessage(tc.kind, []byte(tc.raw))
			if !complete {
				t.Fatalf("expected complete parse for %q", tc.raw)
			}
			if tc.wantErr == "" {
				if _, hasErr := mustMapValue(t, value).MapGet(types.NewStr("error")); hasErr {
					t.Fatalf("unexpected error for %q: %v", tc.raw, value)
				}
				return
			}
			if want := newHTTPErrorValue(tc.wantErr); !value.Equal(want) {
				t.Fatalf("got %v, want %v", value, want)
			}
		})
	}
}

func TestParseHTTPHeaderOverflowAndBodyLimits(t *testing.T) {
	t.Run("incomplete start line exceeds header limit", func(t *testing.T) {
		raw := "GET /" + strings.Repeat("a", httpMaxHeaderSize)
		value, consumed, complete := parseHTTPMessage("request", []byte(raw))
		if !complete || consumed != len(raw) {
			t.Fatalf("complete=%v consumed=%d, want true %d", complete, consumed, len(raw))
		}
		if want := newHTTPErrorValue("HEADER_OVERFLOW"); !value.Equal(want) {
			t.Fatalf("got %v, want %v", value, want)
		}
	})

	t.Run("endless header lines exceed header limit", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("GET / HTTP/1.1\r\n")
		for b.Len() <= httpMaxHeaderSize {
			b.WriteString("X-Pad: " + strings.Repeat("x", 1024) + "\r\n")
		}
		raw := b.String()
		value, consumed, complete := parseHTTPMessage("request", []byte(raw))
		if !complete || consumed != len(raw) {
			t.Fatalf("complete=%v consumed=%d, want true %d", complete, consumed, len(raw))
		}
		if want := newHTTPErrorValue("HEADER_OVERFLOW"); !value.Equal(want) {
			t.Fatalf("got %v, want %v", value, want)
		}
	})

	t.Run("huge content-length rejected immediately without waiting for body", func(t *testing.T) {
		var parser httpMessageParser
		raw := []byte("POST / HTTP/1.1\r\nContent-Length: 999999999999\r\n\r\n")
		value, consumed, complete := parser.parseWithLimit("request", raw, 1024)
		if !complete || consumed != len(raw) {
			t.Fatalf("complete=%v consumed=%d, want true %d", complete, consumed, len(raw))
		}
		if want := newHTTPErrorValue("CB_body"); !value.Equal(want) {
			t.Fatalf("got %v, want %v", value, want)
		}
	})

	t.Run("huge chunk size rejected immediately without buffering", func(t *testing.T) {
		var parser httpMessageParser
		raw := []byte("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n7FFFFFFFFFFFFFFF\r\n")
		value, consumed, complete := parser.parseWithLimit("request", raw, 1024)
		if !complete || consumed != len(raw) {
			t.Fatalf("complete=%v consumed=%d, want true %d", complete, consumed, len(raw))
		}
		if want := newHTTPErrorValue("CB_body"); !value.Equal(want) {
			t.Fatalf("got %v, want %v", value, want)
		}
	})

	t.Run("chunked body exceeding max_string_concat rejected", func(t *testing.T) {
		var parser httpMessageParser
		raw := []byte("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n4\r\nabcd\r\n4\r\nefgh\r\n0\r\n\r\n")
		value, consumed, complete := parser.parseWithLimit("request", raw, 6)
		if !complete || consumed != len(raw) {
			t.Fatalf("complete=%v consumed=%d, want true %d", complete, consumed, len(raw))
		}
		if want := newHTTPErrorValue("CB_body"); !value.Equal(want) {
			t.Fatalf("got %v, want %v", value, want)
		}
	})

	t.Run("chunked trailers exceeding header limit rejected", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n")
		for b.Len() <= httpMaxHeaderSize+100 {
			b.WriteString("X-Trailer: " + strings.Repeat("t", 1024) + "\r\n")
		}
		raw := []byte(b.String())
		value, consumed, complete := parseHTTPMessage("request", raw)
		if !complete || consumed != len(raw) {
			t.Fatalf("complete=%v consumed=%d, want true %d", complete, consumed, len(raw))
		}
		if want := newHTTPErrorValue("HEADER_OVERFLOW"); !value.Equal(want) {
			t.Fatalf("got %v, want %v", value, want)
		}
	})

	t.Run("bufferHTTPInputWithLimit caps total buffer without unbounded append", func(t *testing.T) {
		state := &httpHeldInput{}
		huge := strings.Repeat("a", httpMaxHeaderSize+2048)
		bufferHTTPInputWithLimit(state, huge, 1024)
		if len(state.buffer) != 0 {
			t.Fatalf("expected buffer cleared on overflow, got %d bytes", len(state.buffer))
		}
		value, complete := takeHTTPMessageWithLimit(state, "request", 1024)
		if !complete {
			t.Fatal("expected overflow error message immediately")
		}
		if want := newHTTPErrorValue("HEADER_OVERFLOW"); !value.Equal(want) {
			t.Fatalf("got %v, want %v", value, want)
		}
	})
}
