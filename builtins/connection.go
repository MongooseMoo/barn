package builtins

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// readSource is the queue that read() and read_http() take player's input from:
// a connection's, or the one of a player without a connection.
type readSource struct {
	player                        types.ObjID
	connectionID, lastInputTaskID int64
	offline                       bool
	closed                        bool // booted by an earlier task and still registered
}

func findReadSource(ctx *Execution, player types.ObjID) (source readSource, found bool) {
	source.player = player
	if conn := resolveConnection(ctx, player); conn != nil {
		source.connectionID = conn.ConnectionID()
		select {
		case <-conn.Done():
			source.closed = true
		default:
		}
		if inputConn, ok := conn.(lastInputTaskConnection); ok {
			source.lastInputTaskID = inputConn.LastInputTaskID()
		}
		return source, true
	}
	info, offline := offlineInput(ctx, player)
	source.lastInputTaskID, source.offline = info.LastInputTaskID, offline && !info.Connected
	return source, offline
}

// isOut reports that no line is left and none will come (tasks.cc is_out_of_input).
func (source readSource) isOut(ctx *Execution) bool {
	queue, _ := hostOf(ctx).InputForcer.(pendingInputQueue)
	return (source.offline || source.closed) && (queue == nil || !queue.HasPendingInput(source.player, source.connectionID))
}

// beginReading makes the attempt final: consuming input or registering a reader
// cannot be replayed on a retry.
func beginReading(ctx *Execution, builtin string) bool {
	if !beginIrreversible(ctx, builtin) {
		return false
	}
	if ctx.Context != nil {
		ctx.IrreversibleSideEffect = true
		// The reader observes force_input, flush_input and option writes that
		// precede it in the same slice. A connection that the slice boots stays
		// its until it ends: Toast's main loop closes it after that.
		boots := holdBackBoots(ctx)
		if len(ctx.PendingEffects) != 0 {
			FlushPendingEffects(ctx)
		}
		ctx.PendingEffects = append(ctx.PendingEffects, boots...)
	}
	return true
}

func builtinRead(ctx *Execution, args []types.Value) types.Result {
	player := ctx.Player
	if len(args) >= 1 {
		if !isObjectRef(args[0]) {
			return types.Err(types.E_TYPE)
		}
		player = args[0].Obj()
		if !ctx.IsWizard() {
			owner, errCode := objectOwnerForRead(ctx, player)
			if errCode != types.E_NONE || owner != ctx.Programmer {
				return types.Err(types.E_PERM)
			}
		}
	} else if !ctx.IsWizard() || ctx.Task == nil {
		return types.Err(types.E_PERM)
	}
	source, found := findReadSource(ctx, player)
	if len(args) == 0 && source.lastInputTaskID != ctx.Task.ID {
		return types.Err(types.E_PERM)
	}
	if !found {
		return types.Err(types.E_INVARG)
	}

	nonblocking := len(args) == 2 && args[1].Truthy()
	t := ctx.Task
	mgr := taskManagerOf(ctx)
	if !nonblocking && (t == nil || mgr == nil) {
		return types.Err(types.E_INVARG)
	}
	if !beginReading(ctx, "read") {
		return abortedAttempt()
	}
	queue, _ := hostOf(ctx).InputForcer.(pendingInputQueue)
	defer touchInput(ctx, player, source.connectionID)()
	if source.isOut(ctx) {
		return types.Err(types.E_INVARG)
	}
	if nonblocking {
		if queue != nil {
			if line, found := queue.ReadPendingInput(player, source.connectionID); found {
				return types.Ok(types.NewStr(line))
			}
		}
		return types.Ok(types.NewInt(0))
	}

	ctx.Session.runtime.readerRegistration.Lock()
	defer ctx.Session.runtime.readerRegistration.Unlock()
	if mgr.FindReadingTaskState(player) != nil || ctx.Session.HasPendingHTTPRead(player) {
		return types.Err(types.E_INVARG)
	}
	// The queue gives a line that already waits to the reader once this slice
	// has ended, past hold-input (tasks.cc make_reading_task, run_ready_tasks).
	t.SetReadingPlayer(player)
	t.SuspendSeconds(-1)

	return types.Suspend(-1)
}

func builtinFlushInput(ctx *Execution, args []types.Value) types.Result {
	if !isObjectRef(args[0]) {
		return types.Err(types.E_TYPE)
	}
	target := args[0]
	if !ctx.IsWizard() && target.ID() != ctx.Programmer {
		return types.Err(types.E_PERM)
	}
	player := target.ID()
	conn := resolveConnection(ctx, player)
	var connectionID int64
	if conn != nil {
		connectionID = conn.ConnectionID()
	}
	report := conn != nil && len(args) == 2 && args[1].Truthy()
	session, diagnostic := ctx.Session, ctx.CommandDiagnostic
	queue, _ := hostOf(ctx).InputForcer.(pendingInputQueue)
	return publishOnCommit(ctx, "flush_input", &task.PendingInput{Player: player, Flush: true}, func() {
		defer touchInput(ctx, player, connectionID)()
		session.FlushHTTPInput(player)
		var lines []string
		if queue != nil {
			lines = queue.FlushPendingInput(player, connectionID)
		}
		if report {
			ReportFlushedInput(lines, func(line string) error {
				return conn.SendNotification(task.PendingNotification{Player: player, Message: line, CommandDiagnostic: diagnostic})
			})
		}
	})
}

func builtinForceInput(ctx *Execution, args []types.Value) types.Result {
	if !isObjectRef(args[0]) {
		return types.Err(types.E_TYPE)
	}
	target := args[0]
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	line := args[1]
	if !ctx.IsWizard() && target.ID() != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	atFront := false
	if len(args) == 3 {
		atFront = args[2].Truthy()
	}

	if forcer := hostOf(ctx).InputForcer; forcer != nil {
		// Create the receipt only for the winning attempt, so a discarded
		// force_input cannot leave the task waiting on an undeliverable line.
		input := &task.PendingInput{Player: target.ID(), Bytes: int64(len(line.Str()))}
		return publishOnCommit(ctx, "force_input", input, func() {
			var connectionID int64
			if conn := resolveConnection(ctx, target.ID()); conn != nil {
				connectionID = conn.ConnectionID()
			}
			defer touchInput(ctx, target.ID(), connectionID)()
			forcer.ForceInput(target.ID(), line.Str(), atFront, inputReceipt(ctx))
		})
	}
	return types.Ok(types.NewInt(0))
}

func inputReceipt(ctx *Execution) func() {
	if ctx.Task == nil {
		return nil
	}
	return ctx.Task.NewInputReceipt()
}

func builtinBufferedOutputLength(ctx *Execution, args []types.Value) types.Result {
	// The no-argument form reports the cached maximum output buffer size.
	target := ctx.Player
	if len(args) == 0 {
		return types.Ok(types.NewInt(ctx.Session.maxQueuedOutputFor(ctx.Context)))
	}
	if len(args) == 1 {
		if !isObjectRef(args[0]) {
			return types.Err(types.E_TYPE)
		}
		target = args[0].Obj()
	}

	conn := resolveConnection(ctx, target)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}
	if !ctx.IsWizard() && target != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	return types.Ok(types.NewInt(int64(queuedOutputLength(ctx, conn, target))))
}

// queuedOutputLength counts the MOO output bytes queued for target: the
// connection's buffer plus this task's deferred notifications to target.
func queuedOutputLength(ctx *Execution, conn Connection, target types.ObjID) int {
	length := conn.BufferedOutputLength()
	if ctx != nil {
		for _, effect := range ctx.PendingEffects {
			if effect.Kind != task.PendingEffectNotification {
				continue
			}
			note := effect.Notification
			if note.Player == target {
				length += note.ByteLength()
			}
		}
	}
	return length
}

func builtinConnectionOptions(ctx *Execution, args []types.Value) types.Result {
	if !isObjectRef(args[0]) {
		return types.Err(types.E_TYPE)
	}
	target := args[0].Obj()
	conn := resolveLiveConnection(ctx, target)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}
	if !ctx.IsWizard() && target != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	if len(args) == 2 {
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

	options := ctx.Session.getConnectionOptions(conn.ConnectionID())
	for _, effect := range ctx.PendingEffects {
		if o := effect.Option; o != nil && o.ID == conn.ConnectionID() {
			options[o.Name] = o.Value
		}
	}
	pairs := make([]types.Value, 0, len(connectionOptionNames))
	for _, name := range connectionOptionNames {
		pairs = append(pairs, types.NewList([]types.Value{
			types.NewStr(name),
			options[name],
		}))
	}
	return types.Ok(types.NewList(pairs))
}

func builtinOutputDelimiters(ctx *Execution, args []types.Value) types.Result {
	if !isObjectRef(args[0]) {
		return types.Err(types.E_TYPE)
	}
	target := args[0].Obj()
	if !ctx.IsWizard() && target != ctx.Programmer {
		return types.Err(types.E_PERM)
	}

	conn := resolveConnection(ctx, target)
	if conn == nil {
		return types.Err(types.E_INVARG)
	}

	return types.Ok(types.NewList([]types.Value{
		types.NewStr(conn.GetOutputPrefix()),
		types.NewStr(conn.GetOutputSuffix()),
	}))
}

// tlsPathMessage returns Toast's message for listen() options whose certificate
// or key path is not a string, the key's when both are wrong.
func tlsPathMessage(args []types.Value) string {
	if len(args) < 3 || args[2].Type() != types.TYPE_MAP {
		return ""
	}
	message := ""
	for _, pair := range args[2].Pairs() {
		if pair[0].Type() != types.TYPE_STR || pair[1].Type() == types.TYPE_STR {
			continue
		}
		switch strings.ToLower(pair[0].Str()) {
		case "certificate":
			if message == "" {
				message = "Certificate path should be a string"
			}
		case "key":
			message = "Private key path should be a string"
		}
	}
	return message
}

func builtinListen(ctx *Execution, args []types.Value) types.Result {
	// The listener keeps the object and hands it to every connection's hooks.
	// Marked before any check: a refused call loses nothing by it.
	escapeFinalizers(ctx, args...)
	// Toast reads the certificate and key paths before it looks at permission.
	if message := tlsPathMessage(args); message != "" {
		return types.Raise(types.NewErr(types.E_INVARG), message, types.NewInt(0))
	}
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	cm := hostOf(ctx).ConnManager
	if cm == nil {
		return types.Err(types.E_INVARG)
	}
	if len(args) < 2 || len(args) > 3 {
		return types.Err(types.E_ARGS)
	}
	if !isObjectRef(args[0]) {
		return types.Err(types.E_TYPE)
	}
	if args[1].Type() != types.TYPE_INT {
		return types.Err(types.E_TYPE)
	}
	port := args[1].Int()
	// Toast reports a failed service lookup for a negative port as E_QUOTA.
	if port < 0 {
		return types.Err(types.E_QUOTA)
	}
	// Deliberate difference from Toast on Linux: never wrap a service
	// number to 16 bits and listen on a port the caller did not request.
	if port > 65535 {
		return types.Err(types.E_INVARG)
	}

	spec := listener.Spec{
		Protocol: listener.ProtocolTCP,
		Object:   args[0].Obj(),
		Port:     port,
	}
	// Toast (server.cc bf_listen) looks option keys up without regard to case.
	useTLS := false
	iface := types.None
	if len(args) >= 3 {
		if args[2].Type() != types.TYPE_MAP {
			return types.Err(types.E_TYPE)
		}
		for _, pair := range args[2].Pairs() {
			if pair[0].Type() != types.TYPE_STR {
				continue
			}
			switch strings.ToLower(pair[0].Str()) {
			case "tls":
				useTLS = pair[1].Truthy()
			case "print-messages":
				spec.PrintMessages = pair[1].Truthy()
			case "ipv6":
				spec.IPv6 = pair[1].Truthy()
			case "protocol":
				if pair[1].Type() != types.TYPE_STR {
					return types.Err(types.E_TYPE)
				}
				spec.Protocol = listener.NormalizeProtocol(listener.Protocol(pair[1].Str()))
				if !listener.IsSupportedProtocol(spec.Protocol) {
					return types.Err(types.E_INVARG)
				}
			case "interface":
				iface = pair[1]
			case "path":
				if pair[1].Type() != types.TYPE_STR {
					return types.Err(types.E_TYPE)
				}
				spec.Path = pair[1].Str()
			case "certificate":
				spec.TLSCertificatePath = pair[1].Str()
			case "key":
				spec.TLSKeyPath = pair[1].Str()
			}
		}
	}
	if spec.Protocol == listener.ProtocolTCP {
		if useTLS {
			spec.Protocol = listener.ProtocolTLS
		} else {
			// Toast uses certificate and key only on a TLS listener.
			spec.TLSCertificatePath = ""
			spec.TLSKeyPath = ""
		}
	}

	if iface.Type() == types.TYPE_STR {
		spec.Interface = iface.Str()
		if spec.Interface == "" && (spec.Protocol == listener.ProtocolTCP || spec.Protocol == listener.ProtocolTLS) {
			return types.Err(types.E_QUOTA)
		}
	} else if iface != types.None && (spec.Protocol == listener.ProtocolWebSocket || spec.Protocol == listener.ProtocolSecureWebSocket) {
		return types.Err(types.E_TYPE)
	}
	if !validForRead(ctx, spec.Object) {
		return types.Err(types.E_INVARG)
	}
	if !beginIrreversible(ctx, "listen") {
		return abortedAttempt()
	}
	ctx.IrreversibleSideEffect = true
	desc, err := cm.AddListener(spec)
	if err != nil {
		var socketError *net.OpError
		if errors.As(err, &socketError) && socketError.Op == "listen" {
			// Go's Windows Errno permission match omits Winsock WSAEACCES.
			const winsockAccessDenied = syscall.Errno(10013)
			if errors.Is(err, os.ErrPermission) || runtime.GOOS == "windows" && errors.Is(err, winsockAccessDenied) {
				return types.Err(types.E_PERM)
			}
			return types.Err(types.E_QUOTA)
		}
		return types.Err(types.E_INVARG)
	}
	return types.Ok(listenerDescriptorValue(desc))
}

func builtinUnlisten(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	cm := hostOf(ctx).ConnManager
	if cm == nil {
		return types.Err(types.E_INVARG)
	}
	if len(args) < 1 || len(args) > 2 {
		return types.Err(types.E_ARGS)
	}
	desc, errCode := parseListenerDescriptorValue(args[0])
	if errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}
	if len(args) == 2 {
		desc.IPv6 = args[1].Truthy()
	}
	if args[0].Type() == types.TYPE_INT {
		// A numeric descriptor names either TCP transport in this family.
		for _, info := range cm.ListenerInfos() {
			if info.Port == desc.Port && info.IPv6 == desc.IPv6 && info.Protocol == listener.ProtocolTLS {
				desc.Protocol = listener.ProtocolTLS
				break
			}
		}
	}
	if err := cm.RemoveListener(desc); err != nil {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewInt(0))
}

func builtinOpenNetworkConnection(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if len(args) < 2 || len(args) > 3 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	if args[1].Type() != types.TYPE_INT {
		return types.Err(types.E_TYPE)
	}
	port := args[1].Int()
	request := OutboundConnection{Host: args[0].Str(), Port: port, Policy: ctx.RuntimeOptions.OutboundAllowlist}
	// Toast (server.cc bf_open_network_connection) reads the option keys
	// without regard to case, before it checks that outbound connections are
	// enabled. "tls_verify" is read there but never used, so it is not read
	// here.
	if len(args) == 3 {
		var listenerValue types.Value
		for _, pair := range args[2].Pairs() {
			if pair[0].Type() != types.TYPE_STR {
				continue
			}
			switch strings.ToLower(pair[0].Str()) {
			case "tls":
				request.TLS = pair[1].Truthy()
			case "ipv6":
				request.IPv6 = pair[1].Truthy()
			case "listener":
				listenerValue = pair[1]
				request.HasListener = true
			}
		}
		if request.HasListener {
			if listenerValue.Type() != types.TYPE_OBJ {
				return types.Result{
					Flow:  types.FlowException,
					Error: types.E_TYPE,
					Val:   types.NewList([]types.Value{types.NewErr(types.E_TYPE), types.NewStr("listener should be an object"), listenerValue}),
				}
			}
			request.Listener = listenerValue.Obj()
		}
	}
	if !ctx.RuntimeOptions.OutboundNetwork {
		return outboundDisabled()
	}
	// getaddrinfo takes a negative port for an unknown service name.
	if port < 0 {
		return types.Raise(types.NewErr(types.E_INVARG), "getaddrinfo error", types.NewStr("Servname not supported for ai_socktype"))
	}
	// Deliberate difference from Toast, as in listen(): a port above 65535 is
	// refused, not wrapped to 16 bits.
	if port > 65535 {
		return types.Err(types.E_INVARG)
	}
	cm := hostOf(ctx).ConnManager
	if cm == nil {
		return types.Err(types.E_INVARG)
	}
	request.Timeout = outboundConnectTimeout(ctx)
	parent := hostOf(ctx).RuntimeContext
	if parent == nil {
		parent = context.Background()
	}
	dialCtx, cancel := context.WithCancel(parent)
	defer cancel()
	if ctx.Task != nil {
		killCtx := ctx.Task.KillContext()
		stop := context.AfterFunc(killCtx, cancel)
		defer stop()
		if killCtx.Err() != nil {
			cancel()
		}
	}
	conn, err := cm.OpenNetworkConnection(dialCtx, request)
	if errors.Is(err, config.ErrOutboundDestination) {
		// Issue #416: the operator's destination policy refused the resolved
		// address. Raise E_PERM, as when outbound networking is off.
		slog.Warn("outbound destination refused", slog.String("builtin", "open_network_connection"),
			slog.String("destination", net.JoinHostPort(request.Host, strconv.FormatInt(request.Port, 10))),
			slog.Int64("programmer", int64(ctx.Programmer)), slog.String("err", err.Error()))
		return types.Err(types.E_PERM)
	}
	var handshakeErr *TLSHandshakeError
	if errors.As(err, &handshakeErr) {
		// network.cc open_connection: make_raise_pack(E_INVARG,
		// "TLS connection failed", tls_error_msg).
		return types.Result{
			Flow:  types.FlowException,
			Error: types.E_INVARG,
			Val:   types.NewList([]types.Value{types.NewErr(types.E_INVARG), types.NewStr("TLS connection failed"), types.NewStr(handshakeErr.Detail)}),
		}
	}
	var lookupErr *HostLookupError
	if errors.As(err, &lookupErr) {
		// network.cc open_connection: make_raise_pack(E_INVARG,
		// "getaddrinfo error", gai_strerror(rv)).
		return types.Result{
			Flow:  types.FlowException,
			Error: types.E_INVARG,
			Val:   types.NewList([]types.Value{types.NewErr(types.E_INVARG), types.NewStr("getaddrinfo error"), types.NewStr(lookupErr.Detail)}),
		}
	}
	if err != nil {
		// network.cc open_connection: "Connection failure" with strerror(errno),
		// E_INVARG for the failures it lists and E_QUOTA for any other.
		code := types.E_INVARG
		detail := err.Error()
		var errno syscall.Errno
		if errors.As(err, &errno) {
			detail = errno.Error()
			if !expectedConnectError(errno) {
				code = types.E_QUOTA
			}
		} else if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			detail = syscall.ETIMEDOUT.Error()
		}
		return types.Raise(types.NewErr(code), "Connection failure", types.NewStr(detail))
	}
	return types.Ok(types.NewObj(conn))
}

// outboundDisabled is the error of every builtin that needs the outbound
// network when the server runs without it.
func outboundDisabled() types.Result {
	return types.Raise(types.NewErr(types.E_PERM), "Outbound network connections are disabled.", types.NewInt(0))
}

// expectedConnectError reports whether Toast's open_connection counts errno as
// a bad destination. Windows sockets have their own numbers for the same errors.
func expectedConnectError(errno syscall.Errno) bool {
	if runtime.GOOS == "windows" {
		const addressNotAvailable, networkUnreachable, timedOut, refused = 10049, 10051, 10060, 10061
		switch errno {
		case addressNotAvailable, networkUnreachable, timedOut, refused:
			return true
		}
	}
	switch errno {
	case syscall.EADDRNOTAVAIL, syscall.ECONNREFUSED, syscall.ENETUNREACH, syscall.ETIMEDOUT:
		return true
	}
	return false
}

// Bound the connect and handshake budget before converting the MOO integer to
// a duration. Invalid or missing settings use Toast's five-second default.
func outboundConnectTimeout(ctx *Execution) time.Duration {
	const defaultSeconds, maxSeconds = 5, 300
	seconds := serverInt64OptionIn(readTxn(ctx), "outbound_connect_timeout", defaultSeconds)
	if seconds <= 0 {
		seconds = defaultSeconds
	}
	return time.Duration(min(seconds, maxSeconds)) * time.Second
}

func connectionDescriptors() []Descriptor {
	return []Descriptor{
		function("listen", Ambient, builtinListen, 2, 3, 1, -1, 10).withEffect(ImplementationOwned).withCapability(config.Network),
		function("unlisten", Ambient, builtinUnlisten, 1, 2, -1, -1).withEffect(Irreversible).withCapability(config.Network),
		function("connection_options", Ambient, builtinConnectionOptions, 1, 2, 1, 2),
		function("open_network_connection", Ambient, builtinOpenNetworkConnection, 2, 3, 2, 0, 10).withEffect(Irreversible).withCapability(config.Network),
		function("flush_input", Ambient, builtinFlushInput, 1, 2, 1, -1).withEffect(Transactional),
		function("force_input", Ambient, builtinForceInput, 2, 3, 1, 2, -1).withEffect(Transactional),
		function("read", Ambient, builtinRead, 0, 2, 1, -1).withEffect(ImplementationOwned),
		function("buffered_output_length", Ambient, builtinBufferedOutputLength, 0, 1, 1).repeatable(),
		function("output_delimiters", Ambient, builtinOutputDelimiters, 1, 1, 1),
	}
}
