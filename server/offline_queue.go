package server

import (
	"maps"
	"net"
	"slices"

	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/types"
)

// offlineQueue is the input queue of a player object without a connection.
// force_input() creates it, as in Toast (tasks.cc bf_force_input,
// find_tqueue), and it lasts while it holds a line or its player owns queued
// tasks (the end of run_ready_tasks). conn holds the queue's command state;
// its ID is 0 and what it is sent goes nowhere.
type offlineQueue struct {
	conn  *Connection
	lines int // forced, not yet completed
}

type discardTransport struct{}

func (discardTransport) ReadLine() (string, error)      { return "", net.ErrClosed }
func (discardTransport) WriteOutput(string, bool) error { return nil }
func (discardTransport) Close() error                   { return nil }
func (discardTransport) RemoteAddr() string             { return "" }

// offlineQueueLocked requires offlineMu. It drops a queue whose lifetime is over.
func (p *InputProcessor) offlineQueueLocked(player types.ObjID) *offlineQueue {
	queue := p.offline[player]
	if queue != nil && queue.lines == 0 && !p.runtime.OwnsQueuedTasks(player) {
		delete(p.offline, player)
		return nil
	}
	return queue
}

// addOfflineLine counts a line forced on a player without a connection. The
// returned function is called when the line has run or was discarded.
func (p *InputProcessor) addOfflineLine(player types.ObjID) func() {
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	queue := p.offlineQueueLocked(player)
	if queue == nil {
		conn := NewConnection(0, discardTransport{})
		conn.SetPlayer(player)
		queue = &offlineQueue{conn: conn}
		p.offline[player] = queue
	}
	queue.lines++
	return func() {
		p.offlineMu.Lock()
		defer p.offlineMu.Unlock()
		queue.lines--
		p.offlineQueueLocked(player)
	}
}

// inputConnection is the connection a line runs on: the one it arrived on, or
// the queue of a player without one. A login discards the lines still queued
// for its player (tasks.cc do_login_task), so those have none.
func (p *InputProcessor) inputConnection(input command.InputEvent) *Connection {
	cm := p.connManager
	if cm == nil {
		return nil
	}
	if input.ConnID != 0 {
		return cm.getConnectionByConnID(input.ConnID)
	}
	if cm.GetConnection(input.Player) != nil {
		return nil
	}
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	if queue := p.offline[input.Player]; queue != nil {
		return queue.conn
	}
	return nil
}

// OfflineInputInfo is QueueInputInfo and the last input task for a player
// without a connection. ok is false when the player has no input queue.
func (p *InputProcessor) OfflineInputInfo(player types.ObjID) (bytes, usage, lastInputTaskID int64, ok bool) {
	p.offlineMu.Lock()
	queue := p.offlineQueueLocked(player)
	p.offlineMu.Unlock()
	if queue == nil {
		return 0, -1, 0, false
	}
	bytes, usage = p.QueueInputInfo(player, 0)
	return bytes, usage, queue.conn.LastInputTaskID(), true
}

// OfflineInputPlayers lists the players without a connection that have an
// input queue.
func (p *InputProcessor) OfflineInputPlayers() []types.ObjID {
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	players := slices.Sorted(maps.Keys(p.offline))
	return slices.DeleteFunc(players, func(player types.ObjID) bool {
		return p.offlineQueueLocked(player) == nil
	})
}
