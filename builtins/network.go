package builtins

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"

	"github.com/MongooseMoo/barn/internal/listener"
	taskpkg "github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

// ConnectionManager interface to avoid import cycle.
type ConnectionManager interface {
	GetConnection(player types.ObjID) Connection
	ConnectedPlayers(showAll bool) []types.ObjID
	BootPlayer(player types.ObjID) error
	RecyclePlayer(player types.ObjID) error
	SwitchPlayerWithOptions(oldPlayer, newPlayer types.ObjID, silent bool) error
	GetListenPort() int
	ListenerInfos() []listener.Info
	AddListener(spec listener.Spec) (listener.Descriptor, error)
	RemoveListener(desc listener.Descriptor) error
	// OpenNetworkConnection opens an outbound connection and returns its
	// connection object. It returns a *HostLookupError when the host has no
	// address in the requested family and a *TLSHandshakeError when TLS was
	// requested and the handshake failed.
	OpenNetworkConnection(ctx context.Context, request OutboundConnection) (types.ObjID, error)
	// ConnectionNameLookup resolves the connection's remote address; ctx
	// cancels a reverse lookup that has not answered.
	ConnectionNameLookup(ctx context.Context, player types.ObjID, rewrite bool) (string, error)
}

// OutboundConnection is an open_network_connection() request (Toast
// server.cc bf_open_network_connection).
type OutboundConnection struct {
	Host    string
	Port    int64
	Timeout time.Duration
	IPv6    bool
	TLS     bool
	Policy  *config.OutboundPolicy
	// HasListener is the "listener" option: Listener handles the connection
	// instead of #0, and it gets an initial empty login line.
	HasListener bool
	Listener    types.ObjID
}

// HostLookupError is an outbound host that did not resolve in the requested
// address family; open_network_connection raises it as Toast's
// (E_INVARG, "getaddrinfo error", Detail).
type HostLookupError struct {
	Detail string
	Err    error
}

func (e *HostLookupError) Error() string { return e.Err.Error() }
func (e *HostLookupError) Unwrap() error { return e.Err }

// TLSHandshakeError is a failed outbound TLS handshake; open_network_connection
// raises it as Toast's (E_INVARG, "TLS connection failed", Detail).
type TLSHandshakeError struct {
	Detail string
	Err    error
}

func (e *TLSHandshakeError) Error() string { return e.Err.Error() }
func (e *TLSHandshakeError) Unwrap() error { return e.Err }

// Connection interface to avoid import cycle.
type Connection interface {
	ConnectionID() int64
	Done() <-chan struct{}
	Send(message string) error
	// SendNotification delivers notes in order; the transport may write a
	// run of them together.
	SendNotification(...taskpkg.PendingNotification) error
	Buffer(message string)
	Flush() error
	RemoteAddr() string
	LocalAddr() string
	GetOutputPrefix() string
	GetOutputSuffix() string
	BufferedOutputLength() int
	ConnectedSeconds() int64
	IdleSeconds() int64
	GetResolvedName() string
	ListenerPort() (int64, bool)
}

type outboundConnectionInfo interface {
	IsOutbound() bool
}

type inputWakeConnection interface {
	WakeInputReader()
}

type lastInputTaskConnection interface {
	LastInputTaskID() int64
}

type queueStateConnection interface {
	ListenerObject() types.ObjID
	InputSuspended() bool
}

type queueInputObserver interface {
	QueueInputInfo(player types.ObjID, connectionID int64) (bytes, usage int64)
}

type offlineInputObserver interface {
	OfflineInputInfo(player types.ObjID, taskID int64) (info OfflineInput, ok bool)
	// OfflineInputPlayers lists the players OfflineInputInfo has a queue for.
	OfflineInputPlayers(taskID int64) []types.ObjID
}

// OfflineInput describes the input queue of a player without a connection.
type OfflineInput struct {
	Bytes, Usage          int64
	Handler               types.ObjID
	LastInputTaskID       int64
	HoldInput, DisableOOB bool
	// Connected is true for the task that runs the disconnect hook.
	Connected bool
}

func runningTaskID(ctx *Execution) int64 {
	if ctx.Task == nil {
		return 0
	}
	return ctx.Task.ID
}

func offlineInput(ctx *Execution, player types.ObjID) (info OfflineInput, ok bool) {
	if observer, observes := hostOf(ctx).InputForcer.(offlineInputObserver); observes {
		return observer.OfflineInputInfo(player, runningTaskID(ctx))
	}
	return OfflineInput{Usage: -1}, false
}

// InputForcer allows builtins to inject input lines into a player's stream.
// Implemented by the execution engine to avoid import cycles.
type InputForcer interface {
	ForceInput(player types.ObjID, line string, atFront bool, onProcessed func())
}

type pendingInputQueue interface {
	AwaitInput(player types.ObjID, connectionID int64, t *taskpkg.State)
	FreezeInput(player types.ObjID, connectionID int64, t *taskpkg.State) (done func())
	HasPendingInput(player types.ObjID, connectionID int64) bool
	ReadPendingInput(player types.ObjID, connectionID int64) (string, bool)
	FlushPendingInput(player types.ObjID, connectionID int64) []string
}

// touchInput is called before a builtin changes player's input queue or what may
// leave it, and the function it returns after that. Toast looks at the queue
// again only when the task's slice is over: no line runs while a task runs.
func touchInput(ctx *Execution, player types.ObjID, connectionID int64) (done func()) {
	if queue, ok := hostOf(ctx).InputForcer.(pendingInputQueue); ok {
		return queue.FreezeInput(player, connectionID, ctx.Task)
	}
	return func() {}
}

// ReportFlushedInput sends the pending-input report to the affected connection.
func ReportFlushedInput(lines []string, send func(string) error) {
	if len(lines) == 0 {
		_ = send(">> No pending input to flush...")
		return
	}
	_ = send(">> Flushing the following pending input:")
	for _, line := range lines {
		_ = send(">>     " + line)
	}
	_ = send(">> (Done flushing)")
}

type httpReadWaiter struct {
	task *taskpkg.State
	kind string
}

type httpHeldInput struct {
	buffer         []byte
	bufferCapacity int // capacity of the owned allocation before advancing buffer
	invalidCount   int
	overflowCode   string
	waiters        []httpReadWaiter
	parser         httpMessageParser
}

// consumeHTTPBuffer advances only unread bytes. Both immediate and queued reads
// release an empty allocation; callers compact surviving input at their boundary.
// The held-input mutex protects the buffer and its ownership metadata.
func consumeHTTPBuffer(state *httpHeldInput, consumed int) {
	if consumed <= 0 {
		return
	}
	if state.bufferCapacity == 0 {
		state.bufferCapacity = cap(state.buffer)
	}
	state.parser = httpMessageParser{}
	state.buffer = state.buffer[consumed:]
	if len(state.buffer) == 0 {
		state.buffer = nil
		state.bufferCapacity = 0
	}
}

func compactHTTPBuffer(state *httpHeldInput) {
	if len(state.buffer) == 0 {
		state.buffer = nil
		state.bufferCapacity = 0
		return
	}
	// Small allocations may remain until the next message completes. Large
	// allocations are released once three quarters have been consumed. Immediate
	// reads then copy geometrically; queued drains copy at most once, after looping.
	if state.bufferCapacity >= 64<<10 && len(state.buffer) <= state.bufferCapacity/4 {
		state.buffer = append([]byte(nil), state.buffer...)
		state.bufferCapacity = cap(state.buffer)
	}
}

// HTTPInputQueue is the queue that a line for read_http() comes from.
type HTTPInputQueue interface {
	HoldUntilRun(t *taskpkg.State)
}

type httpWake struct {
	task  *taskpkg.State
	value types.Value
}

func parseConnectionTarget(v types.Value) (types.ObjID, bool) {
	switch v.Type() {
	case types.TYPE_OBJ, types.TYPE_ANON:
		return v.ID(), true
	case types.TYPE_INT:
		return types.ObjID(v.Int()), true
	default:
		return types.ObjNothing, false
	}
}

func resolveConnection(ctx *Execution, player types.ObjID) Connection {
	cm := hostOf(ctx).ConnManager
	if cm == nil {
		return nil
	}
	view := pendingPlayerView(ctx, player)
	if view.gone {
		return nil
	}
	return cm.GetConnection(view.registered)
}

// resolveLiveConnection is resolveConnection for the builtins Toast gates on
// `!h || h->disconnect_me` (server.cc bf_connection_info, bf_connected_seconds,
// bf_idle_seconds, bf_connection_name, bf_name_lookup, bf_set_connection_option,
// bf_connection_options, bf_notify). boot_player closes a connection at once, but it stays
// registered until its disconnect event is processed; like Toast's
// disconnect_me, a closed lifetime means there is no connection.
//
// Inside a transaction boot_player and switch_player are deferred to commit
// (pending effects), but Toast acts at the call, so the task's own later calls
// already see the result; pendingPlayerView gives that task-local view.
func resolveLiveConnection(ctx *Execution, player types.ObjID) Connection {
	if pendingPlayerView(ctx, player).booted {
		return nil
	}
	conn := resolveConnection(ctx, player)
	if conn == nil {
		return nil
	}
	select {
	case <-conn.Done():
		return nil
	default:
		return conn
	}
}

// connectionOptionNames is the order of connection_options(): the option
// tables of Toast's server.cc, tasks.cc and network.cc.
var connectionOptionNames = [...]string{
	"binary",
	"flush-command", "hold-input", "disable-oob", "intrinsic-commands",
	"client-echo", "keep-alive",
}

// validConnectionOption takes a name in lower case: Toast compares option names
// without regard to case.
func validConnectionOption(name string) bool {
	return slices.Contains(connectionOptionNames[:], name)
}

var intrinsicCommandNames = [...]string{".program", "PREFIX", "SUFFIX", "OUTPUTPREFIX", "OUTPUTSUFFIX"}

func defaultIntrinsicCommands() types.Value {
	names := make([]types.Value, 0, len(intrinsicCommandNames))
	for _, name := range intrinsicCommandNames {
		names = append(names, types.NewStr(name))
	}
	return types.NewList(names)
}

func normalizeIntrinsicCommands(value types.Value) (types.Value, bool) {
	switch value.Type() {
	case types.TYPE_INT:
		if value.Truthy() {
			return defaultIntrinsicCommands(), true
		}
		return types.NewList(nil), true
	case types.TYPE_LIST:
		var enabled [len(intrinsicCommandNames)]bool
		for i := 1; i <= value.Len(); i++ {
			entry := value.Get(i)
			if entry.Type() != types.TYPE_STR {
				return types.None, false
			}
			name := entry.Str()
			if command.LookupIntrinsic(name, command.IntrinsicBeforeDoCommand) == command.IntrinsicProgram {
				name = ".program"
			}
			index := slices.Index(intrinsicCommandNames[:], name)
			if index < 0 {
				return types.None, false
			}
			enabled[index] = true
		}
		names := make([]types.Value, 0, len(intrinsicCommandNames))
		for i, name := range intrinsicCommandNames {
			if enabled[i] {
				names = append(names, types.NewStr(name))
			}
		}
		return types.NewList(names), true
	default:
		return types.None, false
	}
}

func keepAliveOption(enabled bool, idle, interval, count int64) types.Value {
	return types.NewMap([][2]types.Value{
		{types.NewStr("enabled"), boolInt(enabled)},
		{types.NewStr("idle"), types.NewInt(idle)},
		{types.NewStr("interval"), types.NewInt(interval)},
		{types.NewStr("count"), types.NewInt(count)},
	})
}

const defaultFlushCommand = ".flush"

var defaultFlushCommandValue = types.NewStr(defaultFlushCommand)

var defaultKeepAliveOption = keepAliveOption(false, 300, 120, 5)

func normalizeKeepAlive(previous, requested types.Value) (types.Value, bool) {
	if requested.Type() != types.TYPE_INT && requested.Type() != types.TYPE_MAP {
		return types.None, false
	}
	var settings [3]int64
	for i, name := range [...]string{"idle", "interval", "count"} {
		key := types.NewStr(name)
		value, _ := previous.MapGet(key)
		settings[i] = value.Int()
		if requested.Type() == types.TYPE_MAP {
			if value, ok := requested.GetWithCase(key, false); ok && value.Type() == types.TYPE_INT && value.Int() > 0 {
				if value.Int() > math.MaxInt32 {
					return types.None, false
				}
				settings[i] = value.Int()
			}
		}
	}
	return keepAliveOption(requested.Truthy(), settings[0], settings[1], settings[2]), true
}

// KeepAliveConfig returns the socket setting for a value of the keep-alive option.
func KeepAliveConfig(option types.Value) net.KeepAliveConfig {
	enabled, _ := option.MapGet(types.NewStr("enabled"))
	idle, _ := option.MapGet(types.NewStr("idle"))
	interval, _ := option.MapGet(types.NewStr("interval"))
	count, _ := option.MapGet(types.NewStr("count"))
	return net.KeepAliveConfig{
		Enable: enabled.Truthy(), Idle: time.Duration(idle.Int()) * time.Second,
		Interval: time.Duration(interval.Int()) * time.Second, Count: int(count.Int()),
	}
}

func defaultConnectionOptions() map[string]types.Value {
	return map[string]types.Value{
		"hold-input":         types.NewInt(0),
		"client-echo":        types.NewInt(1),
		"disable-oob":        types.NewInt(0),
		"binary":             types.NewInt(0),
		"flush-command":      defaultFlushCommandValue,
		"keep-alive":         defaultKeepAliveOption,
		"intrinsic-commands": defaultIntrinsicCommands(),
	}
}

func (r *Session) getConnectionOptions(connectionID int64) map[string]types.Value {
	state := &r.runtime.connectionOptions
	state.mu.RLock()
	defer state.mu.RUnlock()
	out := defaultConnectionOptions()
	if _, enabled := state.binary.Load(connectionID); enabled {
		out["binary"] = types.NewInt(1)
	}
	if command, ok := state.flushDefaults[connectionID]; ok {
		out["flush-command"] = command
	}
	// Copy under the read lock: setConnectionOption mutates the stored map in
	// place, so releasing before the copy races a concurrent writer.
	for k, v := range state.byConnection[connectionID] {
		out[k] = v
	}
	return out
}

// Binary mode is read on every notification and input line. Its sole source
// is a concurrent set, with writers still serialized against disconnect.
func (r *Session) getConnectionOption(connectionID int64, name string) (types.Value, bool) {
	state := &r.runtime.connectionOptions
	if name == "binary" {
		_, enabled := state.binary.Load(connectionID)
		return boolInt(enabled), true
	}
	state.mu.RLock()
	if value, ok := state.byConnection[connectionID][name]; ok {
		state.mu.RUnlock()
		return value, true
	}
	if name == "flush-command" {
		command, ok := state.flushDefaults[connectionID]
		state.mu.RUnlock()
		if ok {
			return command, true
		}
		return defaultFlushCommandValue, true
	}
	state.mu.RUnlock()

	switch name {
	case "hold-input", "disable-oob":
		return types.NewInt(0), true
	case "keep-alive":
		return defaultKeepAliveOption, true
	case "client-echo":
		return types.NewInt(1), true
	case "intrinsic-commands":
		return defaultIntrinsicCommands(), true
	default:
		return types.None, false
	}
}

func (r *Session) setConnectionOption(connectionID int64, done <-chan struct{}, name string, value types.Value) bool {
	state := &r.runtime.connectionOptions
	state.mu.Lock()
	defer state.mu.Unlock()

	// Disconnect cancels before Forget takes this mutex. A mutation that wins
	// this check is deleted afterward; one that loses cannot recreate the bag.
	select {
	case <-done:
		return false
	default:
	}
	if name == "binary" {
		if value.Truthy() {
			state.binary.Store(connectionID, struct{}{})
		} else {
			state.binary.Delete(connectionID)
		}
		return true
	}
	existing, ok := state.byConnection[connectionID]
	if !ok {
		existing = make(map[string]types.Value)
		state.byConnection[connectionID] = existing
	}
	existing[name] = value
	return true
}

// FlushHTTPInput discards the input that a finished read_http() left behind.
func (r *Session) FlushHTTPInput(player types.ObjID) {
	stateSet := &r.runtime.heldHTTPInput
	stateSet.mu.Lock()
	defer stateSet.mu.Unlock()
	if state := stateSet.byPlayer[player]; state != nil {
		pruneHTTPWaitersLocked(state)
		// A live parser owns bytes that have already left the input queue.
		if len(state.waiters) == 0 {
			delete(stateSet.byPlayer, player)
		}
	}
}

// IsReading reports whether a task waits in read() or read_http() for player's input.
func (r *Session) IsReading(player types.ObjID) bool {
	if mgr := r.host.TaskManager; mgr != nil && mgr.FindReadingTaskState(player) != nil {
		return true
	}
	return r.HasPendingHTTPRead(player)
}

func (r *Session) heldInputEnabled(connectionID int64) bool {
	return r.ConnectionOptionTruthy(connectionID, "hold-input")
}

func (r *Session) ConnectionOptionTruthy(connectionID int64, name string) bool {
	value, ok := r.getConnectionOption(connectionID, name)
	return ok && value.Truthy()
}

// InputOptions returns hold-input and disable-oob of a connection.
func (r *Session) InputOptions(connectionID int64) (hold, disableOOB bool) {
	state := &r.runtime.connectionOptions
	state.mu.RLock()
	defer state.mu.RUnlock()
	options := state.byConnection[connectionID]
	if len(options) == 0 {
		return false, false
	}
	return options["hold-input"].Truthy(), options["disable-oob"].Truthy()
}

// InitializeConnectionFlushCommand captures the server's default at acceptance.
func (r *Session) InitializeConnectionFlushCommand(connectionID int64, command string) {
	if command == defaultFlushCommand {
		return
	}
	state := &r.runtime.connectionOptions
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.flushDefaults == nil {
		state.flushDefaults = make(map[int64]types.Value)
	}
	state.flushDefaults[connectionID] = types.NewStr(command)
}

// MatchesFlushCommand reports whether a socket text line invokes its flush command.
func (r *Session) MatchesFlushCommand(connectionID int64, line string) bool {
	value, _ := r.getConnectionOption(connectionID, "flush-command")
	return matchesFlushCommand(value, line)
}

func matchesFlushCommand(value types.Value, line string) bool {
	return value.Type() == types.TYPE_STR && value.Str() != "" && strings.EqualFold(line, value.Str())
}

// IntrinsicCommandEnabled reports whether the socket admits the canonical command name.
func (r *Session) IntrinsicCommandEnabled(connectionID int64, name string) bool {
	value, _ := r.getConnectionOption(connectionID, "intrinsic-commands")
	if value.Type() != types.TYPE_LIST {
		return false
	}
	for i := 1; i <= value.Len(); i++ {
		if value.Get(i).Str() == name {
			return true
		}
	}
	return false
}

// ForgetConnectionOptions drops only the options owned by this physical socket.
// Player identity may already belong to a replacement connection.
func (r *Session) ForgetConnectionOptions(connectionID int64) {
	state := &r.runtime.connectionOptions
	state.mu.Lock()
	delete(state.byConnection, connectionID)
	delete(state.flushDefaults, connectionID)
	state.binary.Delete(connectionID)
	state.mu.Unlock()
}

func (r *Session) getOrCreateHeldHTTPInput(player types.ObjID) *httpHeldInput {
	state, ok := r.runtime.heldHTTPInput.byPlayer[player]
	if !ok {
		state = &httpHeldInput{}
		r.runtime.heldHTTPInput.byPlayer[player] = state
	}
	return state
}

func trimHTTPLeadingWhitespace(data []byte) []byte {
	start := 0
	for start < len(data) && (data[start] == ' ' || data[start] == '\t') {
		start++
	}
	return data[start:]
}

func isHTTPTokenByte(b byte) bool {
	switch {
	case b >= '0' && b <= '9':
		return true
	case b >= 'A' && b <= 'Z':
		return true
	case b >= 'a' && b <= 'z':
		return true
	}

	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

func isValidHTTPHeaderName(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	for _, b := range data {
		if b != ' ' && !isHTTPTokenByte(b) {
			return false
		}
	}
	return true
}

func isValidHTTPRequestURI(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	for _, b := range data {
		if b <= 0x20 || b >= 0x7f {
			return false
		}
	}
	return true
}

// Request and header lines accept LF as well as CRLF. Chunk framing
// retains its own strict CRLF requirements.
func readHTTPLine(data []byte, start int) ([]byte, int, bool) {
	end := bytes.IndexByte(data[start:], '\n')
	if end < 0 {
		return nil, 0, false
	}
	end += start
	return bytes.TrimSuffix(data[start:end], []byte{'\r'}), end + 1, true
}

func readHTTPCRLFLine(data []byte, start int) ([]byte, int, bool) {
	for i := start; i+1 < len(data); i++ {
		if data[i] == '\r' && data[i+1] == '\n' {
			return data[start:i], i + 2, true
		}
	}
	return nil, 0, false
}

const httpMaxHeaderSize = 80 * 1024

var httpErrorDescriptions = map[string]string{
	"OK":                     "success",
	"CB_message_begin":       "the on_message_begin callback failed",
	"CB_path":                "the on_path callback failed",
	"CB_query_string":        "the on_query_string callback failed",
	"CB_url":                 "the on_url callback failed",
	"CB_fragment":            "the on_fragment callback failed",
	"CB_header_field":        "the on_header_field callback failed",
	"CB_header_value":        "the on_header_value callback failed",
	"CB_headers_complete":    "the on_headers_complete callback failed",
	"CB_body":                "the on_body callback failed",
	"CB_message_complete":    "the on_message_complete callback failed",
	"INVALID_EOF_STATE":      "stream ended at an unexpected time",
	"HEADER_OVERFLOW":        "too many header bytes seen; overflow detected",
	"CLOSED_CONNECTION":      "data received after completed connection: close message",
	"INVALID_VERSION":        "invalid HTTP version",
	"INVALID_STATUS":         "invalid HTTP status code",
	"INVALID_METHOD":         "invalid HTTP method",
	"INVALID_URL":            "invalid URL",
	"INVALID_HOST":           "invalid host",
	"INVALID_PORT":           "invalid port",
	"INVALID_PATH":           "invalid path",
	"INVALID_QUERY_STRING":   "invalid query string",
	"INVALID_FRAGMENT":       "invalid fragment",
	"LF_EXPECTED":            "LF character expected",
	"INVALID_HEADER_TOKEN":   "invalid character in header",
	"INVALID_CONTENT_LENGTH": "invalid character in content-length header",
	"INVALID_CHUNK_SIZE":     "invalid character in chunk size header",
	"INVALID_CONSTANT":       "invalid constant string",
	"INVALID_INTERNAL_STATE": "encountered unexpected internal state",
	"STRICT":                 "strict mode assertion failed",
	"UNKNOWN":                "an unknown error occurred",
}

func httpErrorDescription(code string) string {
	if desc, ok := httpErrorDescriptions[code]; ok {
		return desc
	}
	return httpErrorDescriptions["UNKNOWN"]
}

func newHTTPErrorValue(code string) types.Value {
	return types.NewMap([][2]types.Value{
		{types.NewStr("error"), types.NewList([]types.Value{
			types.NewStr(code),
			types.NewStr(httpErrorDescription(code)),
		})},
	})
}

func (r *Session) httpMaxBodyBytes() int {
	limit := r.GetMaxStringConcat()
	if limit <= 0 {
		return defaultMaxStringConcat
	}
	return limit
}

type httpHeaderParseState uint8

const (
	httpHeadersIncomplete httpHeaderParseState = iota
	httpHeadersComplete
	httpHeadersInvalid
	httpLengthInvalid
	httpHeadersOverflow
)

type httpHeaderParseResult struct {
	headers       [][2]types.Value
	bodyStart     int
	contentLength int
	chunked       bool
	close         bool
	keepAlive     bool
	upgrade       bool
	state         httpHeaderParseState
}

type httpHeaderEntry struct {
	name  string
	value strings.Builder
}

type httpHeaderParser struct {
	pos        int
	lastLength bool
	entries    []httpHeaderEntry
	result     httpHeaderParseResult
}

func parseHTTPContentLength(previous int, value []byte) (int, bool) {
	n, err := strconv.ParseUint(string(bytes.Trim(value, " \t")), 10, strconv.IntSize-1)
	if err != nil || (previous >= 0 && int(n) != previous) {
		return 0, false
	}
	return int(n), true
}

func (p *httpHeaderParser) parse(data []byte) httpHeaderParseResult {
	if p.result.state == httpHeadersComplete {
		return p.result
	}
	for {
		line, next, ok := readHTTPLine(data, p.pos)
		if !ok {
			if len(data) > httpMaxHeaderSize {
				return httpHeaderParseResult{bodyStart: len(data), state: httpHeadersOverflow}
			}
			partial := bytes.TrimSuffix(data[p.pos:], []byte{'\r'})
			if len(partial) > 0 && partial[0] != ' ' && partial[0] != '\t' {
				name, _, colon := bytes.Cut(partial, []byte{':'})
				if colon && len(name) == 0 {
					return httpHeaderParseResult{bodyStart: len(data), state: httpHeadersInvalid}
				}
				for _, b := range name {
					if b != ' ' && !isHTTPTokenByte(b) {
						return httpHeaderParseResult{bodyStart: len(data), state: httpHeadersInvalid}
					}
				}
			}
			return httpHeaderParseResult{state: httpHeadersIncomplete}
		}
		if next > httpMaxHeaderSize {
			return httpHeaderParseResult{bodyStart: len(data), state: httpHeadersOverflow}
		}
		p.pos = next
		if len(line) == 0 {
			if len(p.entries) > 0 {
				p.result.headers = make([][2]types.Value, len(p.entries))
				for i := range p.entries {
					p.result.headers[i] = [2]types.Value{
						types.NewStr(p.entries[i].name),
						types.NewStr(p.entries[i].value.String()),
					}
				}
				p.entries = nil
			}
			p.result.bodyStart = p.pos
			p.result.state = httpHeadersComplete
			return p.result
		}

		if line[0] == ' ' || line[0] == '\t' {
			if p.lastLength {
				return httpHeaderParseResult{bodyStart: len(data), state: httpHeadersInvalid}
			}
			lastHeader := len(p.entries) - 1
			if lastHeader < 0 {
				return httpHeaderParseResult{bodyStart: p.pos, state: httpHeadersInvalid}
			}
			continued := EncodeRawToBinary(trimHTTPLeadingWhitespace(line))
			p.entries[lastHeader].value.WriteString(continued)
			continue
		}

		colon := bytes.IndexByte(line, ':')
		if colon <= 0 || !isValidHTTPHeaderName(line[:colon]) {
			return httpHeaderParseResult{bodyStart: p.pos, state: httpHeadersInvalid}
		}

		rawName := strings.ToLower(string(line[:colon]))
		rawValue := trimHTTPLeadingWhitespace(line[colon+1:])
		p.lastLength = rawName == "content-length"
		name := EncodeRawToBinary(line[:colon])
		value := EncodeRawToBinary(rawValue)
		p.entries = append(p.entries, httpHeaderEntry{name: name})
		p.entries[len(p.entries)-1].value.WriteString(value)

		switch rawName {
		case "upgrade":
			p.result.upgrade = len(rawValue) != 0 || p.result.upgrade
		case "content-length":
			length, ok := parseHTTPContentLength(p.result.contentLength, rawValue)
			if !ok {
				// Invalid length metadata leaves no reliable boundary in the buffer.
				return httpHeaderParseResult{bodyStart: len(data), state: httpLengthInvalid}
			}
			p.result.contentLength = length
		case "transfer-encoding":
			p.result.chunked = strings.Contains(strings.ToLower(value), "chunked")
		case "connection":
			for token := range strings.SplitSeq(value, ",") {
				switch strings.ToLower(strings.TrimSpace(token)) {
				case "close":
					p.result.close = true
				case "keep-alive":
					p.result.keepAlive = true
				}
			}
		}
	}
}

type httpChunkedParser struct {
	pos          int
	size         uint64
	trailers     bool
	trailerBytes int
	maxBodyBytes int
	body         []byte
}

// parse returns a zero offset for incomplete input. A framing error consumes
// the buffer because subsequent message boundaries are unknown.
func (p *httpChunkedParser) parse(data []byte) (bodyText string, consumed int, framingError string) {
	for {
		if p.trailers {
			trailer, next, ok := readHTTPCRLFLine(data, p.pos)
			if !ok {
				if p.trailerBytes+(len(data)-p.pos) > httpMaxHeaderSize {
					return "", len(data), "HEADER_OVERFLOW"
				}
				return "", 0, ""
			}
			p.trailerBytes += next - p.pos
			if p.trailerBytes > httpMaxHeaderSize {
				return "", len(data), "HEADER_OVERFLOW"
			}
			p.pos = next
			if len(trailer) == 0 {
				encoded := EncodeRawToBinary(p.body)
				if p.maxBodyBytes > 0 && len(encoded) > p.maxBodyBytes {
					return "", len(data), "CB_body"
				}
				return encoded, p.pos, ""
			}
			continue
		}
		if p.size == 0 {
			line, next, complete := readHTTPCRLFLine(data, p.pos)
			if !complete {
				if len(data)-p.pos > httpMaxHeaderSize {
					return "", len(data), "HEADER_OVERFLOW"
				}
				line = data[p.pos:]
			} else if next-p.pos > httpMaxHeaderSize {
				return "", len(data), "HEADER_OVERFLOW"
			}
			sizeText, _, hasExtension := strings.Cut(string(line), ";")
			sizeText = strings.TrimSpace(sizeText)
			size, err := strconv.ParseUint(sizeText, 16, 63)
			if err != nil {
				// Until the size field ends, an empty prefix can gain digits and
				// a partial UTF-8 character can become accepted whitespace.
				if !complete && !hasExtension && (sizeText == "" || !utf8.ValidString(sizeText)) {
					return "", 0, ""
				}
				return "", len(data), "INVALID_CHUNK_SIZE"
			}
			if !complete {
				return "", 0, ""
			}
			if p.maxBodyBytes > 0 && (size > uint64(p.maxBodyBytes) || uint64(len(p.body))+size > uint64(p.maxBodyBytes)) {
				return "", len(data), "CB_body"
			}
			p.pos, p.size = next, size
			if size == 0 {
				p.trailers = true
				continue
			}
		}

		// Compare the size to the available data before converting it to int.
		if p.size > uint64(len(data)-p.pos) {
			return "", 0, ""
		}
		end := p.pos + int(p.size)
		delimiter := data[end : end+min(2, len(data)-end)]
		if !bytes.HasPrefix([]byte("\r\n"), delimiter) {
			return "", len(data), "STRICT"
		}
		if len(delimiter) < 2 {
			return "", 0, ""
		}
		p.body = append(p.body, data[p.pos:end]...)
		p.pos, p.size = end+2, 0
	}
}

// httpMessageParser retains progress into the same unread input prefix between
// appends. Replacing or consuming the prefix invalidates its offsets and data.
type httpMessageParser struct {
	kind    string
	eof     bool
	http10  bool
	fields  [][2]types.Value
	headers httpHeaderParser
	chunks  httpChunkedParser
}

// parseHTTPVersion validates major.minor after the "HTTP/" prefix, matching
// ToastStunt's http_parser.c (major 1..999 with first digit 1..9, minor 0..999).
func parseHTTPVersion(version []byte) bool {
	dot := bytes.IndexByte(version, '.')
	if dot <= 0 || dot >= len(version)-1 {
		return false
	}
	majorBytes := version[:dot]
	minorBytes := version[dot+1:]
	if len(majorBytes) > 3 || len(minorBytes) > 3 {
		return false
	}
	if majorBytes[0] < '1' || majorBytes[0] > '9' {
		return false
	}
	for _, b := range majorBytes[1:] {
		if b < '0' || b > '9' {
			return false
		}
	}
	for _, b := range minorBytes {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}

// A read may be split anywhere, including inside HTTP/ or between CR and
// LF. Reject a prefix only once no continuation can complete the line.
func httpStartPrefixError(kind string, data []byte) string {
	line := bytes.TrimSuffix(bytes.TrimLeft(data, "\r\n"), []byte{'\r'})
	if kind == "request" {
		method, rest, space := bytes.Cut(line, []byte{' '})
		if !validHTTPMethod(method, !space) {
			return "INVALID_METHOD"
		}
		uri, version, space := bytes.Cut(bytes.TrimLeft(rest, " "), []byte{' '})
		if len(uri) != 0 && !isValidHTTPRequestURI(uri) {
			return "INVALID_PATH"
		}
		if !space {
			return ""
		}
		line = bytes.TrimLeft(version, " ")
	}
	const prefix = "HTTP/"
	if !bytes.HasPrefix([]byte(prefix), line[:min(len(line), len(prefix))]) {
		return "INVALID_CONSTANT"
	}
	if len(line) <= len(prefix) {
		return ""
	}
	version, rest, space := bytes.Cut(line[len(prefix):], []byte{' '})
	major, minor, dot := bytes.Cut(version, []byte{'.'})
	if len(major) == 0 || major[0] == '0' || len(major) > 3 || len(minor) > 3 {
		return "INVALID_VERSION"
	}
	for _, part := range [][]byte{major, minor} {
		for _, b := range part {
			if b < '0' || b > '9' {
				return "INVALID_VERSION"
			}
		}
	}
	if space && (!dot || len(minor) == 0 || kind == "request") {
		return "INVALID_VERSION"
	}
	if space {
		status, _, _ := bytes.Cut(bytes.TrimLeft(rest, " "), []byte{' '})
		for i, b := range status {
			if i >= 3 || b < '0' || b > '9' {
				return "INVALID_STATUS"
			}
		}
	}
	return ""
}

func parseHTTPStartLine(kind string, line []byte) ([][2]types.Value, string) {
	if kind == "request" {
		parts := bytes.Fields(line)
		if (len(parts) != 2 && len(parts) != 3) || !validHTTPMethod(parts[0], false) {
			return nil, "INVALID_METHOD"
		}
		if !isValidHTTPRequestURI(parts[1]) {
			return nil, "INVALID_PATH"
		}
		if len(parts) == 3 {
			if !bytes.HasPrefix(parts[2], []byte("HTTP/")) {
				return nil, "INVALID_CONSTANT"
			}
			if !parseHTTPVersion(parts[2][5:]) {
				return nil, "INVALID_VERSION"
			}
		}
		return [][2]types.Value{
			{types.NewStr("method"), types.NewStr(EncodeRawToBinary(parts[0]))},
			{types.NewStr("uri"), types.NewStr(EncodeRawToBinary(parts[1]))},
		}, ""
	}
	if !bytes.HasPrefix(line, []byte("HTTP/")) {
		return nil, "INVALID_CONSTANT"
	}
	parts := bytes.Fields(line)
	if !parseHTTPVersion(parts[0][5:]) {
		return nil, "INVALID_VERSION"
	}
	if len(parts) < 2 {
		return nil, "INVALID_STATUS"
	}
	statusToken := parts[1]
	if len(statusToken) != 3 {
		return nil, "INVALID_STATUS"
	}
	for _, b := range statusToken {
		if b < '0' || b > '9' {
			return nil, "INVALID_STATUS"
		}
	}
	status, _ := strconv.Atoi(string(statusToken))
	return [][2]types.Value{{types.NewStr("status"), types.NewInt(int64(status))}}, ""
}

func (p *httpMessageParser) parse(kind string, data []byte) (types.Value, int, bool) {
	return p.parseWithLimit(kind, data, defaultMaxStringConcat)
}

func (p *httpMessageParser) parseWithLimit(kind string, data []byte, maxBodyBytes int) (types.Value, int, bool) {
	if p.kind != kind {
		*p = httpMessageParser{kind: kind}
	}
	if p.fields == nil {
		start := len(data) - len(bytes.TrimLeft(data, "\r\n"))
		readLine := readHTTPCRLFLine
		if kind == "request" {
			readLine = readHTTPLine
		}
		line, next, ok := readLine(data, start)
		if !ok {
			if len(data) > httpMaxHeaderSize {
				return newHTTPErrorValue("HEADER_OVERFLOW"), len(data), true
			}
			if code := httpStartPrefixError(kind, data); code != "" {
				return newHTTPErrorValue(code), len(data), true
			}
			return types.None, 0, false
		}
		if next > httpMaxHeaderSize {
			return newHTTPErrorValue("HEADER_OVERFLOW"), len(data), true
		}
		fields, errCode := parseHTTPStartLine(kind, line)
		if errCode != "" {
			return newHTTPErrorValue(errCode), next, true
		}
		p.fields = fields
		p.http10 = kind == "response" && bytes.HasPrefix(line, []byte("HTTP/1.0 "))
		p.headers.pos = next
		p.headers.result.contentLength = -1
	}

	header := p.headers.parse(data)
	switch header.state {
	case httpHeadersIncomplete:
		return types.None, 0, false
	case httpHeadersOverflow:
		return newHTTPErrorValue("HEADER_OVERFLOW"), header.bodyStart, true
	case httpHeadersInvalid:
		return newHTTPErrorValue("INVALID_HEADER_TOKEN"), header.bodyStart, true
	case httpLengthInvalid:
		return newHTTPErrorValue("INVALID_CONTENT_LENGTH"), header.bodyStart, true
	}

	consumed := header.bodyStart
	// Toast's http_parser hands off at the header boundary for CONNECT
	// or Upgrade. Any following bytes belong to the next protocol.
	if header.upgrade || (kind == "request" && p.fields[0][1].Str() == "CONNECT") {
		pairs := append(p.fields,
			[2]types.Value{types.NewStr("headers"), types.NewMap(header.headers)},
			[2]types.Value{types.NewStr("upgrade"), types.NewInt(1)})
		return types.NewMap(pairs), consumed, true
	}
	var body string
	if header.chunked {
		if p.chunks.pos == 0 {
			p.chunks.pos = header.bodyStart
			p.chunks.maxBodyBytes = maxBodyBytes
		}
		chunkBody, next, framingError := p.chunks.parse(data)
		if framingError != "" {
			return newHTTPErrorValue(framingError), next, true
		}
		if next == 0 {
			return types.None, 0, false
		}
		body = chunkBody
		consumed = next
	} else if header.contentLength >= 0 || p.readUntilClose(header) {
		length := header.contentLength
		if length < 0 {
			length = len(data) - header.bodyStart
			if !p.eof && (maxBodyBytes <= 0 || length <= maxBodyBytes) {
				return types.None, 0, false
			}
		}
		if maxBodyBytes > 0 && length > maxBodyBytes {
			return newHTTPErrorValue("CB_body"), len(data), true
		}
		if len(data[header.bodyStart:]) < length {
			return types.None, 0, false
		}
		consumed = header.bodyStart + length
		body = EncodeRawToBinary(data[header.bodyStart:consumed])
		if maxBodyBytes > 0 && len(body) > maxBodyBytes {
			return newHTTPErrorValue("CB_body"), consumed, true
		}
	}
	pairs := append(p.fields, [2]types.Value{types.NewStr("headers"), types.NewMap(header.headers)})
	if body != "" {
		pairs = append(pairs, [2]types.Value{types.NewStr("body"), types.NewStr(body)})
	}
	return types.NewMap(pairs), consumed, true
}

// Toast treats an unframed response on a persistent connection as empty.
func (p *httpMessageParser) readUntilClose(header httpHeaderParseResult) bool {
	if p.kind != "response" || !header.close && (!p.http10 || header.keepAlive) {
		return false
	}
	status := p.fields[0][1].Int()
	return status >= 200 && status != 204 && status != 304
}

func takeHTTPMessage(state *httpHeldInput, kind string) (types.Value, bool) {
	return takeHTTPMessageWithLimit(state, kind, defaultMaxStringConcat)
}

func takeHTTPMessageWithLimit(state *httpHeldInput, kind string, maxBodyBytes int) (types.Value, bool) {
	if state.overflowCode != "" {
		code := state.overflowCode
		resetHTTPReadBuffer(state)
		return newHTTPErrorValue(code), true
	}
	if state.invalidCount > 0 {
		state.invalidCount--
		return types.NewInt(0), true
	}
	value, consumed, complete := state.parser.parseWithLimit(kind, state.buffer, maxBodyBytes)
	if complete {
		consumeHTTPBuffer(state, consumed)
	}
	return value, complete
}

func bufferHTTPInput(state *httpHeldInput, line string) {
	bufferHTTPInputWithLimit(state, line, defaultMaxStringConcat)
}

func bufferHTTPInputWithLimit(state *httpHeldInput, line string, maxBodyBytes int) {
	decoded, invalid := decodeBinaryString(line)
	if invalid {
		state.invalidCount++
		return
	}
	if state.overflowCode != "" {
		return
	}
	if maxBodyBytes <= 0 {
		maxBodyBytes = defaultMaxStringConcat
	}
	maxBufferBytes := httpMaxHeaderSize + maxBodyBytes
	if maxBufferBytes < httpMaxHeaderSize {
		maxBufferBytes = math.MaxInt
	}
	if len(decoded) > maxBufferBytes || len(state.buffer) > maxBufferBytes-len(decoded) {
		if state.parser.headers.result.state != httpHeadersComplete {
			state.overflowCode = "HEADER_OVERFLOW"
		} else {
			state.overflowCode = "CB_body"
		}
		state.buffer = nil
		state.bufferCapacity = 0
		state.parser = httpMessageParser{}
		return
	}
	allocated := len(decoded) > cap(state.buffer)-len(state.buffer)
	state.buffer = append(state.buffer, decoded...)
	if allocated || state.bufferCapacity == 0 {
		state.bufferCapacity = cap(state.buffer)
	}
}

func (r *Session) collectHTTPWakeupsLocked(player types.ObjID, connectionID int64, state *httpHeldInput) []httpWake {
	pruneHTTPWaitersLocked(state)
	maxBodyBytes := r.httpMaxBodyBytes()
	wakes := make([]httpWake, 0)
	for len(state.waiters) > 0 {
		waiter := state.waiters[0]
		value, complete := takeHTTPMessageWithLimit(state, waiter.kind, maxBodyBytes)
		if !complete {
			break
		}
		state.waiters[0] = httpReadWaiter{}
		state.waiters = state.waiters[1:]
		wakes = append(wakes, httpWake{task: waiter.task, value: value})
	}

	compactHTTPBuffer(state)
	if !r.heldInputEnabled(connectionID) && len(state.buffer) == 0 && state.invalidCount == 0 && state.overflowCode == "" && len(state.waiters) == 0 {
		delete(r.runtime.heldHTTPInput.byPlayer, player)
	}
	return wakes
}

// FeedHTTPReader gives a line to the read_http() that waits for player's input,
// if there is one. A queue that is not nil keeps its next line until the reader
// that this line completes has run: Toast resumes it at once (tasks.cc
// run_ready_tasks).
func (r *Session) FeedHTTPReader(player types.ObjID, connectionID int64, line string, queue HTTPInputQueue) bool {
	wakes, fed := func() ([]httpWake, bool) {
		stateSet := &r.runtime.heldHTTPInput
		stateSet.mu.Lock()
		defer stateSet.mu.Unlock()

		state := stateSet.byPlayer[player]
		if state == nil {
			return nil, false
		}
		pruneHTTPWaitersLocked(state)
		if len(state.waiters) == 0 {
			return nil, false
		}
		bufferHTTPInputWithLimit(state, line, r.httpMaxBodyBytes())
		return r.collectHTTPWakeupsLocked(player, connectionID, state), true
	}()
	for _, wake := range wakes {
		if queue != nil {
			queue.HoldUntilRun(wake.task)
		}
		wake.task.Resume(wake.value)
	}
	return fed
}

func (r *Session) prepareHTTPRead(player types.ObjID, connectionID int64, kind string, t *taskpkg.State) (types.Value, bool) {
	stateSet := &r.runtime.heldHTTPInput
	stateSet.mu.Lock()
	defer stateSet.mu.Unlock()

	state := r.getOrCreateHeldHTTPInput(player)
	pruneHTTPWaitersLocked(state)
	maxBodyBytes := r.httpMaxBodyBytes()
	if value, complete := takeHTTPMessageWithLimit(state, kind, maxBodyBytes); complete {
		compactHTTPBuffer(state)
		if !r.heldInputEnabled(connectionID) && len(state.buffer) == 0 && len(state.waiters) == 0 && state.invalidCount == 0 && state.overflowCode == "" {
			delete(stateSet.byPlayer, player)
		}
		return value, true
	}

	if t != nil {
		// Input prunes waiters that are not suspended. Keep the input lock
		// across suspension and registration so it cannot observe the gap.
		t.SuspendHTTPRead(player)
		state.waiters = append(state.waiters, httpReadWaiter{task: t, kind: kind})
	}
	return types.None, false
}

func pruneHTTPWaitersLocked(state *httpHeldInput) {
	if len(state.waiters) == 0 {
		return
	}
	kept := state.waiters[:0]
	for index, waiter := range state.waiters {
		if waiter.task == nil {
			continue
		}
		switch waiter.task.GetState() {
		case taskpkg.TaskSuspended:
			kept = append(kept, waiter)
		case taskpkg.TaskKilled:
			// Input can observe the kill before explicit session cleanup.
			// Only the front waiter owns the buffered request.
			if index == 0 {
				resetHTTPReadBuffer(state)
			}
		}
	}
	clear(state.waiters[len(kept):])
	state.waiters = kept
}

func (r *Session) HasPendingHTTPRead(player types.ObjID) bool {
	stateSet := &r.runtime.heldHTTPInput
	stateSet.mu.Lock()
	defer stateSet.mu.Unlock()

	state := stateSet.byPlayer[player]
	if state == nil {
		return false
	}
	pruneHTTPWaitersLocked(state)
	return len(state.waiters) > 0
}

func (r *Session) queueHTTPReader(player types.ObjID) int64 {
	stateSet := &r.runtime.heldHTTPInput
	stateSet.mu.Lock()
	defer stateSet.mu.Unlock()
	if state := stateSet.byPlayer[player]; state != nil {
		for _, waiter := range state.waiters {
			if waiter.task != nil && waiter.task.GetState() == taskpkg.TaskSuspended {
				return waiter.task.ID
			}
		}
	}
	return 0
}

func resetHTTPReadBuffer(state *httpHeldInput) {
	state.buffer = nil
	state.bufferCapacity = 0
	state.invalidCount = 0
	state.overflowCode = ""
	state.parser = httpMessageParser{}
}

func (r *Session) CancelHTTPReadTask(taskID int64) {
	stateSet := &r.runtime.heldHTTPInput
	stateSet.mu.Lock()
	defer stateSet.mu.Unlock()

	for player, state := range stateSet.byPlayer {
		if len(state.waiters) == 0 {
			continue
		}
		killedFront := false
		kept := state.waiters[:0]
		for index, waiter := range state.waiters {
			if waiter.task != nil && waiter.task.ID == taskID {
				if index == 0 {
					killedFront = waiter.task.GetState() == taskpkg.TaskKilled
				}
				continue
			}
			kept = append(kept, waiter)
		}
		clear(state.waiters[len(kept):])
		state.waiters = kept
		// Ordinary cancellation can pass the buffered request to a survivor.
		// A killed front waiter takes its pending request with it.
		if killedFront || len(state.waiters) == 0 {
			resetHTTPReadBuffer(state)
		}
		held := false
		if cm := r.host.ConnManager; cm != nil {
			if conn := cm.GetConnection(player); conn != nil {
				held = r.heldInputEnabled(conn.ConnectionID())
			}
		}
		if !held && len(state.buffer) == 0 && state.invalidCount == 0 && len(state.waiters) == 0 {
			delete(stateSet.byPlayer, player)
		}
	}
}

func (r *Session) ClearAllHeldHTTPInput() {
	state := &r.runtime.heldHTTPInput
	state.mu.Lock()
	defer state.mu.Unlock()
	state.byPlayer = make(map[types.ObjID]*httpHeldInput)
}

func (r *Session) CloseHeldHTTPInput(player types.ObjID) {
	stateSet := &r.runtime.heldHTTPInput
	stateSet.mu.Lock()
	state := stateSet.byPlayer[player]
	if state == nil {
		stateSet.mu.Unlock()
		return
	}
	waiters := append([]httpReadWaiter(nil), state.waiters...)
	delete(stateSet.byPlayer, player)
	stateSet.mu.Unlock()

	// Only the front reader owns the partial message. EOF can finish a
	// close-delimited response, but never a truncated request or framed body.
	for i, waiter := range waiters {
		if waiter.task != nil {
			if i == 0 && waiter.kind == "response" {
				state.parser.eof = true
				if value, complete := takeHTTPMessageWithLimit(state, waiter.kind, r.httpMaxBodyBytes()); complete {
					waiter.task.Resume(value)
					continue
				}
			}
			waiter.task.Resume(types.NewErr(types.E_INVARG))
		}
	}
}

func parseRemoteAddress(remoteAddr string) (string, string) {
	host, port, err := net.SplitHostPort(remoteAddr)
	if err == nil {
		return strings.Trim(host, "[]"), port
	}

	// Fallback for malformed/non-standard addresses.
	if idx := strings.LastIndex(remoteAddr, ":"); idx > 0 {
		return strings.Trim(remoteAddr[:idx], "[]"), remoteAddr[idx+1:]
	}
	return strings.Trim(remoteAddr, "[]"), "0"
}

func listenerDescriptorValue(desc listener.Descriptor) types.Value {
	protocol := listener.NormalizeProtocol(desc.Protocol)
	if protocol == listener.ProtocolTCP || protocol == listener.ProtocolTLS {
		return types.NewInt(desc.Port)
	}

	ipv6 := int64(0)
	if desc.IPv6 {
		ipv6 = 1
	}
	pairs := [][2]types.Value{
		{types.NewStr("protocol"), types.NewStr(string(protocol))},
		{types.NewStr("port"), types.NewInt(desc.Port)},
		{types.NewStr("ipv6"), types.NewInt(ipv6)},
	}
	if desc.Path != "" {
		pairs = append(pairs, [2]types.Value{types.NewStr("path"), types.NewStr(desc.Path)})
	}
	return types.NewMap(pairs)
}

func listenerInfoDescriptor(info listener.Info) listener.Descriptor {
	return listener.Descriptor{
		Protocol: listener.NormalizeProtocol(info.Protocol),
		Port:     info.Port,
		IPv6:     info.IPv6,
		Path:     info.Path,
	}
}

func parseListenerDescriptorValue(value types.Value) (listener.Descriptor, types.ErrorCode) {
	switch value.Type() {
	case types.TYPE_INT:
		if value.Int() < 0 || value.Int() > 65535 {
			return listener.Descriptor{}, types.E_INVARG
		}
		return listener.Descriptor{Protocol: listener.ProtocolTCP, Port: value.Int()}, types.E_NONE
	case types.TYPE_MAP:
		desc := listener.Descriptor{Protocol: listener.ProtocolTCP}
		if protocolValue, ok := value.MapGet(types.NewStr("protocol")); ok {
			if protocolValue.Type() != types.TYPE_STR {
				return listener.Descriptor{}, types.E_TYPE
			}
			desc.Protocol = listener.NormalizeProtocol(listener.Protocol(protocolValue.Str()))
			if !listener.IsSupportedProtocol(desc.Protocol) {
				return listener.Descriptor{}, types.E_INVARG
			}
		}
		portValue, ok := value.MapGet(types.NewStr("port"))
		if !ok {
			return listener.Descriptor{}, types.E_INVARG
		}
		if portValue.Type() != types.TYPE_INT {
			return listener.Descriptor{}, types.E_TYPE
		}
		if portValue.Int() < 0 || portValue.Int() > 65535 {
			return listener.Descriptor{}, types.E_INVARG
		}
		desc.Port = portValue.Int()
		if pathValue, ok := value.MapGet(types.NewStr("path")); ok {
			if pathValue.Type() != types.TYPE_STR {
				return listener.Descriptor{}, types.E_TYPE
			}
			desc.Path = pathValue.Str()
		}
		if ipv6Value, ok := value.MapGet(types.NewStr("ipv6")); ok {
			desc.IPv6 = ipv6Value.Truthy()
		}
		return desc, types.E_NONE
	default:
		return listener.Descriptor{}, types.E_TYPE
	}
}

func listenerDescriptorEqual(left, right listener.Descriptor) bool {
	return listener.NormalizeProtocol(left.Protocol) == listener.NormalizeProtocol(right.Protocol) &&
		left.Port == right.Port &&
		left.IPv6 == right.IPv6 &&
		left.Path == right.Path
}

// notify(player, message [, no_flush [, no_newline]]) -> int
func builtinNotify(ctx *Execution, args []types.Value) types.Result {
	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}

	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	message := args[1].Str()
	if !ctx.IsWizard() && player != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	noFlush := false
	if len(args) >= 3 {
		noFlush = args[2].Truthy()
	}

	conn := resolveLiveConnection(ctx, player)
	if conn == nil {
		// Toast bf_notify: with `!h || h->disconnect_me` nothing is sent and
		// the result is 1 (emergency mode aside), whatever the line is.
		return types.Ok(types.NewInt(1))
	}

	noNewline := len(args) >= 4 && args[3].Truthy()
	if binary, _ := connectionOption(ctx, conn.ConnectionID(), "binary"); binary.Truthy() {
		decoded, invalid := decodeBinaryString(message)
		if invalid {
			return types.Err(types.E_INVARG)
		}
		message = string(decoded)
		noNewline = true
	}
	// Capture framing now: connection options may change before the task's
	// deferred output is published. The MOO no_flush argument only controls
	// admission below. Accepted output is sent at publication even when the
	// recipient is idle.
	note := taskpkg.PendingNotification{Player: player, Message: message, NoNewline: noNewline, CommandDiagnostic: ctx.CommandDiagnostic}
	// Toast enqueue_output (network.cc): with output already queued, a line
	// that would take the queue past max_queued_output first pushes what the
	// peer accepts; if the line still does not fit and no_flush forbids
	// discarding older output, the line is dropped and notify returns 0.
	// Barn writes accepted output synchronously, so nothing remains after the
	// push and the line fits only when it is within max_queued_output.
	if noFlush && queuedOutputLength(ctx, conn, player) != 0 &&
		int64(note.ByteLength()) > ctx.Session.maxQueuedOutputFor(ctx.Context) {
		return types.Ok(types.NewInt(0))
	}
	if ctx != nil && !readTxn(ctx).IsDirect() {
		enqueuePendingEffect(ctx, taskpkg.PendingEffect{
			Kind:         taskpkg.PendingEffectNotification,
			Notification: note,
		})
		return types.Ok(types.NewInt(1))
	}

	trace.Notify(player)
	if err := conn.SendNotification(note); err != nil {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewInt(1))
}

// listeners([find]) -> list of listener maps.
func builtinListeners(ctx *Execution, args []types.Value) types.Result {
	cm := hostOf(ctx).ConnManager
	if cm == nil {
		return types.Ok(types.NewList([]types.Value{}))
	}

	infos := cm.ListenerInfos()
	if len(args) == 1 {
		switch args[0].Type() {
		case types.TYPE_OBJ, types.TYPE_ANON:
			filtered := infos[:0]
			for _, info := range infos {
				if info.Object == args[0].ID() {
					filtered = append(filtered, info)
				}
			}
			infos = filtered
		case types.TYPE_INT:
			filtered := infos[:0]
			for _, info := range infos {
				if info.Port == args[0].Int() {
					filtered = append(filtered, info)
				}
			}
			infos = filtered
		case types.TYPE_MAP:
			desc, errCode := parseListenerDescriptorValue(args[0])
			if errCode != types.E_NONE {
				infos = nil
				break
			}
			filtered := infos[:0]
			for _, info := range infos {
				if listenerDescriptorEqual(listenerInfoDescriptor(info), desc) {
					filtered = append(filtered, info)
				}
			}
			infos = filtered
		default:
			infos = nil
		}
	}

	entries := make([]types.Value, 0, len(infos))
	for _, info := range infos {
		printMessages := int64(0)
		if info.PrintMessages {
			printMessages = 1
		}
		ipv6 := int64(0)
		if info.IPv6 {
			ipv6 = 1
		}
		tls := int64(0)
		if info.TLS {
			tls = 1
		}
		entry := types.NewMap([][2]types.Value{
			{types.NewStr("object"), types.NewObj(info.Object)},
			{types.NewStr("port"), types.NewInt(info.Port)},
			{types.NewStr("protocol"), types.NewStr(string(listener.NormalizeProtocol(info.Protocol)))},
			{types.NewStr("path"), types.NewStr(info.Path)},
			{types.NewStr("print-messages"), types.NewInt(printMessages)},
			{types.NewStr("ipv6"), types.NewInt(ipv6)},
			{types.NewStr("interface"), types.NewStr(info.Interface)},
			{types.NewStr("TLS"), types.NewInt(tls)},
		})
		entries = append(entries, entry)
	}

	return types.Ok(types.NewList(entries))
}

// connected_players([show_all]) -> list.
func builtinConnectedPlayers(ctx *Execution, args []types.Value) types.Result {
	cm := hostOf(ctx).ConnManager
	if cm == nil {
		// No host means no connections: Toast answers {} (emergency mode
		// included), not an error.
		return types.Ok(types.NewList([]types.Value{}))
	}

	showAll := false
	if len(args) == 1 {
		showAll = args[0].Truthy()
	}

	players := connectedPlayers(ctx, cm, showAll)
	elements := make([]types.Value, len(players))
	for i, player := range players {
		elements[i] = types.NewObj(player)
	}
	return types.Ok(types.NewList(elements))
}

// connection_name(player [, method]) -> str.
func builtinConnectionName(ctx *Execution, args []types.Value) types.Result {
	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}

	hasMethod := false
	method := int64(0)
	if len(args) == 2 {
		if args[1].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		method = args[1].Int()
		hasMethod = true
	}
	if !ctx.IsWizard() && player != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	cm := hostOf(ctx).ConnManager
	if cm == nil {
		return types.Err(types.E_INVARG)
	}
	conn := resolveLiveConnection(ctx, player)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}

	host, port := parseRemoteAddress(conn.RemoteAddr())
	name := host
	if resolved := conn.GetResolvedName(); resolved != "" {
		name = resolved
	}

	// Toast bf_connection_name (server.cc): with no method argument, the bare
	// resolved connection name; with method 1, the numeric IP; with ANY other
	// method value, the full legacy string
	// "port <listen-port> from <hostname> [<ip>], port <remote-port>".
	switch {
	case !hasMethod:
		return types.Ok(types.NewStr(name))
	case method == 1:
		return types.Ok(types.NewStr(host))
	default:
		listenPort, ok := conn.ListenerPort()
		if !ok {
			listenPort = int64(cm.GetListenPort())
		}
		return types.Ok(types.NewStr(fmt.Sprintf("port %d from %s [%s], port %s", listenPort, name, host, port)))
	}
}

// boot_player(player) -> int.
func builtinBootPlayer(ctx *Execution, args []types.Value) types.Result {
	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}
	if !ctx.IsWizard() && player != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	// Without a host there is no connection to boot; Toast returns 0 for any
	// object after the permission check (emergency mode included).
	cm := hostOf(ctx).ConnManager
	if cm == nil || resolveConnection(ctx, player) == nil {
		return types.Ok(types.NewInt(0))
	}
	if ctx != nil && !readTxn(ctx).IsDirect() {
		enqueuePendingEffect(ctx, taskpkg.PendingEffect{
			Kind:       taskpkg.PendingEffectBootPlayer,
			BootPlayer: player,
		})
		return types.Ok(types.NewInt(0))
	}
	if err := cm.BootPlayer(player); err != nil {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewInt(0))
}

// switch_player(old_player, new_player [, silent]) -> none.
func builtinSwitchPlayer(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	if !isObjectRef(args[0]) {
		return types.Err(types.E_TYPE)
	}
	if !isObjectRef(args[1]) {
		return types.Err(types.E_TYPE)
	}
	silent := false
	if len(args) == 3 {
		var ok bool
		if silent, ok = flagArg(args[2]); !ok {
			return types.Err(types.E_TYPE)
		}
	}
	cm := hostOf(ctx).ConnManager
	oldPlayer, newPlayer := args[0].ID(), args[1].ID()
	if cm == nil || oldPlayer == newPlayer || resolveLiveConnection(ctx, oldPlayer) == nil {
		return types.Err(types.E_INVARG)
	}
	tx := readTxn(ctx)
	if isUser, err := tx.HasObjectFlag(newPlayer, dbstore.FlagUser); err != types.E_NONE || !isUser {
		return types.Err(types.E_INVARG)
	}
	if !tx.IsDirect() {
		enqueuePendingEffect(ctx, taskpkg.PendingEffect{
			Kind: taskpkg.PendingEffectConnectionSwitch,
			ConnectionSwitch: taskpkg.PendingConnectionSwitch{
				OldPlayer: oldPlayer,
				NewPlayer: newPlayer,
				Silent:    silent,
			},
		})
		return types.Ok(types.NewInt(0))
	}

	if err := cm.SwitchPlayerWithOptions(oldPlayer, newPlayer, silent); err != nil {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewInt(0))
}

// idle_seconds(player) -> int.
func builtinIdleSeconds(ctx *Execution, args []types.Value) types.Result {
	if hostOf(ctx).ConnManager == nil {
		return types.Err(types.E_INVARG)
	}

	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}
	conn := resolveLiveConnection(ctx, player)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}

	idle := conn.IdleSeconds()
	if idle < 0 {
		idle = 0
	}
	return types.Ok(types.NewInt(idle))
}

// connected_seconds(player) -> int.
func builtinConnectedSeconds(ctx *Execution, args []types.Value) types.Result {
	if hostOf(ctx).ConnManager == nil {
		return types.Err(types.E_INVARG)
	}

	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}
	conn := resolveLiveConnection(ctx, player)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}

	if pendingPlayerView(ctx, player).switched {
		// switch_player() restarts the connection's clock.
		return types.Ok(types.NewInt(0))
	}
	seconds := conn.ConnectedSeconds()
	if seconds < 0 {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewInt(seconds))
}

// OpenSSL uses the IANA names for TLS 1.3, and shorter names for older suites.
var opensslSuite = strings.NewReplacer(
	"TLS_RSA_WITH_", "", "TLS_", "", "_WITH_", "-", "AES_", "AES",
	"_CBC_", "-", "CHACHA20_POLY1305_SHA256", "CHACHA20-POLY1305",
	"3DES_EDE_CBC", "DES-CBC3", "RC4_128", "RC4", "_", "-",
)

func connectionTLSInfo(conn Connection) types.Value {
	if socket, ok := conn.(interface{ NegotiatedTLS() (uint16, uint16) }); ok {
		if version, cipher := socket.NegotiatedTLS(); version != 0 {
			suite := tls.CipherSuiteName(cipher)
			if version < tls.VersionTLS13 {
				suite = opensslSuite.Replace(suite)
			}
			name := strings.Replace(tls.VersionName(version), "TLS ", "TLSv", 1)
			name = strings.TrimSuffix(name, ".0")
			return types.NewMap([][2]types.Value{
				{types.NewStr("active"), types.NewInt(1)},
				{types.NewStr("cyphersuite"), types.NewStr(suite)},
				{types.NewStr("version"), types.NewStr(name)},
			})
		}
	}
	return types.NewMap([][2]types.Value{{types.NewStr("active"), types.NewInt(0)}})
}

// connection_info(player) -> map.
func builtinConnectionInfo(ctx *Execution, args []types.Value) types.Result {
	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}
	cm := hostOf(ctx).ConnManager
	if cm == nil {
		return types.Err(types.E_INVARG)
	}
	conn := resolveLiveConnection(ctx, player)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}
	if !ctx.IsWizard() && player != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	info, ok := conn.(outboundConnectionInfo)
	outbound := ok && info.IsOutbound()

	host, portText := parseRemoteAddress(conn.RemoteAddr())
	destPort := int64(0)
	_, _ = fmt.Sscanf(portText, "%d", &destPort)
	sourcePort, listenerPortSet := conn.ListenerPort()
	sourceHost, _ := parseRemoteAddress(conn.LocalAddr())
	if !listenerPortSet {
		sourcePort = int64(cm.GetListenPort())
	}
	if outbound {
		// Toast network_open_connection gives an outbound handle no listen
		// address: source fields are "" and port 0 (network.cc
		// network_open_connection, new_nhandle).
		sourceHost, sourcePort = "", 0
	}

	protocol := "IPv4"
	if strings.Contains(host, ":") {
		protocol = "IPv6"
	}
	outboundInt := int64(0)
	if outbound {
		outboundInt = 1
	}

	result := types.NewMap([][2]types.Value{
		{types.NewStr("source_address"), types.NewStr(sourceHost)},
		{types.NewStr("source_ip"), types.NewStr(sourceHost)},
		{types.NewStr("source_port"), types.NewInt(sourcePort)},
		{types.NewStr("destination_address"), types.NewStr(host)},
		{types.NewStr("destination_ip"), types.NewStr(host)},
		{types.NewStr("destination_port"), types.NewInt(destPort)},
		{types.NewStr("protocol"), types.NewStr(protocol)},
		{types.NewStr("outbound"), types.NewInt(outboundInt)},
		{types.NewStr("TLS"), connectionTLSInfo(conn)},
	})
	return types.Ok(result)
}

// connection_name_lookup(player [, rewrite]) -> str.
func builtinConnectionNameLookup(ctx *Execution, args []types.Value) types.Result {
	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}

	// Toast bf_name_lookup checks permission first, then treats
	// `!h || h->disconnect_me` as E_INVARG.
	if !ctx.IsWizard() && player != ctx.Programmer {
		return types.Err(types.E_PERM)
	}
	cm := hostOf(ctx).ConnManager
	if cm == nil || resolveLiveConnection(ctx, player) == nil {
		return types.Err(types.E_INVARG)
	}

	rewrite := false
	if len(args) == 2 {
		rewrite = args[1].Truthy()
	}

	// Runtime shutdown cancels a lookup that has not answered; Toast's
	// callback discards its result once shutdown is triggered. A task kill
	// does not: Toast's background lookup runs, and rewrites, to completion.
	parent := hostOf(ctx).RuntimeContext
	if parent == nil {
		parent = context.Background()
	}
	lookup := func() types.Result {
		name, err := cm.ConnectionNameLookup(parent, player, rewrite)
		if err != nil {
			// The connection closed after the call was accepted
			// (name_lookup_callback, server.cc).
			return errorMap(types.E_INVARG, "Invalid connection")
		}
		return types.Ok(types.NewStr(name))
	}
	// Toast bf_name_lookup always goes through background_thread(). Threaded,
	// the reverse lookup starts after this slice commits and releases the
	// commit gate, and the task suspends until it answers; inline, a rewrite
	// is an irreversible effect inside the slice.
	if !threadedCallAllowed(ctx) {
		return types.Err(types.E_QUOTA)
	}
	if threadedCall(ctx) {
		return runInBackground(ctx, lookup)
	}
	if rewrite && ctx.Context != nil {
		if !beginIrreversible(ctx, "connection_name_lookup") {
			return abortedAttempt()
		}
		ctx.IrreversibleSideEffect = true
	}
	return lookup()
}

// set_connection_option(conn, option, value) -> int.
func builtinSetConnectionOption(ctx *Execution, args []types.Value) types.Result {
	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}
	// Toast bf_set_connection_option checks permission before the connection.
	if !ctx.IsWizard() && player != ctx.Programmer {
		return types.Err(types.E_PERM)
	}
	conn := resolveLiveConnection(ctx, player)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}

	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	name := strings.ToLower(args[1].Str())
	if !validConnectionOption(name) {
		return types.Err(types.E_INVARG)
	}
	// args may be the elements of the caller's list (set_connection_option(@l)),
	// so a replacement value goes in a local, never back into args.
	value := args[2]
	switch name {
	case "binary", "hold-input", "disable-oob", "client-echo":
		value = boolInt(value.Truthy())
	case "flush-command":
		if value.Type() != types.TYPE_STR || strings.HasPrefix(value.Str(), "\x00") {
			value = types.NewStr("")
		}
	case "intrinsic-commands":
		value, ok = normalizeIntrinsicCommands(value)
		if !ok {
			return types.Err(types.E_INVARG)
		}
	case "keep-alive":
		previous, _ := ctx.Session.getConnectionOption(conn.ConnectionID(), name)
		value, ok = normalizeKeepAlive(previous, value)
		if !ok {
			return types.Err(types.E_INVARG)
		}
		if tcp, ok := conn.(interface {
			SetKeepAliveConfig(net.KeepAliveConfig) error
		}); ok {
			// The kernel error is part of the builtin result. A write-only
			// effect cannot represent it.
			if !beginIrreversible(ctx, "set_connection_option") {
				return abortedAttempt()
			}
			ctx.IrreversibleSideEffect = true
			if err := tcp.SetKeepAliveConfig(KeepAliveConfig(value)); err != nil {
				// A kernel can fail after applying part of a multi-option update.
				_ = tcp.SetKeepAliveConfig(KeepAliveConfig(previous))
				return types.Err(types.E_INVARG)
			}
		}
	}

	if name != "keep-alive" && ctx.StoreTxn != nil && !ctx.StoreTxn.IsDirect() {
		enqueuePendingEffect(ctx, taskpkg.PendingEffect{
			Kind:   taskpkg.PendingEffectConnectionOption,
			Option: &taskpkg.PendingConnectionOption{ID: conn.ConnectionID(), Name: name, Value: value},
			Start:  func() { applyConnectionOption(ctx, conn, player, name, value) },
		})
	} else {
		applyConnectionOption(ctx, conn, player, name, value)
	}
	return types.Ok(types.NewInt(0))
}

func applyConnectionOption(ctx *Execution, conn Connection, player types.ObjID, name string, value types.Value) {
	if name == "hold-input" || name == "disable-oob" {
		defer touchInput(ctx, player, conn.ConnectionID())()
	}
	if !ctx.Session.setConnectionOption(conn.ConnectionID(), conn.Done(), name, value) {
		return
	}
	if queue, ok := hostOf(ctx).InputForcer.(pendingInputQueue); ok && ctx.Task != nil && (name == "hold-input" || name == "disable-oob") {
		queue.AwaitInput(player, conn.ConnectionID(), ctx.Task)
	}
	if name == "binary" {
		if wakeConn, ok := conn.(inputWakeConnection); ok {
			wakeConn.WakeInputReader()
		}
	}
	if name == "client-echo" {
		if telnet, ok := conn.(interface{ SetClientEcho(bool) }); ok {
			telnet.SetClientEcho(value.Truthy())
		}
	}
}

func connectionOption(ctx *Execution, id int64, name string) (types.Value, bool) {
	for i := len(ctx.PendingEffects) - 1; i >= 0; i-- {
		if o := ctx.PendingEffects[i].Option; o != nil && o.ID == id && o.Name == name {
			return o.Value, true
		}
	}
	return ctx.Session.getConnectionOption(id, name)
}

// connection_option(conn, option) -> value.
func builtinConnectionOption(ctx *Execution, args []types.Value) types.Result {
	player, ok := parseConnectionTarget(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}
	conn := resolveLiveConnection(ctx, player)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}
	if !ctx.IsWizard() && player != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	name := strings.ToLower(args[1].Str())
	if !validConnectionOption(name) {
		return types.Err(types.E_INVARG)
	}

	value, ok := connectionOption(ctx, conn.ConnectionID(), name)
	if !ok {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(value)
}

// read_http([type [, connection]]) -> map | E_PERM | E_ARGS | E_TYPE | E_INVARG.
func builtinReadHTTP(ctx *Execution, args []types.Value) types.Result {
	if len(args) == 0 {
		return types.Err(types.E_ARGS)
	}
	if len(args) > 2 {
		return types.Err(types.E_ARGS)
	}

	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	typeStr := args[0].Str()

	// The omitted target denotes the current connection; Player selects that
	// connection but does not grant permission to it.
	connection := ctx.Player
	if len(args) > 1 {
		if !isObjectRef(args[1]) {
			return types.Err(types.E_TYPE)
		}
		connection = args[1].ID()
	}
	source, found := findReadSource(ctx, connection)

	var kind string
	switch {
	case strings.EqualFold(typeStr, "request"):
		kind = "request"
	case strings.EqualFold(typeStr, "response"):
		kind = "response"
	default:
		return types.Err(types.E_INVARG)
	}

	// Permission checks precede live-connection checks (matching ToastStunt
	// bf_read_http -> make_parsing_http_*_task).
	if len(args) > 1 {
		// With explicit connection: require wizard or owner of connection.
		if !ctx.IsWizard() {
			owner, errCode := objectOwnerForRead(ctx, connection)
			if errCode != types.E_NONE || owner != ctx.Programmer {
				return types.Err(types.E_PERM)
			}
		}
	} else {
		// The implicit form is reserved for the wizard task spawned by this
		// connection's most recent input event.
		if !ctx.IsWizard() || ctx.Task == nil || source.lastInputTaskID != ctx.Task.ID {
			return types.Err(types.E_PERM)
		}
	}

	if !found {
		return types.Err(types.E_INVARG)
	}
	mgr := taskManagerOf(ctx)
	if mgr == nil {
		return types.Err(types.E_INVARG)
	}
	t := ctx.Task
	if t == nil {
		return types.Err(types.E_INVARG)
	}

	if !beginReading(ctx, "read_http") {
		return abortedAttempt()
	}
	defer touchInput(ctx, connection, source.connectionID)()
	if source.isOut(ctx) {
		return types.Err(types.E_INVARG)
	}
	ctx.Session.runtime.readerRegistration.Lock()
	defer ctx.Session.runtime.readerRegistration.Unlock()
	if mgr.FindReadingTaskState(connection) != nil || ctx.Session.HasPendingHTTPRead(connection) {
		return types.Err(types.E_INVARG)
	}
	value, complete := ctx.Session.prepareHTTPRead(connection, source.connectionID, kind, t)
	if complete {
		return types.Ok(value)
	}

	return types.Suspend(-1)
}

func networkDescriptors() []Descriptor {
	return []Descriptor{
		function("notify", Ambient, builtinNotify, 2, 4, 1, 2, -1, -1),
		function("listeners", Ambient, builtinListeners, 0, 1, -1).withCapability(config.Network),
		function("connected_players", Ambient, builtinConnectedPlayers, 0, 1, -1).repeatable(),
		function("connection_name", Ambient, builtinConnectionName, 1, 2, 1, 0),
		function("connection_name_lookup", Ambient, builtinConnectionNameLookup, 1, 2, 1, -1).withEffect(ImplementationOwned),
		function("boot_player", Ambient, builtinBootPlayer, 1, 1, 1),
		function("switch_player", Ambient, builtinSwitchPlayer, 2, 3, 1, 1, argFlag),
		function("idle_seconds", Ambient, builtinIdleSeconds, 1, 1, 1),
		function("connected_seconds", Ambient, builtinConnectedSeconds, 1, 1, 1),
		function("connection_info", Ambient, builtinConnectionInfo, 1, 1, 1),
		function("set_connection_option", Ambient, builtinSetConnectionOption, 3, 3, 1, 2, -1).withEffect(ImplementationOwned),
		function("connection_option", Ambient, builtinConnectionOption, 2, 2, -1, -1).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("read_http", Ambient, builtinReadHTTP, 1, 2, 2, 1).withEffect(ImplementationOwned),
	}
}
