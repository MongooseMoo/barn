package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// errCannotMove means a connection's transport has no state that can be moved.
var errCannotMove = errors.New("connection cannot be moved")

// readerPause asks a connection's reader to stop between two inputs.
type readerPause struct {
	stopped chan struct{} // closed by the reader once it has stopped
	resume  chan bool     // receives whether the reader carries on
}

// connectionState is everything a Connection holds that its socket does not. It
// is encoded with gob, which keeps strings that are not valid UTF-8.
type connectionState struct {
	ID              int64
	LocalAddr       string
	Player          types.ObjID
	LoggedIn        bool
	Current         bool // the connection its player's output goes to
	HookSet         bool // gob does not tell an empty string from a missing one
	DisconnectHook  string
	OutputPrefix    string
	OutputSuffix    string
	ResolvedName    string
	ProxiedIP       string
	LoginTime       time.Time
	LastInput       time.Time
	Programming     *programmingMode
	ListenerObject  types.ObjID
	ListenerPort    int64
	ListenerPortSet bool
	PrintMessages   bool
	Outbound        bool
	LoginTaskID     int64
	LastInputTaskID int64
	Output          []outputState
	Input           tcpInputState
	Undelivered     *undeliveredInput
}

type outputState struct {
	Player             types.ObjID
	Message            string
	NoFlush, NoNewline bool
}

// undeliveredInput is an input that was decoded but not yet queued.
type undeliveredInput struct {
	Player              types.ObjID
	Line                string
	OutOfBand, IsBinary bool
}

// tcpInputState is what a TCPTransport has read from its socket and not yet
// returned as input.
type tcpInputState struct {
	Unread    []byte
	Line      string
	Telnet    telnetState
	Command   []byte
	LastWasCR bool
}

// inputState requires that nothing is reading.
func (t *TCPTransport) inputState() tcpInputState {
	unread, _ := t.reader.Peek(t.reader.Buffered())
	return tcpInputState{Unread: bytes.Clone(unread), Line: t.lineBuf.String(),
		Telnet: t.tState, Command: bytes.Clone(t.tCommand), LastWasCR: t.lastWasCR}
}

// restoreTCPTransport continues reading where another transport of the same
// socket stopped.
func restoreTCPTransport(conn net.Conn, state tcpInputState) (*TCPTransport, error) {
	if state.Telnet < telnetStateNormal || state.Telnet > telnetStateSubnegIAC {
		return nil, errors.New("unknown telnet state")
	}
	t := NewTCPTransport(conn)
	if len(state.Unread) > 0 {
		// Fill the buffer with what was read before; ReadBufferedInput
		// interprets only buffered bytes.
		t.reader = bufio.NewReaderSize(io.MultiReader(bytes.NewReader(state.Unread), conn), max(4096, len(state.Unread)))
		if _, err := t.reader.Peek(len(state.Unread)); err != nil {
			return nil, err
		}
	}
	t.lineBuf.WriteString(state.Line)
	t.tState, t.tCommand, t.lastWasCR = state.Telnet, state.Command, state.LastWasCR
	return t, nil
}

// pauseReader stops the connection's reader between two inputs. After it
// succeeds, call resumeReader.
func (c *Connection) pauseReader(ctx context.Context) error {
	transport, ok := c.transport.(*TCPTransport)
	if !ok {
		return errCannotMove
	}
	pause := &readerPause{stopped: make(chan struct{}), resume: make(chan bool, 1)}
	if !c.pause.CompareAndSwap(nil, pause) {
		return errors.New("connection is already paused")
	}
	c.inputBuffer.setPausing(true)
	// The reader looks for a pause after it sets its own deadline, so either
	// it sees this one or its read ends at the deadline set here.
	err := transport.SetReadDeadline(time.Now())
	if err == nil {
		select {
		case <-pause.stopped:
			return nil
		case <-c.ctx.Done():
			err = net.ErrClosed
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	c.resumeReader(true)
	return err
}

// resumeReader ends a pause. With carryOn false the reader returns without
// disconnecting the player, because another reader has taken over the socket.
func (c *Connection) resumeReader(carryOn bool) {
	if pause := c.pause.Swap(nil); pause != nil {
		c.inputBuffer.setPausing(false)
		pause.resume <- carryOn
	}
}

// stopIfPaused is called by the reader. It returns false if the connection has
// moved. held is an input that the reader has decoded but not queued.
func (c *Connection) stopIfPaused(held *undeliveredInput) bool {
	pause := c.pause.Load()
	if pause == nil {
		return true
	}
	c.undelivered = held
	close(pause.stopped)
	carryOn := <-pause.resume
	if carryOn {
		c.undelivered = nil
	}
	return carryOn
}

// state describes a connection whose reader is paused.
func (c *Connection) state(current bool) (connectionState, error) {
	transport, ok := c.transport.(*TCPTransport)
	if !ok {
		return connectionState{}, errCannotMove
	}
	c.outputMu.Lock()
	defer c.outputMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	state := connectionState{
		ID: c.ID, LocalAddr: c.localAddr, Player: c.player, LoggedIn: c.loggedIn, Current: current,
		OutputPrefix: c.outputPrefix, OutputSuffix: c.outputSuffix,
		ResolvedName: c.resolvedName, ProxiedIP: c.proxiedIP, LoginTime: c.loginTime, LastInput: c.lastInput,
		Programming: c.programming, ListenerObject: c.listenerObject, ListenerPort: c.listenerPort,
		ListenerPortSet: c.listenerPortSet, PrintMessages: c.printMessages, Outbound: c.outbound,
		LoginTaskID: c.loginTaskID, LastInputTaskID: c.lastInputTaskID,
		Input: transport.inputState(), Undelivered: c.undelivered,
	}
	if c.disconnectHook != nil {
		state.HookSet, state.DisconnectHook = true, *c.disconnectHook
	}
	for _, note := range c.outputBuffer {
		state.Output = append(state.Output, outputState{Player: note.Player, Message: note.Message,
			NoFlush: note.NoFlush, NoNewline: note.NoNewline})
	}
	return state, nil
}

// restoreConnection registers socket as the connection state describes. The
// player gets no new greeting and no hook runs. Call serve to start reading.
func (cm *ConnectionManager) restoreConnection(socket net.Conn, state connectionState) (*Connection, error) {
	transport, err := restoreTCPTransport(socket, state.Input)
	if err != nil {
		return nil, err
	}
	conn := NewConnection(state.ID, transport)
	conn.localAddr, conn.player, conn.loggedIn = state.LocalAddr, state.Player, state.LoggedIn
	if state.HookSet {
		conn.disconnectHook = &state.DisconnectHook
	}
	conn.outputPrefix, conn.outputSuffix = state.OutputPrefix, state.OutputSuffix
	conn.resolvedName, conn.proxiedIP = state.ResolvedName, state.ProxiedIP
	conn.loginTime, conn.lastInput, conn.programming = state.LoginTime, state.LastInput, state.Programming
	conn.listenerObject, conn.listenerPort, conn.listenerPortSet = state.ListenerObject, state.ListenerPort, state.ListenerPortSet
	conn.printMessages, conn.outbound = state.PrintMessages, state.Outbound
	conn.loginTaskID, conn.lastInputTaskID = state.LoginTaskID, state.LastInputTaskID
	conn.undelivered = state.Undelivered
	conn.noInitialInput = true
	for _, out := range state.Output {
		note := task.PendingNotification{Player: out.Player, Message: out.Message, NoFlush: out.NoFlush, NoNewline: out.NoNewline}
		conn.outputBuffer = append(conn.outputBuffer, note)
		conn.outputBytes += note.ByteLength()
	}

	cm.mu.Lock()
	defer cm.mu.Unlock()
	if cm.closing {
		return nil, net.ErrClosed
	}
	if cm.connections[conn.ID] != nil {
		return nil, errors.New("connection ID is in use")
	}
	cm.registerConnectionLocked(conn)
	cm.nextConnID = max(cm.nextConnID, conn.ID+1)
	if state.Current {
		cm.playerConns[conn.player] = conn
	}
	return conn, nil
}

// serve starts reading a restored connection.
func (cm *ConnectionManager) serve(conn *Connection) {
	cm.connectionWG.Add(1)
	go cm.handleConnection(conn)
}
