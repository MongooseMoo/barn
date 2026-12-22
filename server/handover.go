package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

// handover is what a running server holds and its database file does not. With
// that file and the sockets, another server can carry on in its place.
type handover struct {
	Connections []connectionState
	// Options holds each connection's options as dbformat.EncodeValue gives them.
	Options map[int64]map[string][]byte
	// Lines holds the input that waits in each connection's lane. Lane 0 has
	// the forced input of players without a connection.
	Lines   map[int64][]waitingLine
	Held    map[types.ObjID][]string
	Reading map[int64]types.ObjID // the player each task in read() waits for
}

// waitingLine is a line of input that is queued and has not run.
type waitingLine struct {
	Player                      types.ObjID
	Line                        string
	OutOfBand, IsBinary, Forced bool
	Reserved                    int // room it takes in the connection's input buffer
	HasRoom                     bool
}

// handOverAttempts bounds how often handOver starts again because work slipped
// in between holding the input and pausing the world.
const handOverAttempts = 100

var errInputBusy = errors.New("input is being processed")

// handOver saves the world and calls take with everything else that another
// server needs, and the connections in the order of state.Connections. Nothing
// runs meanwhile. If take succeeds, this server never runs a task or reads a
// connection again. If anything fails, this server carries on as before.
//
// A connection that closes or cannot move is left out.
func (s *Server) handOver(ctx context.Context, take func(state handover, connections []*Connection) error) (err error) {
	connections := s.connManager.pauseReaders(ctx)
	taken := false
	defer func() {
		if !taken {
			s.input.releaseLines()
		}
		for _, conn := range connections {
			conn.resumeReader(!taken)
		}
	}()
	s.input.holding.Store(true)
	for range handOverAttempts {
		if err := s.input.waitForHeldLines(ctx); err != nil {
			return err
		}
		err = s.runtime.HandOver(ctx, func() error {
			if !s.input.onlyHeldLines() {
				return errInputBusy
			}
			state, err := s.saveForHandover(connections)
			if err != nil {
				return err
			}
			return take(state, connections)
		})
		if !errors.Is(err, errInputBusy) {
			taken = err == nil
			return err
		}
	}
	return err
}

// saveForHandover publishes a checkpoint and describes the rest. The world is
// paused.
func (s *Server) saveForHandover(connections []*Connection) (handover, error) {
	state := handover{Options: make(map[int64]map[string][]byte), Held: s.runtime.Session().HeldCommands()}
	for _, conn := range connections {
		described, err := conn.state(s.connManager.isCurrent(conn))
		if err != nil {
			return state, fmt.Errorf("connection %d: %w", conn.ID, err)
		}
		state.Connections = append(state.Connections, described)
		options := make(map[string][]byte)
		for name, value := range s.runtime.Session().ConnectionOptionState(conn.ID) {
			if options[name], err = dbformat.EncodeValue(value); err != nil {
				return state, fmt.Errorf("connection %d option %s: %w", conn.ID, name, err)
			}
		}
		state.Options[conn.ID] = options
	}
	state.Lines = s.input.waitingLines()

	queued, suspended := s.runtime.TaskSnapshots()
	state.Reading = engine.ReadingTasks(suspended)
	// A wait for a connection that stays behind ends as it does after a restart.
	maps.DeleteFunc(state.Reading, func(_ int64, player types.ObjID) bool {
		return !slices.ContainsFunc(connections, func(conn *Connection) bool { return conn.inputPlayer() == player })
	})
	checkpoint, err := s.beginOrdinaryCheckpoint(s.dbPath)
	if err != nil {
		return state, err
	}
	err = checkpoint.Capture(s.store, queued, suspended, s.connManager.CheckpointConnections())
	if err == nil {
		err = checkpoint.Serialize()
	}
	if err == nil {
		err = checkpoint.Publish()
	}
	return state, errors.Join(err, checkpoint.Close())
}

// arrive registers the connections of the server that this one replaces, before
// any task runs. sockets are in the order of s.arriving.Connections. The
// function it returns starts reading them; call it once input is processed.
func (s *Server) arrive(sockets []net.Conn) (start func(), err error) {
	state := s.arriving
	if len(sockets) != len(state.Connections) {
		return nil, fmt.Errorf("%d sockets for %d connections", len(sockets), len(state.Connections))
	}
	session := s.runtime.Session()
	connections := make([]*Connection, len(sockets))
	for i, socket := range sockets {
		conn, err := s.connManager.restoreConnection(socket, state.Connections[i])
		if err != nil {
			return nil, fmt.Errorf("connection %d: %w", state.Connections[i].ID, err)
		}
		options := make(map[string]types.Value)
		for name, text := range state.Options[conn.ID] {
			if options[name], err = dbformat.DecodeValue(text); err != nil {
				return nil, fmt.Errorf("connection %d option %s: %w", conn.ID, name, err)
			}
		}
		session.RestoreConnectionOptions(conn.ID, options)
		connections[i] = conn
	}
	session.RestoreHeldCommands(state.Held)
	return func() {
		s.input.restoreLines(0, state.Lines[0], nil)
		for _, conn := range connections {
			s.input.restoreLines(conn.ID, state.Lines[conn.ID], conn.inputBuffer)
			s.connManager.serve(conn)
		}
	}, nil
}

// pauseReaders pauses every connection that can move, in order of ID.
func (cm *ConnectionManager) pauseReaders(ctx context.Context) []*Connection {
	all := cm.connectionsByID()
	errs := make([]error, len(all))
	done := make(chan struct{})
	for i, conn := range all {
		go func() {
			errs[i] = conn.pauseReader(ctx)
			done <- struct{}{}
		}()
	}
	for range all {
		<-done
	}
	paused := all[:0]
	for i, conn := range all {
		if errs[i] == nil {
			paused = append(paused, conn)
		}
	}
	return paused
}

func (cm *ConnectionManager) isCurrent(conn *Connection) bool {
	player := conn.GetPlayer()
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.playerConns[player] == conn
}

// releaseLines lets the lanes run again after handOver held them.
func (p *InputProcessor) releaseLines() {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.holding.Store(false)
	for _, lane := range p.workers {
		select {
		case lane.ready <- struct{}{}:
		default:
		}
	}
}

// onlyHeldLines reports whether every lane is idle and has nothing but lines.
// Lines are held while p.holding is set.
func (p *InputProcessor) onlyHeldLines() bool {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.routePendingInputsLocked()
	for id, lane := range p.workers {
		lane.mu.Lock()
		busy := lane.processing || id < 0 || slices.ContainsFunc(lane.pending(), isNotLine)
		lane.mu.Unlock()
		if busy {
			return false
		}
	}
	return true
}

func (p *InputProcessor) waitForHeldLines(ctx context.Context) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !p.onlyHeldLines() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return nil
}

func (p *InputProcessor) waitingLines() map[int64][]waitingLine {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	lines := make(map[int64][]waitingLine)
	for id, lane := range p.workers {
		lane.mu.Lock()
		for _, input := range lane.pending() {
			lines[id] = append(lines[id], waitingLine{Player: input.Player, Line: input.Line, OutOfBand: input.IsOutOfBand,
				IsBinary: input.IsBinary, Forced: input.Forced, Reserved: input.ReservedBytes, HasRoom: input.ReleaseBytes != nil})
		}
		lane.mu.Unlock()
	}
	return lines
}

// restoreLines queues lines that waited in another process.
func (p *InputProcessor) restoreLines(connectionID int64, lines []waitingLine, buffer *transportInputBuffer) {
	for _, line := range lines {
		input := command.InputEvent{ConnID: connectionID, Player: line.Player, Line: line.Line,
			IsOutOfBand: line.OutOfBand, IsBinary: line.IsBinary, Forced: line.Forced}
		if line.HasRoom && buffer != nil {
			buffer.reserve(line.Reserved)
			input.ReleaseBytes, input.ReservedBytes = buffer.release, line.Reserved
		}
		p.dispatch(input)
	}
}
