package server

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	movablews "github.com/MongooseMoo/turnover/websocket"
)

type listenerRecord struct {
	spec           listener.Spec // as given, for another process
	primary        bool
	listener       net.Listener
	object         types.ObjID
	descriptorPort int64
	boundPort      int64
	protocol       listener.Protocol
	path           string
	telnetFraming  bool
	originPatterns []string
	printMessages  bool
	ipv6           bool
	iface          string
	tls            bool
	tlsConfig      *tls.Config
	httpServer     *http.Server
	accepting      bool
	done           chan struct{}
	serial         int64 // registration order
}

type listenerKey struct {
	protocol listener.Protocol
	port     int64
	ipv6     bool
	path     string
}

// ConnectionManager manages all active connections
type ConnectionManager struct {
	connections                 map[int64]*Connection
	playerConns                 map[types.ObjID]*Connection // Map player to active connection
	nextConnID                  int64
	mu                          sync.RWMutex
	connectionWG                sync.WaitGroup
	connectionSetupWG           sync.WaitGroup
	shutdownOnce                sync.Once
	connectionHandler           func(*Connection)
	connectionEventHandler      func(command.InputEvent)
	optionStore                 *dbstore.Store
	initializeConnectionOptions func(int64)
	playerConnected             func(types.ObjID) // a connection has become the player's
	listeners                   map[listenerKey]*listenerRecord
	listenerSerial              int64
	setupConns                  map[net.Conn]struct{}
	settingUp                   int // accepted sockets whose handshake is under way
	metrics                     interface{ ConnectionAccepted(metrics.Protocol) }
	// outboundTLSRoots verifies outbound TLS servers; nil means the system
	// roots. Tests set it to trust a generated certificate.
	outboundTLSRoots  *x509.CertPool
	pendingDials      map[*pendingDial]struct{}
	closing           bool
	listenPort        int
	loopbackListeners bool
	connectTimeout    time.Duration
	// websocketCompression is what WebSocket listeners accept of a client's
	// permessage-deflate offer (WEBSOCKET_COMPRESSION).
	websocketCompression websocket.CompressionMode
}

// NewConnectionManager creates a new connection manager
func NewConnectionManager(port int) *ConnectionManager {
	return &ConnectionManager{
		connections:    make(map[int64]*Connection),
		playerConns:    make(map[types.ObjID]*Connection),
		listeners:      make(map[listenerKey]*listenerRecord),
		setupConns:     make(map[net.Conn]struct{}),
		pendingDials:   make(map[*pendingDial]struct{}),
		nextConnID:     2, // Start at 2 so first connection is -2 (not -1 which is NOTHING)
		listenPort:     port,
		connectTimeout: 5 * time.Minute,
	}
}

func (cm *ConnectionManager) setConnectionHandler(handler func(*Connection)) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.connectionHandler = handler
}

// GetListenPort returns the port the server is listening on
func (cm *ConnectionManager) GetListenPort() int {
	return cm.listenPort
}

// BindListeners creates startup-owned listener sockets without accepting
// connections yet.
func (cm *ConnectionManager) BindListeners(specs []listener.Spec) error {
	if len(specs) == 0 {
		return fmt.Errorf("no listeners configured")
	}

	originalPort := cm.listenPort
	bound := make([]listener.Descriptor, 0, len(specs))
	for i, spec := range specs {
		desc, err := cm.addListener(spec, true)
		if err != nil {
			for _, boundDesc := range bound {
				key := listenerKeyFromDescriptor(boundDesc)
				cm.mu.Lock()
				record := cm.listeners[key]
				if record != nil {
					delete(cm.listeners, key)
				}
				cm.mu.Unlock()
				if record != nil {
					if record.httpServer != nil {
						_ = record.httpServer.Close()
					}
					_ = record.listener.Close()
				}
			}
			cm.listenPort = originalPort
			return err
		}
		bound = append(bound, desc)
		if i == 0 {
			cm.listenPort = int(desc.Port)
		}
	}
	return nil
}

// StartAccepting begins accept loops for all bound listeners that are not
// already accepting.
func (cm *ConnectionManager) StartAccepting() {
	cm.mu.Lock()
	records := make([]*listenerRecord, 0, len(cm.listeners))
	for _, record := range cm.listeners {
		if record.accepting {
			continue
		}
		record.accepting = true
		records = append(records, record)
	}
	cm.mu.Unlock()

	for _, record := range records {
		go func(record *listenerRecord) {
			defer close(record.done)
			if record.httpServer != nil {
				cm.serveWebSocketListener(record)
				return
			}
			cm.acceptConnections(record)
		}(record)
	}
}

// CloseListeners closes listener admission and every remaining bound listener.
func (cm *ConnectionManager) CloseListeners() {
	cm.mu.Lock()
	cm.closing = true
	type listenerToClose struct {
		record *listenerRecord
		wait   bool
	}
	records := make([]listenerToClose, 0, len(cm.listeners))
	for key, record := range cm.listeners {
		records = append(records, listenerToClose{
			record: record,
			wait:   record.accepting,
		})
		delete(cm.listeners, key)
	}
	cm.mu.Unlock()

	for _, item := range records {
		if item.record.httpServer != nil {
			_ = item.record.httpServer.Close()
		}
		// Before Serve starts, http.Server does not yet own this socket.
		_ = item.record.listener.Close()
	}
	for _, item := range records {
		if item.wait {
			<-item.record.done
		}
	}
}

const shutdownBannerTimeout = time.Second

// CloseConnections gives all shutdown banners one shared best-effort lifetime,
// closes transports, and joins their writers and connection handlers. Concurrent
// or repeated calls wait for the same shutdown; the first message wins. Normal
// disconnect processing remains responsible for removing manager entries.
func (cm *ConnectionManager) CloseConnections(message string) {
	cm.shutdownOnce.Do(func() { cm.closeConnections(message) })
}

func (cm *ConnectionManager) closeConnections(message string) {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownBannerTimeout)
	defer cancel()

	cm.mu.Lock()
	cm.closing = true
	pendingDials := cm.pendingDials
	cm.pendingDials = nil
	setupConns := make([]net.Conn, 0, len(cm.setupConns))
	for conn := range cm.setupConns {
		setupConns = append(setupConns, conn)
	}
	cm.mu.Unlock()

	for dial := range pendingDials {
		dial.cancel()
	}
	for _, conn := range setupConns {
		_ = conn.Close()
	}
	cm.connectionSetupWG.Wait()

	cm.mu.Lock()
	connections := make([]*Connection, 0, len(cm.connections))
	for _, conn := range cm.connections {
		connections = append(connections, conn)
	}
	cm.mu.Unlock()

	line := fmt.Sprintf("*** Shutting down: %s ***", message)
	var outputWG sync.WaitGroup
	for _, conn := range connections {
		outputWG.Add(1)
		go func() {
			defer outputWG.Done()
			sent := make(chan struct{})
			go func() {
				if ctx.Err() == nil {
					_ = conn.Send(line)
				}
				close(sent)
			}()
			select {
			case <-sent:
			case <-ctx.Done():
			}
			// Close interrupts a stalled writer, including one queued behind an
			// existing output operation. Join it rather than abandoning it.
			_ = conn.closeForShutdown()
			<-sent
		}()
	}
	outputWG.Wait()
	cm.connectionWG.Wait()

	// An input queue that never started drops disconnect events at shutdown.
	// All transports and their handlers have exited, so retire any remaining
	// records before a caller can observe a closed connection through the manager.
	cm.mu.Lock()
	for _, conn := range cm.connections {
		cm.recordConnectionLocked(conn, true)
	}
	clear(cm.connections)
	clear(cm.playerConns)
	cm.mu.Unlock()
}

func (cm *ConnectionManager) registerListener(socket net.Listener, spec listener.Spec, primary bool, tlsConfig *tls.Config) (listener.Descriptor, error) {
	boundPort, ipv6, err := parseListenerPort(socket.Addr())
	if err != nil {
		_ = socket.Close()
		return listener.Descriptor{}, err
	}

	spec.Protocol = listener.NormalizeProtocol(spec.Protocol)
	// Runtime listeners are addressed by the MOO-requested descriptor, including
	// descriptor 0. Startup-owned port-0 listeners expose the bound OS port so
	// callers can discover and connect to the server selected ephemeral port.
	descriptorPort := spec.Port
	if primary && descriptorPort == 0 {
		descriptorPort = boundPort
	}
	desc := listener.Descriptor{
		Protocol: spec.Protocol,
		Port:     descriptorPort,
		IPv6:     ipv6,
		Path:     canonicalListenerPath(spec.Protocol, spec.Path),
	}
	key := listenerKeyFromDescriptor(desc)
	record := &listenerRecord{
		spec:           spec,
		primary:        primary,
		listener:       socket,
		object:         spec.Object,
		descriptorPort: descriptorPort,
		boundPort:      boundPort,
		protocol:       desc.Protocol,
		path:           desc.Path,
		originPatterns: slices.Clone(spec.OriginPatterns),
		telnetFraming:  spec.WebSocketTelnet,
		printMessages:  primary || spec.PrintMessages,
		ipv6:           ipv6,
		iface:          spec.Interface,
		tls:            spec.Protocol == listener.ProtocolTLS || spec.Protocol == listener.ProtocolSecureWebSocket,
		tlsConfig:      tlsConfig,
		done:           make(chan struct{}),
	}
	if desc.Protocol == listener.ProtocolWebSocket || desc.Protocol == listener.ProtocolSecureWebSocket {
		record.httpServer = &http.Server{
			ReadHeaderTimeout: listener.HTTPReadHeaderTimeout,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cm.handleWebSocketRequest(record, w, r)
			}),
		}
	}

	cm.mu.Lock()
	if cm.closing {
		cm.mu.Unlock()
		_ = socket.Close()
		return listener.Descriptor{}, fmt.Errorf("server shutting down")
	}
	if _, exists := cm.listeners[key]; exists {
		cm.mu.Unlock()
		_ = socket.Close()
		return listener.Descriptor{}, duplicateListenerError(desc)
	}
	cm.listenerSerial++
	record.serial = cm.listenerSerial
	cm.listeners[key] = record
	cm.mu.Unlock()

	slog.Info("listening",
		slog.String("protocol", string(spec.Protocol)),
		slog.Int64("port", boundPort),
		slog.Int64("descriptor_port", descriptorPort),
		slog.Int64("this", int64(spec.Object)),
		slog.Bool("primary", primary))

	return desc, nil
}

// acceptConnections accepts incoming connections
func (cm *ConnectionManager) acceptConnections(record *listenerRecord) {
	var retryDelay time.Duration
	for {
		socket, err := record.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if retryDelay == 0 {
				retryDelay = 5 * time.Millisecond
			} else {
				retryDelay *= 2
			}
			if max := time.Second; retryDelay > max {
				retryDelay = max
			}
			slog.Warn("accept error; retrying", slog.Any("err", err), slog.Duration("retry_delay", retryDelay))
			time.Sleep(retryDelay)
			continue
		}
		retryDelay = 0

		cm.mu.Lock()
		if cm.closing {
			cm.mu.Unlock()
			_ = socket.Close()
			continue
		}
		cm.connectionSetupWG.Add(1)
		cm.settingUp++
		cm.setupConns[socket] = struct{}{}
		cm.recordAccepted(record.protocol)
		cm.mu.Unlock()

		go func() {
			defer cm.connectionSetupWG.Done()
			defer func() {
				cm.mu.Lock()
				delete(cm.setupConns, socket)
				cm.settingUp--
				cm.mu.Unlock()
			}()
			cm.handleNewConnection(record, socket)
		}()
	}
}

// handleNewConnection handles a new TCP connection
func (cm *ConnectionManager) handleNewConnection(record *listenerRecord, socket net.Conn) {
	accepted := socket
	if record.tlsConfig != nil {
		_ = socket.SetDeadline(time.Now().Add(cm.connectTimeout))
		tlsSocket, err := acceptTLS(socket, record.tlsConfig)
		if err != nil {
			slog.Warn("tls handshake error", slog.String("addr", socket.RemoteAddr().String()), slog.Any("err", err))
			_ = socket.Close()
			return
		}
		_ = tlsSocket.SetDeadline(time.Time{})
		socket = tlsSocket
	}

	transport := NewTCPTransport(socket)
	conn := cm.newConnectionFromTransport(transport, record, socket.LocalAddr(), accepted)

	slog.Info("new connection", slog.String("addr", conn.RemoteAddr()), slog.Int64("conn_id", conn.ID))

	cm.connectionWG.Add(1)
	go cm.handleConnection(conn)
}

func (cm *ConnectionManager) serveWebSocketListener(record *listenerRecord) {
	err := record.httpServer.Serve(record.listener)
	if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
		slog.Warn("websocket listener error", slog.Any("err", err))
	}
}

func (cm *ConnectionManager) handleWebSocketRequest(record *listenerRecord, w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != record.path {
		http.NotFound(w, r)
		return
	}
	if !isWebSocketUpgrade(r) {
		w.Header().Set("Upgrade", "websocket")
		http.Error(w, "WebSocket upgrade required", http.StatusUpgradeRequired)
		return
	}

	cm.mu.Lock()
	if cm.closing {
		cm.mu.Unlock()
		http.Error(w, "server shutting down", http.StatusServiceUnavailable)
		return
	}
	cm.connectionSetupWG.Add(1)
	cm.settingUp++
	cm.mu.Unlock()
	defer func() {
		cm.mu.Lock()
		cm.settingUp--
		cm.mu.Unlock()
		cm.connectionSetupWG.Done()
	}()

	wsConn, err := movablews.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: record.originPatterns, CompressionMode: cm.websocketCompression,
	})
	if err != nil {
		slog.Warn("websocket upgrade error", slog.String("addr", r.RemoteAddr),
			slog.String("origin", r.Header.Get("Origin")), slog.String("host", r.Host), slog.Any("err", err))
		return
	}
	wsConn.SetReadLimit(webSocketMessageLimit)
	localAddr, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	var transport Transport
	if record.telnetFraming {
		transport = newWebSocketTelnetTransport(wsConn, localAddr, textAddr(r.RemoteAddr))
	} else {
		transport = NewWebSocketTransport(wsConn, r.RemoteAddr)
	}
	conn := cm.newConnectionFromTransport(transport, record, localAddr, nil)

	slog.Info("new connection", slog.String("protocol", string(record.protocol)), slog.String("addr", conn.RemoteAddr()), slog.Int64("conn_id", conn.ID))

	cm.connectionWG.Add(1)
	go cm.handleConnection(conn)
}

func (cm *ConnectionManager) handleConnection(conn *Connection) {
	defer cm.connectionWG.Done()

	cm.mu.Lock()
	handler := cm.connectionHandler
	cm.mu.Unlock()
	if handler == nil {
		_ = conn.Close()
		return
	}
	handler(conn)
}

// NewConnectionFromTransport creates a connection from any transport (for testing)
func (cm *ConnectionManager) NewConnectionFromTransport(transport Transport) *Connection {
	return cm.newConnectionFromTransport(transport, nil, nil, nil)
}

// newConnectionFromTransport constructs and fully initializes a connection
// before publishing it through the manager's lookup maps.
func (cm *ConnectionManager) newConnectionFromTransport(transport Transport, record *listenerRecord, localAddr net.Addr, accepted net.Conn) *Connection {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	connID := cm.nextConnID
	cm.nextConnID++
	conn := NewConnection(connID, transport)
	if localAddr != nil {
		conn.localAddr = localAddr.String()
	}
	if record != nil {
		conn.SetListener(record.object, record.descriptorPort, record.printMessages)
		conn.webSocket = record.protocol == listener.ProtocolWebSocket || record.protocol == listener.ProtocolSecureWebSocket
		if accepted != nil {
			delete(cm.setupConns, accepted)
		} else {
			cm.recordAccepted(record.protocol)
		}
	} else {
		conn.printMessages = true
	}
	cm.registerConnectionLocked(conn)

	return conn
}

func (cm *ConnectionManager) registerConnectionLocked(conn *Connection) {
	if cm.initializeConnectionOptions != nil {
		cm.initializeConnectionOptions(conn.ID)
	}
	cm.connections[conn.ID] = conn
	cm.recordConnectionLocked(conn, false)
	// The negative connection ID lets notify() reach pre-login connections.
	if !conn.loggedIn {
		cm.playerConns[types.ObjID(-conn.ID)] = conn
	}
}

// recordConnectionLocked records what CheckpointConnections would now save of
// conn. Every change of a connection's player and of cm.connections calls it,
// under cm.mu.
func (cm *ConnectionManager) recordConnectionLocked(conn *Connection, closed bool) {
	if cm.optionStore != nil {
		cm.optionStore.RecordConnection(dbstore.ConnectionChange{ID: conn.ID, Player: conn.inputPlayer(), Listener: conn.ListenerObject(), Closed: closed})
	}
}

func (cm *ConnectionManager) recordAccepted(protocol listener.Protocol) {
	if cm.metrics == nil {
		return
	}
	switch protocol {
	case listener.ProtocolTCP:
		cm.metrics.ConnectionAccepted(metrics.TCP)
	case listener.ProtocolTLS:
		cm.metrics.ConnectionAccepted(metrics.TLS)
	case listener.ProtocolWebSocket:
		cm.metrics.ConnectionAccepted(metrics.WebSocket)
	case listener.ProtocolSecureWebSocket:
		cm.metrics.ConnectionAccepted(metrics.SecureWebSocket)
	}
}

// CheckpointConnections returns the active player/listener pairs in connection
// creation order. Unlogged connections use their public negative connection ID.
func (cm *ConnectionManager) CheckpointConnections() []dbformat.ActiveConnection {
	connections := cm.connectionsByID()
	result := make([]dbformat.ActiveConnection, 0, len(connections))
	for _, conn := range connections {
		player := types.ObjID(-conn.ID)
		if conn.IsLoggedIn() {
			player = conn.GetPlayer()
		}
		result = append(result, dbformat.ActiveConnection{
			Player:   player,
			Listener: conn.ListenerObject(),
		})
	}
	return result
}

func (cm *ConnectionManager) connectionsByID() []*Connection {
	cm.mu.Lock()
	connections := make([]*Connection, 0, len(cm.connections))
	for _, conn := range cm.connections {
		connections = append(connections, conn)
	}
	cm.mu.Unlock()

	sort.Slice(connections, func(i, j int) bool {
		return connections[i].ID < connections[j].ID
	})
	return connections
}

// listContainsString checks if a MOO list contains a string value.
func listContainsString(value types.Value, target string) bool {
	if value.Type() != types.TYPE_LIST {
		return false
	}

	for i := 1; i <= value.Len(); i++ {
		elem := value.Get(i)
		if elem.Type() == types.TYPE_STR && elem.Str() == target {
			return true
		}
	}
	return false
}

// getConnectionByConnID returns a Connection by its connection ID (not player ID).
func (cm *ConnectionManager) getConnectionByConnID(connID int64) *Connection {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.connections[connID]
}

// GetConnection returns a connection by player ID
// Supports negative IDs for unlogged connections
func (cm *ConnectionManager) GetConnection(player types.ObjID) builtins.Connection {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	if conn := cm.playerConns[player]; conn != nil {
		return conn
	}
	return nil
}

// ConnectionCount counts the same live entries as ConnectedPlayers(true)
// without allocating or sorting a player list.
func (cm *ConnectionManager) ConnectionCount() int64 {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	var count int64
	for _, conn := range cm.playerConns {
		if conn.ctx.Err() == nil {
			count++
		}
	}
	return count
}

func (cm *ConnectionManager) connectionCounts() (open, players int) {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	open = len(cm.setupConns)
	for _, conn := range cm.connections {
		if conn.ctx.Err() == nil {
			open++
		}
	}
	for _, conn := range cm.playerConns {
		if !conn.loginTimestamp().IsZero() && conn.ctx.Err() == nil {
			players++
		}
	}
	return open, players
}

// ConnectedPlayers returns connected player ObjIDs in newest connection order.
// When showAll is false (default), only connections that have completed login
// are included, matching Toast's semantics.
// When showAll is true, all connections including unlogged ones are returned.
func (cm *ConnectionManager) ConnectedPlayers(showAll bool) []types.ObjID {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	type connectedPlayer struct {
		player types.ObjID
		id     int64
	}
	connected := make([]connectedPlayer, 0, len(cm.playerConns))
	for player, conn := range cm.playerConns {
		if !showAll && conn.loginTimestamp().IsZero() {
			continue
		}
		// A booted connection is closed at once but leaves playerConns only
		// when its disconnect event is processed. Toast stops listing the
		// player immediately, and a task that boots and then yields checks.
		if conn.ctx.Err() != nil {
			continue
		}
		connected = append(connected, connectedPlayer{player: player, id: conn.ID})
	}

	// The ID is assigned at registration and stays with the physical connection
	// when login or SwitchPlayer updates the player and login timestamp.
	slices.SortFunc(connected, func(a, b connectedPlayer) int {
		return cmp.Compare(b.id, a.id)
	})

	players := make([]types.ObjID, 0, len(connected))
	for _, item := range connected {
		players = append(players, item.player)
	}
	return players
}

// BootPlayer disconnects a player if a connection is still registered.
func (cm *ConnectionManager) BootPlayer(player types.ObjID) error {
	cm.mu.Lock()
	conn := cm.playerConns[player]
	optionStore := cm.optionStore
	cm.mu.Unlock()

	if conn == nil {
		return nil
	}

	conn.setDisconnectHook("user_disconnected")
	sendDisconnectMessage(conn, optionStore, "boot_msg", "*** Disconnected ***")
	_ = conn.Close()
	return nil
}

func (cm *ConnectionManager) RecyclePlayer(player types.ObjID) error {
	cm.mu.Lock()
	conn := cm.playerConns[player]
	optionStore := cm.optionStore
	cm.mu.Unlock()

	if conn == nil {
		return nil
	}

	conn.setDisconnectHook("")
	sendDisconnectMessage(conn, optionStore, "recycle_msg", "*** Recycled ***")
	_ = conn.Close()
	return nil
}

func sendDisconnectMessage(conn *Connection, store *dbstore.Store, option, fallback string) {
	// A quiet listener still flushes its queued application output before closing.
	if conn.Flush() != nil {
		return
	}
	sendServerMessage(conn, store, option, fallback)
}

func sendServerMessage(conn *Connection, store *dbstore.Store, option, fallback string) {
	if !conn.PrintMessages() {
		return
	}
	message := types.NewStr(fallback)
	if store != nil {
		if custom, ok := getServerOption(store.DirectTxn(), conn.ListenerObject(), option); ok {
			message = custom
		}
	}
	switch message.Type() {
	case types.TYPE_STR:
		_ = conn.Send(message.Str())
	case types.TYPE_LIST:
		for _, line := range message.Elements() {
			if line.Type() == types.TYPE_STR && conn.Send(line.Str()) != nil {
				break
			}
		}
	}
}

// newestListenersLocked returns the listeners in the order of Toast's
// all_slisteners list, where each new listener goes in front.
func (cm *ConnectionManager) newestListenersLocked() []*listenerRecord {
	return slices.SortedFunc(maps.Values(cm.listeners), func(a, b *listenerRecord) int {
		return cmp.Compare(b.serial, a.serial)
	})
}

// ListenerInfos describes the listeners, newest first.
func (cm *ConnectionManager) ListenerInfos() []listener.Info {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	out := make([]listener.Info, 0, len(cm.listeners))
	for _, record := range cm.newestListenersLocked() {
		out = append(out, listener.Info{
			Object:        record.object,
			Port:          record.descriptorPort,
			Protocol:      record.protocol,
			Path:          record.path,
			PrintMessages: record.printMessages,
			IPv6:          record.ipv6,
			Interface:     record.iface,
			TLS:           record.tls,
		})
	}
	return out
}

func (cm *ConnectionManager) AddListener(spec listener.Spec) (listener.Descriptor, error) {
	desc, err := cm.addListener(spec, false)
	if err != nil {
		return listener.Descriptor{}, err
	}
	cm.StartAccepting()
	return desc, nil
}

func (cm *ConnectionManager) addListener(spec listener.Spec, primary bool) (listener.Descriptor, error) {
	if cm.loopbackListeners {
		spec.Interface = "127.0.0.1"
		if spec.IPv6 {
			spec.Interface = "::1"
		}
	}
	spec.Protocol = listener.NormalizeProtocol(spec.Protocol)
	// Secure WebSocket vocabulary is understood by configuration parsing but
	// the server does not yet implement the combined WSS transport.
	if spec.Protocol == listener.ProtocolSecureWebSocket {
		return listener.Descriptor{}, fmt.Errorf("unsupported listener protocol %q", spec.Protocol)
	}
	validate := spec.ValidateRuntime
	if primary {
		validate = spec.Validate
	}
	if err := validate(); err != nil {
		return listener.Descriptor{}, err
	}
	if spec.Protocol == listener.ProtocolWebSocket && spec.Path == "" {
		spec.Path = "/"
	}
	if spec.Protocol == listener.ProtocolTLS && primary {
		// Startup listeners still refuse a key pair that does not load. The
		// files are read again at each handshake, as Toast reads them at each
		// accept (network.cc network_accept_connection): a runtime listen()
		// succeeds before they exist, a handshake fails while they are
		// unreadable, and a replaced certificate is served to new connections.
		keyPair := listenerKeyPair{certPath: spec.TLSCertificatePath, keyPath: spec.TLSKeyPath}
		if _, err := keyPair.read(); err != nil {
			return listener.Descriptor{}, err
		}
	}
	return cm.listenAndRegister(spec, primary, listenerTLSConfig(spec))
}

func listenerTLSConfig(spec listener.Spec) *tls.Config {
	if spec.Protocol != listener.ProtocolTLS {
		return nil
	}
	keyPair := listenerKeyPair{certPath: spec.TLSCertificatePath, keyPath: spec.TLSKeyPath}
	return &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return keyPair.read()
	}}
}

// adoptListener registers a listener that another process gave away.
func (cm *ConnectionManager) adoptListener(socket *net.TCPListener, spec listener.Spec, primary bool) error {
	_, err := cm.registerListener(&pausableListener{listener: socket, received: true,
		forWebSocket: spec.Protocol == listener.ProtocolWebSocket}, spec, primary, listenerTLSConfig(spec))
	return err
}

func (cm *ConnectionManager) listenAndRegister(spec listener.Spec, primary bool, tlsConfig *tls.Config) (listener.Descriptor, error) {
	desc := listener.Descriptor{Protocol: spec.Protocol, Port: spec.Port, IPv6: spec.IPv6, Path: spec.Path}
	duplicate := func() bool {
		// Only startup-owned port-zero listeners use the OS-assigned descriptor.
		if primary && spec.Port == 0 {
			return false
		}
		cm.mu.RLock()
		defer cm.mu.RUnlock()
		return cm.listeners[listenerKeyFromDescriptor(desc)] != nil
	}
	if duplicate() {
		return listener.Descriptor{}, duplicateListenerError(desc)
	}
	if spec.Interface == "" && spec.IPv6 {
		spec.Interface = "::"
	}
	if spec.Interface == "" && !spec.IPv6 {
		spec.Interface = "0.0.0.0"
	}
	addr := net.JoinHostPort(spec.Interface, fmt.Sprintf("%d", spec.Port))
	network := "tcp4"
	if spec.IPv6 {
		network = "tcp6"
	}
	socket, err := listenTCP(network, addr)
	if err != nil {
		if duplicate() {
			return listener.Descriptor{}, duplicateListenerError(desc)
		}
		return listener.Descriptor{}, err
	}
	if tcp, ok := socket.(*net.TCPListener); ok {
		socket = &pausableListener{listener: tcp, forWebSocket: spec.Protocol == listener.ProtocolWebSocket}
	}
	return cm.registerListener(socket, spec, primary, tlsConfig)
}

func (cm *ConnectionManager) RemoveListener(desc listener.Descriptor) error {
	key := listenerKeyFromDescriptor(desc)
	cm.mu.Lock()
	record := cm.listeners[key]
	if record == nil {
		cm.mu.Unlock()
		return fmt.Errorf("listener not found")
	}
	delete(cm.listeners, key)
	wait := record.accepting
	cm.mu.Unlock()

	var err error
	if record.httpServer != nil {
		err = record.httpServer.Close()
	} else {
		err = record.listener.Close()
	}
	if wait {
		<-record.done
	}
	return err
}

// pendingDial is an outbound connect in progress: Toast's connect timer.
type pendingDial struct {
	deadline time.Time
	cancel   context.CancelFunc
}

// ExpireEarliestOutboundConnect fails the pending outbound connect with the
// earliest deadline when that deadline is before checkpointDue (zero: no
// checkpoint timer). Toast's SIGALRM handler runs the head of its sorted
// real-time timer list (timers.cc wakeup_call); a connect timer due before the
// checkpoint timer is that head, so the connect fails and no checkpoint runs.
func (cm *ConnectionManager) ExpireEarliestOutboundConnect(checkpointDue time.Time) bool {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	var earliest *pendingDial
	for dial := range cm.pendingDials {
		if earliest == nil || dial.deadline.Before(earliest.deadline) {
			earliest = dial
		}
	}
	if earliest == nil || (!checkpointDue.IsZero() && !earliest.deadline.Before(checkpointDue)) {
		return false
	}
	delete(cm.pendingDials, earliest)
	earliest.cancel()
	return true
}

// OpenNetworkConnection opens an outbound connection, as Toast's
// network_open_connection does, and returns its connection object. It
// resolves the host in one address family, IPv4 or with IPv6 the IPv6 one
// (getaddrinfo with AF_INET or AF_INET6), connects to the first address and,
// with TLS, completes a client handshake within the same timeout. The
// connection is its own Connection, separate from any connection a listener
// of this server accepts for it. Its listener is the request's listener
// object, else #0; only with a listener does it get an initial empty login
// line (server.cc server_new_connection).
//
// TLS verifies the server certificate chain against the system roots and the
// host name (Go's default). Toast verifies the chain only (options.h
// VERIFY_TLS_PEERS; network.cc SSL_CTX_set_verify, SSL_set_tlsext_host_name,
// no host check): a deliberate difference.
func (cm *ConnectionManager) OpenNetworkConnection(ctx context.Context, request builtins.OutboundConnection) (types.ObjID, error) {
	family, network := "ip4", "tcp4"
	if request.IPv6 {
		family, network = "ip6", "tcp6"
	}
	cm.mu.Lock()
	if cm.closing {
		cm.mu.Unlock()
		return types.ObjNothing, fmt.Errorf("server shutting down")
	}
	dialCtx, cancel := context.WithTimeout(ctx, request.Timeout)
	defer cancel()
	if err := dialCtx.Err(); err != nil {
		cm.mu.Unlock()
		return types.ObjNothing, err
	}
	deadline, _ := dialCtx.Deadline()
	dial := &pendingDial{deadline: deadline, cancel: cancel}
	cm.pendingDials[dial] = struct{}{}
	cm.mu.Unlock()
	dialer := net.Dialer{KeepAlive: -1}
	socket, err := dialOutbound(dialCtx, family, network, request, cm.outboundTLSRoots, net.DefaultResolver.LookupNetIP, dialer.DialContext)
	cm.mu.Lock()
	delete(cm.pendingDials, dial)
	if err != nil {
		cm.mu.Unlock()
		return types.ObjNothing, err
	}
	if cm.closing {
		cm.mu.Unlock()
		_ = socket.Close()
		return types.ObjNothing, fmt.Errorf("server shutting down")
	}
	if err := dialCtx.Err(); err != nil {
		cm.mu.Unlock()
		_ = socket.Close()
		return types.ObjNothing, err
	}
	connID := cm.nextConnID
	cm.nextConnID++
	conn := NewConnection(connID, NewTCPTransport(socket))
	conn.outbound = true
	if request.HasListener {
		printMessages := false
		for _, record := range cm.newestListenersLocked() {
			if record.object == request.Listener {
				printMessages = record.printMessages
				break
			}
		}
		conn.listenerObject = request.Listener
		conn.printMessages = printMessages
	} else {
		conn.noInitialInput = true
	}
	cm.registerConnectionLocked(conn)
	cm.connectionWG.Add(1)
	cm.mu.Unlock()

	slog.Info("outbound connection", slog.String("addr", conn.RemoteAddr()), slog.Int64("conn_id", connID))
	go cm.handleConnection(conn)
	return types.ObjID(-connID), nil
}

func dialOutbound(ctx context.Context, family, network string, request builtins.OutboundConnection, roots *x509.CertPool,
	lookup func(context.Context, string, string) ([]netip.Addr, error), dial func(context.Context, string, string) (net.Conn, error),
) (net.Conn, error) {
	if request.Port < 1 || request.Port > 65535 {
		return nil, errors.New("invalid outbound port")
	}
	addresses, err := lookup(ctx, family, request.Host)
	if err == nil && len(addresses) == 0 {
		err = errors.New("no addresses in the requested family")
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		detail := err.Error()
		var dnsErr *net.DNSError
		var addrErr *net.AddrError
		if errors.As(err, &dnsErr) {
			detail = dnsErr.Err
			// MOO sees gai_strerror(EAI_NONAME/EAI_ADDRFAMILY) on
			// the Linux oracle. Keep the underlying Go error for the host.
			if dnsErr.IsNotFound {
				detail = "Name or service not known"
			}
		} else if errors.As(err, &addrErr) {
			detail = addrErr.Err
		}
		if addr, parseErr := netip.ParseAddr(request.Host); parseErr == nil && addr.Unmap().Is6() != request.IPv6 {
			detail = "Address family for hostname not supported"
		}
		return nil, &builtins.HostLookupError{Detail: detail, Err: err}
	}
	destination := netip.AddrPortFrom(addresses[0].Unmap(), uint16(request.Port))
	if err := request.Policy.CheckDestination(destination); err != nil {
		return nil, err
	}
	socket, err := dial(ctx, network, destination.String())
	if err != nil || !request.TLS {
		return socket, err
	}
	tlsSocket := tls.Client(socket, &tls.Config{ServerName: request.Host, RootCAs: roots})
	if err := tlsSocket.HandshakeContext(ctx); err != nil {
		_ = socket.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		detail := err.Error()
		var verify *tls.CertificateVerificationError
		if errors.As(err, &verify) {
			detail = "error:0A000086:SSL routines::certificate verify failed"
		}
		return nil, &builtins.TLSHandshakeError{Detail: detail, Err: err}
	}
	return tlsSocket, nil
}

func (cm *ConnectionManager) ConnectionNameLookup(ctx context.Context, player types.ObjID, rewrite bool) (string, error) {
	connIface := cm.GetConnection(player)
	conn, ok := connIface.(*Connection)
	if !ok || conn == nil {
		return "", fmt.Errorf("connection not found")
	}

	// SplitHostPort fails when RemoteAddr() carries no parseable host:port; that
	// failure is signalled by the empty host, in which case we fall back to the
	// raw address (the deterministic numeric value, matching Toast's behavior).
	host, _, _ := net.SplitHostPort(conn.RemoteAddr())
	host = strings.Trim(host, "[]")
	if host == "" {
		host = conn.RemoteAddr()
	}

	// Reverse-DNS lookup. On failure, deterministically fall back to the numeric
	// host. Toast does the same (network.cc:985 get_nameinfo -> get_ntop numeric
	// fallback; network.cc:1593 keeps the existing name on getaddrinfo failure)
	// and never surfaces a lookup error to MOO — so we keep the (string, error)
	// error channel reserved for "connection not found" above.
	resolved := host
	names, lookupErr := net.DefaultResolver.LookupAddr(ctx, host)
	lookupOK := lookupErr == nil && len(names) > 0
	if lookupOK {
		resolved = strings.TrimSuffix(names[0], ".")
	}

	// Only overwrite the cached connection name when the lookup actually
	// succeeded. Toast gates the rewrite on the lookup status (server.cc:2980,
	// `rewrite_connect_name && status == 0`); previously Barn ignored lookupErr
	// and rewrote the name to the numeric fallback on every failure, corrupting
	// the value returned by connection_name(). The lookup error now drives that
	// decision instead of being silently discarded.
	if rewrite && lookupOK {
		conn.SetResolvedName(resolved)
	}
	return resolved, nil
}

func parseListenerPort(addr net.Addr) (int64, bool, error) {
	tcpAddr, ok := addr.(*net.TCPAddr)
	if ok {
		return int64(tcpAddr.Port), tcpAddr.IP.To4() == nil, nil
	}
	host, portText, err := net.SplitHostPort(addr.String())
	if err != nil {
		return 0, false, err
	}
	var port int64
	_, err = fmt.Sscanf(portText, "%d", &port)
	if err != nil {
		return 0, false, err
	}
	return port, strings.Contains(host, ":"), nil
}

func canonicalListenerPath(protocol listener.Protocol, path string) string {
	switch protocol {
	case listener.ProtocolWebSocket, listener.ProtocolSecureWebSocket:
		if path == "" {
			return "/"
		}
		return path
	default:
		return ""
	}
}

func listenerKeyFromDescriptor(desc listener.Descriptor) listenerKey {
	protocol := listener.NormalizeProtocol(desc.Protocol)
	return listenerKey{
		protocol: protocol,
		port:     desc.Port,
		ipv6:     desc.IPv6,
		path:     canonicalListenerPath(protocol, desc.Path),
	}
}

func formatListenerDescriptor(desc listener.Descriptor) string {
	protocol := listener.NormalizeProtocol(desc.Protocol)
	path := canonicalListenerPath(protocol, desc.Path)
	if path == "" {
		return fmt.Sprintf("%s://:%d", protocol, desc.Port)
	}
	return fmt.Sprintf("%s://:%d%s", protocol, desc.Port, path)
}

func duplicateListenerError(desc listener.Descriptor) error {
	return fmt.Errorf("listener already exists for %s", formatListenerDescriptor(desc))
}

func isWebSocketUpgrade(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	for _, part := range strings.Split(r.Header.Get("Connection"), ",") {
		if strings.EqualFold(strings.TrimSpace(part), "upgrade") {
			return true
		}
	}
	return false
}

// SwitchPlayer installs the new connection identity without sending a banner.
func (cm *ConnectionManager) SwitchPlayer(oldPlayer, newPlayer types.ObjID) error {
	return cm.SwitchPlayerWithOptions(oldPlayer, newPlayer, true)
}

// SwitchPlayerWithOptions publishes a switch and any requested listener banners.
func (cm *ConnectionManager) SwitchPlayerWithOptions(oldPlayer, newPlayer types.ObjID, silent bool) error {
	if oldPlayer == newPlayer {
		return fmt.Errorf("old and new player are the same")
	}
	cm.mu.Lock()

	conn := cm.playerConns[oldPlayer]
	if conn == nil || conn.ctx.Err() != nil {
		cm.mu.Unlock()
		return fmt.Errorf("old player not connected")
	}

	// Remove old player mapping
	delete(cm.playerConns, oldPlayer)

	existing := cm.playerConns[newPlayer]
	reconnecting := existing != nil
	if existing != nil && existing != conn {
		existing.setDisconnectHook("")
	}

	// Set up new player. Toast's player_switched stamps connection_time, which
	// connected_players() requires (server.cc); a login that suspended in
	// do_login_command never reaches loginPlayer to stamp it.
	conn.SetPlayer(newPlayer)
	cm.recordConnectionLocked(conn, false)
	cm.playerConns[newPlayer] = conn
	enqueue := cm.connectionEventHandler
	optionStore, connected := cm.optionStore, cm.playerConnected
	cm.mu.Unlock()
	if connected != nil {
		connected(newPlayer)
	}
	// Toast's switch_player() only marks the connection switched; the main
	// loop calls the hooks right after the slice, before it reads the
	// connection's next line (server.cc shandle pass). Queue the hooks before
	// the banner can reach the client, so a line sent after the banner runs
	// after them, and hold them until the banner is written.
	announced := make(chan struct{})
	if enqueue != nil {
		notify := func(player types.ObjID, hook string) {
			enqueue(command.InputEvent{ConnID: conn.ID, Player: player, Handler: conn.ListenerObject(), UserHook: hook, After: announced})
		}
		if reconnecting {
			notify(newPlayer, "user_reconnected")
		} else {
			notify(oldPlayer, "user_disconnected")
			notify(newPlayer, "user_connected")
		}
	}
	if existing != nil {
		if !silent {
			sendServerMessage(existing, optionStore, "redirect_from_msg", "*** Redirecting connection to new port ***")
			sendServerMessage(conn, optionStore, "redirect_to_msg", "*** Redirecting old connection to this port ***")
		}
		_ = existing.Close()
	} else if !silent {
		sendServerMessage(conn, optionStore, "connect_msg", "*** Connected ***")
	}
	close(announced)

	slog.Info("switched connection", slog.Int64("conn_id", conn.ID), slog.Int64("old_player", int64(oldPlayer)), slog.Int64("new_player", int64(newPlayer)))
	return nil
}
