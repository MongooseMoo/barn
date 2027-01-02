package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/types"
)

// handover is what a running server holds and its database file does not. With
// that file and the sockets, another server can carry on in its place.
type handover struct {
	ListenPort  int
	Startup     []listener.Spec // what the server was started with
	Listeners   []listenerState
	Connections []connectionState
	// The world may remember the numbers of connections and tasks that are gone.
	// They must not get to mean others.
	NextConnection, LastTask int64
	// Options holds each connection's options as dbformat.EncodeValue gives them.
	Options map[int64]map[string][]byte
	// Lines holds the input that waits in each connection's lane. Lane 0 has
	// the forced input of players without a connection.
	Lines   map[int64][]waitingLine
	Offline map[types.ObjID]offlineState // the queues of players without a connection
	Reading map[int64]types.ObjID        // the player each task in read() waits for
}

type listenerState struct {
	Spec    listener.Spec
	Primary bool
}

// waitingLine is a line of input that is queued and has not run.
type waitingLine struct {
	Player                      types.ObjID
	Line                        string
	OutOfBand, IsBinary, Forced bool
	Reserved                    int // room it takes in the connection's input buffer
	HasRoom                     bool
}

// offlineState is what an offlineQueue has besides its lines.
type offlineState struct {
	HoldInput, DisableOOB bool
	Handler               types.ObjID
	LastInputTaskID       int64
}

// handOverAttempts bounds how often handOver starts again because work slipped
// in between holding the input and pausing the world.
const handOverAttempts = 100

var errInputBusy = errors.New("input is being processed")

// handOver saves the world and calls take with everything else that another
// server needs, and the listeners and connections in the order of state. Nothing
// runs meanwhile. If take succeeds, this server never runs a task or reads a
// connection again. If anything fails, this server carries on as before.
//
// A connection that closes or cannot move is left out.
func (s *Server) handOver(ctx context.Context, take func(state handover, listeners []*listenerRecord, connections []*Connection) error) (err error) {
	start := time.Now()
	listeners := s.connManager.pauseListeners(ctx)
	connections := s.connManager.pauseReaders(ctx)
	taken := false
	defer func() {
		if !taken {
			s.input.releaseLines()
			err = errors.Join(err, resumeListeners(listeners))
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
			paused := time.Now()
			state, err := s.saveForHandover(connections)
			if err != nil {
				return err
			}
			slog.Info("upgrade: world saved", slog.Int64("pause_ms", paused.Sub(start).Milliseconds()),
				slog.Int64("save_ms", time.Since(paused).Milliseconds()))
			s.connManager.mu.RLock()
			state.NextConnection = s.connManager.nextConnID
			s.connManager.mu.RUnlock()
			state.LastTask = s.runtime.LastTaskID()
			state.ListenPort, state.Startup = s.connManager.listenPort, s.listenerSpecs
			for _, record := range listeners {
				state.Listeners = append(state.Listeners, listenerState{record.spec, record.primary})
			}
			if err := take(state, listeners, connections); err != nil {
				return err
			}
			s.stopCommitLog() // the other server has its own
			return nil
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
	state := handover{Options: make(map[int64]map[string][]byte)}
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
	state.Lines, state.Offline = s.input.waitingLines(), s.input.offlineQueues()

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
	rotation, err := s.rotateLog()
	if err != nil {
		return state, errors.Join(err, checkpoint.Close())
	}
	err = checkpoint.Capture(s.store, queued, suspended, s.connManager.CheckpointConnections(), s.runtime.PendingFinalizations()...)
	if err == nil {
		err = checkpoint.Serialize()
	}
	if err == nil {
		err = s.publishLogged(checkpoint, rotation)
	}
	return state, errors.Join(err, checkpoint.Close())
}

// arrive registers the connections of the server that this one replaces, before
// any task runs. sockets has them by connection ID. start begins to read them;
// call it once input is processed.
func (s *Server) arrive(sockets map[int64]arrivedSocket) (start func()) {
	state := s.arriving
	session := s.runtime.Session()
	s.connManager.mu.Lock()
	s.connManager.nextConnID = state.NextConnection
	s.connManager.mu.Unlock()
	var connections []*Connection
	for _, described := range state.Connections {
		socket, ok := sockets[described.ID]
		if !ok {
			continue
		}
		conn, err := s.connManager.restoreConnection(socket, described)
		if err != nil {
			slog.Error("connection lost in an upgrade", slog.Int64("conn_id", described.ID), slog.Any("err", err))
			_ = socket.conn.Close()
			continue
		}
		options := make(map[string]types.Value)
		for name, text := range state.Options[conn.ID] {
			value, err := dbformat.DecodeValue(text)
			if err != nil {
				slog.Error("connection option lost in an upgrade", slog.Int64("conn_id", conn.ID),
					slog.String("option", name), slog.Any("err", err))
				continue
			}
			options[name] = value
		}
		session.RestoreConnectionOptions(conn.ID, options)
		if option, ok := options["keep-alive"]; ok {
			_ = conn.SetKeepAliveConfig(builtins.KeepAliveConfig(option)) // fails only on a closed socket
		}
		connections = append(connections, conn)
	}
	s.input.restoreOfflineQueues(state.Offline)
	return func() {
		s.input.restoreLines(0, state.Lines[0], nil)
		for _, conn := range connections {
			s.input.restoreLines(conn.ID, state.Lines[conn.ID], conn.inputBuffer)
			s.connManager.serve(conn)
		}
	}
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
	for _, lane := range p.workers {
		lane.mu.Lock()
		busy := lane.processing || slices.ContainsFunc(lane.pending(), isNotLine)
		lane.mu.Unlock()
		if busy {
			return false
		}
	}
	return true
}

func (p *InputProcessor) waitForHeldLines(ctx context.Context) error {
	return pollUntil(ctx, p.onlyHeldLines)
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

func (p *InputProcessor) offlineQueues() map[types.ObjID]offlineState {
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	states := make(map[types.ObjID]offlineState, len(p.offline))
	for player, queue := range p.offline {
		states[player] = offlineState{HoldInput: queue.hold, DisableOOB: queue.disableOOB,
			Handler: queue.conn.ListenerObject(), LastInputTaskID: queue.conn.LastInputTaskID()}
	}
	return states
}

func (p *InputProcessor) restoreOfflineQueues(states map[types.ObjID]offlineState) {
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	for player, state := range states {
		queue := newOfflineQueue(player)
		queue.hold, queue.disableOOB = state.HoldInput, state.DisableOOB
		queue.conn.listenerObject, queue.conn.lastInputTaskID = state.Handler, state.LastInputTaskID
		p.offline[player] = queue
	}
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
		if connectionID != 0 && buffer != nil {
			input.OnRemoved = buffer.enqueued(len(line.Line))
		}
		if connectionID == 0 {
			// Its queue came along, with the options that it had.
			p.offlineMu.Lock()
			queue := p.offline[line.Player]
			if queue == nil {
				queue = newOfflineQueue(line.Player)
				p.offline[line.Player] = queue
			}
			input.OnRemoved = p.countOfflineLineLocked(line.Player, queue)
			p.offlineMu.Unlock()
		}
		p.dispatch(input)
	}
}
