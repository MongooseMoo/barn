package server

import (
	"maps"
	"net"
	"slices"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/types"
)

// offlineQueue is the input queue of a player object without a connection.
// force_input() creates it, as in Toast (tasks.cc bf_force_input,
// find_tqueue), and a player's queue stays when the connection is lost
// (free_task_queue). It lasts while it holds a line, its player owns queued
// tasks (the end of run_ready_tasks) or a task reads from it. conn holds the
// queue's command state; its ID is 0 and what it is sent goes nowhere.
type offlineQueue struct {
	conn             *Connection
	lines            int           // in lane 0 or running
	hold, disableOOB bool          // the options that the lost connection had
	usage            time.Duration // of its lines since it was last idle
	hook             atomic.Int64  // the task that runs the disconnect hook; see connectedForHook
}

type discardTransport struct{}

func (discardTransport) ReadLine() (string, error)      { return "", net.ErrClosed }
func (discardTransport) WriteOutput(string, bool) error { return nil }
func (discardTransport) Close() error                   { return nil }
func (discardTransport) RemoteAddr() string             { return "" }

// offlineQueueLocked requires offlineMu. It drops a queue whose lifetime is over.
func (p *InputProcessor) offlineQueueLocked(player types.ObjID) *offlineQueue {
	queue := p.offline[player]
	if queue != nil && queue.hook.Load() == 0 && p.offlineQueueEndedLocked(player, queue) {
		delete(p.offline, player)
		return nil
	}
	return queue
}

func (p *InputProcessor) offlineQueueEndedLocked(player types.ObjID, queue *offlineQueue) bool {
	return queue.lines == 0 && !p.runtime.OwnsQueuedTasks(player) && !p.runtime.Session().IsReading(player)
}

// offlineQueueSeenLocked requires offlineMu. A queue that lasts only for a
// disconnect hook exists for the hook's task alone.
func (p *InputProcessor) offlineQueueSeenLocked(player types.ObjID, taskID int64) *offlineQueue {
	queue := p.offlineQueueLocked(player)
	if queue != nil && queue.hook.Load() != taskID && p.offlineQueueEndedLocked(player, queue) {
		return nil
	}
	return queue
}

// addOfflineLine counts a line queued for a player without a connection. The
// returned function is called when the line has left the queue.
func (p *InputProcessor) addOfflineLine(player types.ObjID) func() {
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	queue := p.offlineQueueLocked(player)
	if queue == nil {
		queue = newOfflineQueue(player)
		p.offline[player] = queue
	}
	return p.countOfflineLineLocked(player, queue)
}

func newOfflineQueue(player types.ObjID) *offlineQueue {
	conn := NewConnection(0, discardTransport{})
	conn.SetPlayer(player)
	return &offlineQueue{conn: conn}
}

func (p *InputProcessor) countOfflineLineLocked(player types.ObjID, queue *offlineQueue) func() {
	if queue.lines == 0 {
		queue.usage = 0
	}
	queue.lines++
	return func() {
		p.offlineMu.Lock()
		defer p.offlineMu.Unlock()
		queue.lines--
		p.offlineQueueLocked(player)
	}
}

// keepLinesOffline moves the lines left on a logged-in player's lost connection
// to the player's offline queue, with the options that decide about them. They
// can be read at once, and run once the returned function is called: Toast
// calls user_disconnected first (server.cc main_loop). queue is the offline
// queue, which is not in use yet when there is nothing to keep.
func (p *InputProcessor) keepLinesOffline(conn *Connection, player types.ObjID) (queue *offlineQueue, run func()) {
	ownsTasks := p.runtime.OwnsQueuedTasks(player)
	hold, disableOOB := p.inputOptions(player, conn.ID)
	queue = newOfflineQueue(player)
	queue.hold, queue.disableOOB = hold, disableOOB
	conn.mu.Lock()
	queue.conn.listenerObject, queue.conn.lastInputTaskID = conn.listenerObject, conn.lastInputTaskID
	queue.conn.outputPrefix, queue.conn.outputSuffix = conn.outputPrefix, conn.outputSuffix
	queue.conn.programming = conn.programming
	conn.mu.Unlock()
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.routePendingInputsLocked()
	lane := p.workers[conn.ID]
	if lane == nil || p.ctx.Err() != nil {
		return queue, func() {}
	}
	lane.mu.Lock()
	pending := lane.pending()
	var lines []command.InputEvent
	kept := pending[:0]
	for _, input := range pending {
		if isLine(input) {
			lines = append(lines, input)
		} else {
			kept = append(kept, input)
		}
	}
	lane.keepPending(len(kept))
	lane.offline = true
	lane.mu.Unlock()
	if len(lines) == 0 && !ownsTasks {
		return queue, func() {}
	}

	offline := p.workers[0]
	if offline == nil {
		offline = p.startLaneLocked(0)
	}
	offline.mu.Lock()
	offline.freeze(conn)
	offline.mu.Unlock()
	p.offlineMu.Lock()
	p.offline[player] = queue
	for i := range lines {
		lines[i].ConnID, lines[i].Player = 0, player
		lines[i].OnRemoved = p.countOfflineLineLocked(player, queue)
	}
	p.offlineMu.Unlock()
	for _, line := range lines {
		line.AtFront = false
		p.dispatchLocked(line)
	}
	return queue, func() { offline.unfreeze(conn) }
}

// connectedForHook makes queue player's and lets the task, which is about to run
// the hook for player's lost connection, see it as connected until its slice has
// ended: Toast marks the queue after the hook (server.cc main_loop and
// server_close, tasks.cc free_task_queue).
func (p *InputProcessor) connectedForHook(player types.ObjID, queue *offlineQueue, taskID int64) {
	hook := p.runtime.GetTask(taskID)
	if queue == nil || hook == nil {
		return
	}
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	if current := p.offlineQueueLocked(player); current != nil {
		queue = current
	} else {
		p.offline[player] = queue
	}
	queue.hook.Store(taskID)
	// No lock: the scheduler can hold its own then.
	hook.AfterSlice(func() { queue.hook.Store(0) })
}

// discardOfflineInput drops the queue that a player had without a connection,
// as a login does (tasks.cc do_login_task, bf_switch_player).
func (p *InputProcessor) discardOfflineInput(player types.ObjID) {
	p.offlineMu.Lock()
	queue := p.offline[player]
	p.offlineMu.Unlock()
	if queue == nil {
		return
	}
	for _, input := range p.drainPendingInputs(player, 0) {
		input.Complete()
	}
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	delete(p.offline, player)
}

// addOfflineUsage counts the time that a line of player's took, until the queue
// has none left to run.
func (p *InputProcessor) addOfflineUsage(lane *inputLane, player types.ObjID, elapsed time.Duration) {
	lane.mu.Lock()
	defer lane.mu.Unlock()
	active := p.hasLineToRun(lane, player, 0)
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	if queue := p.offline[player]; queue != nil {
		queue.usage += elapsed
		if !active {
			queue.usage = 0
		}
	}
}

func (p *InputProcessor) offlineUsage(player types.ObjID) time.Duration {
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	if queue := p.offline[player]; queue != nil {
		return queue.usage
	}
	return 0
}

// wakeDrainedReaders ends read() and read_http() on every queue without a connection that has
// no line left (tasks.cc is_out_of_input, run_ready_tasks). Only lane 0's
// worker calls it, after each line and when it has nothing to run.
func (p *InputProcessor) wakeDrainedReaders() {
	p.offlineMu.Lock()
	players := make([]types.ObjID, 0, len(p.offline))
	for player, queue := range p.offline {
		if queue.hook.Load() == 0 {
			players = append(players, player)
		}
	}
	p.offlineMu.Unlock()
	for _, player := range players {
		if p.runtime.Session().IsReading(player) && !p.HasPendingInput(player, 0) &&
			(p.connManager == nil || p.connManager.GetConnection(player) == nil) {
			p.runtime.Session().CloseHeldHTTPInput(player)
			p.runtime.WakeReadersFor(player)
		}
	}
}

// inputConnection is the connection a line runs on: the one it arrived on, or
// the queue of a player without one. A login discards the lines still queued
// for its player (tasks.cc do_login_task), so a line that met one has none.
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

// OfflineInputInfo describes the queue of a player without a connection. ok is
// false when the player has no input queue as the task with ID taskID sees it.
func (p *InputProcessor) OfflineInputInfo(player types.ObjID, taskID int64) (info builtins.OfflineInput, ok bool) {
	p.offlineMu.Lock()
	queue := p.offlineQueueSeenLocked(player, taskID)
	info.Connected = queue != nil && taskID != 0 && queue.hook.Load() == taskID
	p.offlineMu.Unlock()
	if queue == nil {
		return builtins.OfflineInput{Usage: -1}, false
	}
	info.Bytes, info.Usage = p.QueueInputInfo(player, 0)
	info.Handler, info.LastInputTaskID = queue.conn.ListenerObject(), queue.conn.LastInputTaskID()
	info.HoldInput, info.DisableOOB = queue.hold, queue.disableOOB
	return info, true
}

// OfflineInputPlayers lists the players without a connection that have an
// input queue as the task with ID taskID sees it.
func (p *InputProcessor) OfflineInputPlayers(taskID int64) []types.ObjID {
	p.offlineMu.Lock()
	defer p.offlineMu.Unlock()
	players := slices.Sorted(maps.Keys(p.offline))
	return slices.DeleteFunc(players, func(player types.ObjID) bool {
		return p.offlineQueueSeenLocked(player, taskID) == nil
	})
}
