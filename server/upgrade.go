package server

import (
	"context"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"

	"github.com/MongooseMoo/turnover"
	movablews "github.com/MongooseMoo/turnover/websocket"
)

// An upgradeLink connects a running server with the process that replaces it.
// It carries live TLS keys, so no other process may be able to reach it.
//
// The old process sends a handover. The new one loads the database and answers
// "loaded". Then the listeners and the connections move, one by one, and the new
// process says which connections it has. Only when the old one has answered with
// "go" does the new one run the world. Until it sends that, the old process can
// carry on: it has lost at most the connections that had moved.
type upgradeLink struct {
	control net.Conn
	enc     *gob.Encoder
	dec     *gob.Decoder
	sockets *turnover.Link
}

func newUpgradeLink(control net.Conn, sockets *turnover.Link) *upgradeLink {
	return &upgradeLink{control, gob.NewEncoder(control), gob.NewDecoder(control), sockets}
}

type (
	loadedMessage  struct{ Loaded bool }
	arrivedMessage struct{ Connections map[int64]bool }
	goMessage      struct{ Late map[int64]lateInput }
)

func (l *upgradeLink) close() {
	_ = l.sockets.Close()
	_ = l.control.Close()
}

// giveWay hands everything to the process at the other end of link. If it
// succeeds this server is finished: the caller exits without running hooks. If
// it fails this server carries on.
func (s *Server) giveWay(ctx context.Context, link *upgradeLink) error {
	defer link.close()
	defer context.AfterFunc(ctx, link.close)()
	return s.handOver(ctx, func(state handover, listeners []*listenerRecord, connections []*Connection) error {
		if err := link.enc.Encode(state); err != nil {
			return fmt.Errorf("send the world: %w", err)
		}
		var loaded loadedMessage
		if err := link.dec.Decode(&loaded); err != nil {
			return fmt.Errorf("the new server did not load the database: %w", err)
		}
		for _, record := range listeners {
			if err := record.listener.(*pausableListener).send(ctx, link.sockets); err != nil {
				return fmt.Errorf("move listener: %w", err)
			}
		}
		moved := make(map[int64]bool)
		late := make(map[int64]lateInput)
		for _, conn := range connections {
			input, err := conn.send(ctx, link.sockets)
			if err != nil {
				// If only this connection has failed, the others still move.
				// If the link has, arrived will not match.
				slog.Warn("connection stays behind", slog.Int64("conn_id", conn.ID), slog.Any("err", err))
				continue
			}
			moved[conn.ID] = true
			if input.Undelivered != nil || len(input.Unread) > 0 {
				late[conn.ID] = input
			}
		}
		_ = link.sockets.Close()
		var arrived arrivedMessage
		if err := link.dec.Decode(&arrived); err != nil {
			return fmt.Errorf("the new server did not take the connections: %w", err)
		}
		if !maps.Equal(arrived.Connections, moved) {
			return fmt.Errorf("the new server has %d connections, not the %d that moved", len(arrived.Connections), len(moved))
		}
		if err := link.enc.Encode(goMessage{late}); err != nil {
			return fmt.Errorf("start the new server: %w", err)
		}
		return nil
	})
}

// receiveWorld waits for a running server's handover. Load the database next,
// then call receiveSockets.
func (s *Server) receiveWorld(link *upgradeLink) error {
	if err := link.dec.Decode(&s.arriving); err != nil {
		return fmt.Errorf("receive the world: %w", err)
	}
	return nil
}

// receiveSockets takes the listeners and connections of the running server. When
// it returns without an error that server has stopped, and this one must run the
// world: process input, then call start. missing lists the connections that were
// lost.
func (s *Server) receiveSockets(ctx context.Context, link *upgradeLink) (start func(), missing []connectionState, err error) {
	defer link.close()
	defer context.AfterFunc(ctx, link.close)()
	if err := link.enc.Encode(loadedMessage{true}); err != nil {
		return nil, nil, err
	}
	for _, described := range s.arriving.Listeners {
		socket, _, err := link.sockets.ReceiveListener(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("receive listener: %w", err)
		}
		if err := s.connManager.adoptListener(socket, described.Spec, described.Primary); err != nil {
			return nil, nil, fmt.Errorf("receive listener: %w", err)
		}
	}
	s.connManager.listenPort = s.arriving.ListenPort
	sockets, err := s.receiveConnections(ctx, link.sockets)
	if err != nil {
		return nil, nil, err
	}
	arrived := arrivedMessage{make(map[int64]bool)}
	for id := range sockets {
		arrived.Connections[id] = true
	}
	if err := link.enc.Encode(arrived); err != nil {
		return nil, nil, err
	}
	var run goMessage
	if err := link.dec.Decode(&run); err != nil {
		return nil, nil, fmt.Errorf("the running server carries on: %w", err)
	}
	for i := range s.arriving.Connections {
		state := &s.arriving.Connections[i]
		if late, ok := run.Late[state.ID]; ok {
			if late.Undelivered != nil {
				state.Undelivered = late.Undelivered
			}
			state.Input.Unread = append(state.Input.Unread, late.Unread...)
		}
	}
	start, missing = s.arrive(sockets)
	return start, missing, nil
}

func (s *Server) receiveConnections(ctx context.Context, link *turnover.Link) (map[int64]arrivedSocket, error) {
	kinds := make(map[int64]transportKind)
	for _, state := range s.arriving.Connections {
		kinds[state.ID] = state.Transport
	}
	sockets := make(map[int64]arrivedSocket)
	for {
		var id int64
		var webSocket []byte
		conn, _, err := link.Receive(ctx, func(data []byte) error {
			var n int
			id, n = binary.Varint(data)
			kind, known := kinds[id]
			if n <= 0 || !known {
				return errors.New("unknown connection")
			}
			if webSocket = data[n:]; kind != overStream {
				return movablews.Check(webSocket)
			}
			return nil
		})
		if errors.Is(err, io.EOF) {
			return sockets, nil
		}
		if refused := (*turnover.RefusedError)(nil); errors.As(err, &refused) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("receive connection: %w", err)
		}
		socket := arrivedSocket{conn: conn, webSocket: webSocket}
		if _, encrypted := conn.TLS(); !encrypted && kinds[id] == overStream {
			socket.conn = conn.NetConn()
		}
		sockets[id] = socket
	}
}
