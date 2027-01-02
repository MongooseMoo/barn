package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

type InputProcessor struct {
	store       *dbstore.Store
	runtime     *engine.Runtime
	connManager *ConnectionManager
	inputQueue  chan command.InputEvent
	inputReady  chan struct{}
	enqueueMu   sync.RWMutex
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup

	// Each connection's input is processed on its own goroutine (keyed by ConnID),
	// so a single connection's lines stay strictly ordered (required by the
	// read()/login classification in processInput) while different connections run
	// concurrently. The main run() loop only demuxes events onto these lanes.
	workersMu      sync.RWMutex
	workers        map[int64]*inputLane
	routingIngress atomic.Bool
	holding        atomic.Bool // lines stay in their lanes (see handOver)

	// offlineMu is taken after workersMu when both are needed.
	offlineMu sync.Mutex
	offline   map[types.ObjID]*offlineQueue
}

// inputLane is the input queue of one connection, as Toast's tqueue is. A line
// stays in it until it runs, a task reads it or it is flushed, so hold-input,
// disable-oob and a waiting reader decide about a line when it is its turn, not
// when it arrives (tasks.cc dequeue_input_task, run_ready_tasks). Lane 0 has
// the lines of every player without a connection.
//
// Transport readers bound outstanding events independently of execution.
// Forced input must never block the dispatcher behind a VM awaiting admission.
type inputLane struct {
	// Acquire after workersMu when both locks are needed. The connection
	// manager's lock and task locks come after it.
	mu         sync.Mutex
	events     []command.InputEvent
	head       int
	ready      chan struct{}
	processing bool
	running    types.ObjID   // whose line it is while processing
	usage      time.Duration // of a connection; see offlineQueue.usage for lane 0
	closing    bool          // the connection is closed: its lines wait for the disconnect
	offline    bool          // set under workersMu too: its lines are in lane 0 now

	// frozen has the tasks whose current slice has touched this queue. Nothing
	// leaves the lane by itself until they end: Toast runs no line while a task
	// runs. The scheduler ends a slice under its own lock, so frozenMu guards
	// nothing else and no lock is taken under it.
	frozenMu sync.Mutex
	frozen   map[any]struct{}
}

// takenInput is an event taken from its lane by the lane's worker.
type takenInput struct {
	command.InputEvent
	rules inputRules
	lane  *inputLane
}

// inputRules is what decides which line of a queue is next and how it is seen.
type inputRules struct {
	hold       bool // hold-input
	disableOOB bool // disable-oob
	reading    bool // a task waits in read() or read_http(); looked up under hold
}

func (lane *inputLane) pending() []command.InputEvent {
	return lane.events[lane.head:]
}

func (lane *inputLane) enqueue(input command.InputEvent) {
	// Reclaim a consumed prefix when it can make room for at least as many
	// pushes as the events copied. Otherwise let append grow the buffer.
	if len(lane.events) == cap(lane.events) && lane.head > 0 && lane.head >= len(lane.pending()) {
		end := copy(lane.events, lane.pending())
		clear(lane.events[end:])
		lane.events = lane.events[:end]
		lane.head = 0
	}
	if input.AtFront {
		at := lane.head
		for at < len(lane.events) && !isPendingLine(lane.events[at], input.Player, input.ConnID) {
			at++
		}
		lane.events = append(lane.events, command.InputEvent{})
		copy(lane.events[at+1:], lane.events[at:])
		lane.events[at] = input
	} else {
		lane.events = append(lane.events, input)
	}
}

func (lane *inputLane) pop() command.InputEvent {
	input := lane.events[lane.head]
	lane.events[lane.head] = command.InputEvent{}
	lane.head++
	if lane.head == len(lane.events) {
		lane.reset()
	}
	return input
}

func (lane *inputLane) remove(index int) command.InputEvent {
	if index == 0 {
		return lane.pop()
	}
	pending := lane.pending()
	input := pending[index]
	copy(pending[index:], pending[index+1:])
	lane.keepPending(len(pending) - 1)
	return input
}

func (lane *inputLane) freeze(owner any) (added bool) {
	lane.frozenMu.Lock()
	defer lane.frozenMu.Unlock()
	if _, ok := lane.frozen[owner]; ok {
		return false
	}
	if lane.frozen == nil {
		lane.frozen = make(map[any]struct{})
	}
	lane.frozen[owner] = struct{}{}
	return true
}

func (lane *inputLane) unfreeze(owner any) {
	lane.frozenMu.Lock()
	delete(lane.frozen, owner)
	lane.frozenMu.Unlock()
	lane.wake()
}

func (lane *inputLane) isFrozen() bool {
	lane.frozenMu.Lock()
	defer lane.frozenMu.Unlock()
	return len(lane.frozen) != 0
}

func (lane *inputLane) wake() {
	select {
	case lane.ready <- struct{}{}:
	default:
	}
}

func (lane *inputLane) keepPending(count int) {
	end := lane.head + count
	clear(lane.events[end:])
	if count == 0 {
		lane.reset()
	} else {
		lane.events = lane.events[:end]
	}
}

func (lane *inputLane) reset() {
	// The ordinary reader has a fixed number of outstanding inputs. Retain
	// space for that queue and a consumed prefix, but release larger bursts
	// from force_input when the lane drains.
	if cap(lane.events) > 2*maxPendingTransportInputs {
		lane.events = nil
	} else {
		lane.events = lane.events[:0]
	}
	lane.head = 0
}

func NewInputProcessor(store *dbstore.Store, runtime *engine.Runtime) *InputProcessor {
	ctx, cancel := context.WithCancel(context.Background())
	return &InputProcessor{
		store:      store,
		runtime:    runtime,
		inputQueue: make(chan command.InputEvent, 256),
		inputReady: make(chan struct{}, 1),
		ctx:        ctx,
		cancel:     cancel,
		workers:    make(map[int64]*inputLane),
		offline:    make(map[types.ObjID]*offlineQueue),
	}
}

func (p *InputProcessor) Start() {
	p.wg.Add(1)
	go p.run()
}

func (p *InputProcessor) Stop() {
	p.runtime.CloseInputAdmission()
	p.cancel()
	// Serialize cancellation with enqueue so every accepted transport event
	// either reaches its lane or has its Done closed here.
	p.enqueueMu.Lock()
	p.workersMu.Lock()
	draining := true
	for draining {
		select {
		case evt := <-p.inputQueue:
			evt.Complete()
		default:
			draining = false
		}
	}
	p.workersMu.Unlock()
	p.enqueueMu.Unlock()
	p.wg.Wait()
}

func (p *InputProcessor) SetConnectionManager(cm *ConnectionManager) {
	p.connManager = cm
	if cm != nil {
		cm.setConnectionHandler(p.HandleConnection)
		cm.mu.Lock()
		cm.connectionEventHandler = p.EnqueueInput
		cm.optionStore = p.store
		cm.initializeConnectionOptions = p.initializeConnectionOptions
		cm.playerConnected = p.discardOfflineInput
		cm.mu.Unlock()
	}
}

func (p *InputProcessor) initializeConnectionOptions(connectionID int64) {
	if p.store == nil {
		return
	}
	value, ok := getServerOption(p.store.DirectTxn(), 0, "default_flush_command")
	if !ok {
		return
	}
	// A value that is not a string leaves the connection without a flush
	// command (default_flush_command, tasks.cc).
	flush := ""
	if value.Type() == types.TYPE_STR {
		flush = value.Str()
	}
	p.runtime.Session().InitializeConnectionFlushCommand(connectionID, flush)
}

func (p *InputProcessor) EnqueueInput(evt command.InputEvent) {
	p.enqueueMu.RLock()
	defer p.enqueueMu.RUnlock()
	if p.ctx.Err() != nil {
		evt.Complete()
		return
	}
	if evt.ConnID > 0 && !evt.AtFront && !evt.IsDisconnect && !evt.IsTimeout && evt.UserHook == "" && p.tryEnqueueEstablished(evt) {
		return
	}
	select {
	case p.inputQueue <- evt:
		select {
		case p.inputReady <- struct{}{}:
		default:
		}
	case <-p.ctx.Done():
		evt.Complete()
	}
}

func (p *InputProcessor) tryEnqueueEstablished(input command.InputEvent) bool {
	if !p.workersMu.TryRLock() {
		return false
	}
	defer p.workersMu.RUnlock()
	lane := p.workers[input.ConnID]
	if lane == nil || lane.offline || !lane.mu.TryLock() {
		return false
	}
	defer lane.mu.Unlock()
	// The registry read lock excludes an in-progress ingress transfer. Check
	// for prior buffered ingress after taking ownership of this lane.
	if len(p.inputQueue) != 0 || p.ctx.Err() != nil {
		return false
	}
	lane.enqueueReady(input)
	return true
}

// HandleConnection reads transport input and serializes it onto the input queue.
// Each connection's worker executes its input in order.
func (p *InputProcessor) HandleConnection(conn *Connection) {
	trace.Connection("NEW", conn.ID, types.ObjID(-conn.ID))
	buffer := conn.inputBuffer

	moved := false
	defer func() {
		// A connection that fails while it is being moved waits for the outcome.
		if moved || !conn.stopIfPaused(nil) {
			return
		}
		done := make(chan struct{})
		p.EnqueueInput(command.InputEvent{
			ConnID:       conn.ID,
			IsDisconnect: true,
			Done:         done,
		})
		<-done
		_ = conn.Close()
	}()

	connectTimeout := 5 * time.Minute
	if p.connManager != nil {
		connectTimeout = p.connManager.connectTimeout
	}
	if value, ok := getServerOption(p.store.DirectTxn(), conn.ListenerObject(), "connect_timeout"); ok {
		connectTimeout = 0
		if value.Type() == types.TYPE_INT && value.Int() > 0 {
			const maxTimeoutSeconds = int64(1<<63-1) / int64(time.Second)
			connectTimeout = time.Duration(min(value.Int(), maxTimeoutSeconds)) * time.Second
		}
	}

	// Send the initial welcome banner by enqueuing an empty string to the runtime.
	// This matches ToastStunt behavior: new_input_task(h->tasks, "", 0, 0),
	// which an outbound connection without a listener object does not get.
	if !conn.noInitialInput {
		done := make(chan struct{})
		p.EnqueueInput(command.InputEvent{
			ConnID: conn.ID,
			Player: types.ObjID(-conn.ID),
			Line:   "",
			Done:   done,
		})
		<-done
	}

	var readDeadline time.Time
	deadlineTransport, _ := conn.transport.(interface{ SetReadDeadline(time.Time) error })
	deadlineClearer, _ := conn.transport.(interface{ clearReadDeadline() })
	releaseBytes := buffer.release
	commandContext := p.commandContext
	// queue waits for room and queues one input. It returns false when the
	// connection has closed or moved.
	queue := func(input undeliveredInput, diagnostic *metrics.Command) bool {
		size := len(input.Line)
		for !buffer.acquire(p.ctx, conn.ctx, size) {
			if p.ctx.Err() != nil || conn.ctx.Err() != nil {
				diagnostic.FinishInput("discarded")
				return false
			}
			held := input
			if !conn.stopIfPaused(&held) {
				moved = true
				return false
			}
		}
		p.EnqueueInput(command.InputEvent{
			ConnID: conn.ID, Player: input.Player, Line: input.Line, IsOutOfBand: input.OutOfBand, IsBinary: input.IsBinary,
			Diagnostic: diagnostic, ReleaseBytes: releaseBytes, ReservedBytes: size,
			OnRemoved: func() { buffer.dequeued(size) },
		})
		return true
	}
	if input := conn.undelivered; input != nil {
		conn.undelivered = nil
		if !queue(*input, metrics.NewCommand(conn.ID, int64(input.Player), time.Now(), commandContext)) {
			return
		}
	}
	for {
		select {
		case <-conn.ctx.Done():
			return
		default:
		}

		player, loggedIn := conn.inputIdentity()
		if deadlineTransport != nil {
			// Toast times out only inbound connections that have not logged in.
			if loggedIn || conn.IsOutbound() || connectTimeout <= 0 {
				readDeadline = time.Time{}
				if deadlineClearer != nil {
					deadlineClearer.clearReadDeadline()
				} else {
					_ = deadlineTransport.SetReadDeadline(time.Time{})
				}
			} else {
				if readDeadline.IsZero() {
					now := time.Now()
					readDeadline = time.Unix(now.Unix()+int64(connectTimeout/time.Second)+1, 0)
				}
				_ = deadlineTransport.SetReadDeadline(readDeadline)
			}
		}

		if !conn.stopIfPaused(nil) {
			moved = true
			return
		}

		var line string
		var isOutOfBand bool
		var err error
		binaryMode := p.runtime.Session().ConnectionOptionTruthy(conn.ID, "binary")
		// A line can turn on binary mode while the same text read still
		// owes a telnet callback. Drain it before waiting for binary data.
		if pending, ok := conn.transport.(interface{ hasPendingTelnet() bool }); ok && pending.hasPendingTelnet() {
			binaryMode = false
		}
		if binaryMode {
			if binaryTransport, ok := conn.transport.(BinaryTransport); ok {
				// Toast tests h->binary on bytes already read (network.cc
				// pull_input). A read that has passed its deadline check can
				// still return bytes sent after binary was turned off, so wait
				// for bytes and choose the mode again before consuming them.
				err = binaryTransport.WaitInput()
				if err == nil && !p.runtime.Session().ConnectionOptionTruthy(conn.ID, "binary") {
					continue
				}
				if err == nil {
					line, err = binaryTransport.ReadChunk()
				}
			} else {
				line, err = conn.transport.ReadLine()
			}
		} else if binaryTransport, ok := conn.transport.(BinaryTransport); ok {
			// The text-mode mirror of the binary wait above: interpret only
			// bytes already read, and choose the mode again before reading more.
			var complete bool
			line, isOutOfBand, complete, err = binaryTransport.ReadBufferedInput()
			if err == nil && !complete {
				continue
			}
		} else if inputTransport, ok := conn.transport.(InputTransport); ok {
			line, isOutOfBand, err = inputTransport.ReadInput()
		} else {
			line, err = conn.transport.ReadLine()
		}
		if err != nil {
			// Binary output can wake a reader even before authentication (Mongoose
			// Telnet negotiation). Its early deadline is not a connect timeout.
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				if readDeadline.IsZero() || time.Now().Before(readDeadline) || conn.IsLoggedIn() {
					continue
				}
				done := make(chan struct{})
				p.EnqueueInput(command.InputEvent{
					ConnID:    conn.ID,
					Player:    types.ObjID(-conn.ID),
					IsTimeout: true,
					Done:      done,
				})
				<-done
				if conn.IsLoggedIn() {
					continue
				}
				return
			}
			slog.Warn("read error", slog.Int64("conn_id", conn.ID), slog.Any("err", err))
			return
		}

		// Only actual input renews the unauthenticated idle timeout. A binary
		// mode wake retries the same read deadline without extending it.
		readDeadline = time.Time{}
		received := time.Now()
		currentPlayer := conn.recordInput(received)
		diagnostic := metrics.NewCommand(conn.ID, int64(currentPlayer), received, commandContext)
		// Toast matches the flush command before classifying the input as
		// binary, out-of-band, quoted or in-band (tasks.cc new_input_task).
		if p.flushConnectionInput(conn, line) {
			diagnostic.Classify("held_input")
			diagnostic.FinishInput("processed")
			continue
		}
		if !queue(undeliveredInput{Player: player, Line: line, OutOfBand: isOutOfBand, IsBinary: binaryMode}, diagnostic) {
			return
		}
	}
}

func (p *InputProcessor) flushConnectionInput(conn *Connection, line string) bool {
	session := p.runtime.Session()
	if !session.MatchesFlushCommand(conn.ID, line) {
		return false
	}
	pending := p.FlushPendingInput(conn.inputPlayer(), conn.ID)
	player := conn.inputPlayer()
	p.connManager.mu.RLock()
	current := p.connManager.playerConns[player] == conn
	if current {
		session.FlushHTTPInput(player)
	}
	p.connManager.mu.RUnlock()
	if current {
		builtins.ReportFlushedInput(pending, conn.Send)
	}
	return true
}

func (p *InputProcessor) run() {
	defer p.wg.Done()

	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var timerC <-chan time.Time
	var changed <-chan struct{}

	cleanupTicker := time.NewTicker(5 * time.Second)
	defer cleanupTicker.Stop()

	// Scan once at startup, including tasks restored before the loop started.
	runtimeDone := p.processRuntimeTick()
	startBatch := func() {
		timer.Stop()
		timerC = nil
		// Leave notifications buffered while a batch runs. Consuming one here
		// could lose an arrival racing the batch's last readiness scan.
		changed = nil
		runtimeDone = p.processRuntimeTick()
	}
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-p.inputReady:
			p.routePendingInputs()
		case <-changed:
			startBatch()
		case <-timerC:
			startBatch()
		case count := <-runtimeDone:
			runtimeDone = nil
			// Drain runnable work without a timer delay between bounded batches.
			// An empty selection waits for an arrival or the next due task.
			if count != 0 && p.ctx.Err() == nil {
				startBatch()
			} else {
				changed = p.runtime.ScheduleChanged()
				if at := p.runtime.NextTaskWake(); !at.IsZero() {
					timer.Reset(time.Until(at))
					timerC = timer.C
				}
			}
		case <-cleanupTicker.C:
			// Reclaim completed/killed tasks so the pre-auth login path (and all
			// other tasks) cannot grow unboundedly.
			p.runtime.CleanupFinishedTasks()
		}
	}
}

func (p *InputProcessor) processRuntimeTick() <-chan int {
	// A select chooses randomly when both input and the runtime tick are
	// ready. Recheck the input queue before running another task so a busy
	// runtime cannot repeatedly win that tie and starve socket input.
	// Dispatching input must not suppress the background selection itself.
	p.routePendingInputs()
	// Start what can run now without joining it. A joined pass made every
	// continuation whose external call had finished wait for the longest slice
	// already running; each completion requests the next scan instead.
	done := make(chan int, 1)
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		done <- p.runtime.DispatchReady()
	}()
	return done
}

// dispatch routes an input event onto its connection's serial lane, creating the
// lane (and its goroutine) on first use. Per-connection serialization preserves the
// read()/login ordering invariants of processInput; cross-connection events run
// concurrently.
func (p *InputProcessor) dispatch(input command.InputEvent) {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.dispatchLocked(input)
}

func (p *InputProcessor) routePendingInputs() {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.routePendingInputsLocked()
}

// Keep the channel-to-lane transfer under the same lock as input dequeue so a
// builtin always sees pending lines, including those still in the ingress queue.
func (p *InputProcessor) routePendingInputsLocked() {
	pending := len(p.inputQueue)
	if pending == 0 {
		return
	}
	p.routingIngress.Store(true)
	for ; pending > 0; pending-- {
		p.dispatchLocked(<-p.inputQueue)
	}
	p.routingIngress.Store(false)
}

// QueueInputInfo reports bytes waiting in player's queue and whole seconds of
// input work since that queue was last idle. An idle queue has usage -1.
func (p *InputProcessor) QueueInputInfo(player types.ObjID, connectionID int64) (int64, int64) {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.routePendingInputsLocked()
	lane, connectionID := p.laneLocked(player, connectionID)
	if lane == nil {
		return 0, -1
	}
	lane.mu.Lock()
	defer lane.mu.Unlock()
	var size int64
	for _, input := range lane.pending() {
		if isPendingLine(input, player, connectionID) {
			size += int64(len(input.Line))
		}
	}
	running := lane.processing && (connectionID != 0 || lane.running == player)
	if !running && !p.hasLineToRun(lane, player, connectionID) {
		return size, -1
	}
	usage := lane.usage
	if connectionID == 0 {
		usage = p.offlineUsage(player)
	}
	return size, int64(usage / time.Second)
}

// hasLineToRun reports whether the options of player's queue let one of its
// lines leave it. It requires lane.mu.
func (p *InputProcessor) hasLineToRun(lane *inputLane, player types.ObjID, connectionID int64) bool {
	var rules inputRules
	known := false
	for i := range lane.pending() {
		input := &lane.pending()[i]
		if !isPendingLine(*input, player, connectionID) {
			continue
		}
		if !known {
			rules, known = p.inputRules(player, connectionID), true
		}
		if !rules.keeps(input) {
			return true
		}
	}
	return false
}

// laneLocked returns the lane that has the lines of player's queue and the
// number it goes by, or nil. It requires workersMu.
func (p *InputProcessor) laneLocked(player types.ObjID, connectionID int64) (*inputLane, int64) {
	lane := p.workers[connectionID]
	if lane != nil && lane.offline {
		return p.workers[0], 0
	}
	return lane, connectionID
}

func (p *InputProcessor) startLaneLocked(connectionID int64) *inputLane {
	lane := &inputLane{ready: make(chan struct{}, 1)}
	p.workers[connectionID] = lane
	p.wg.Add(1)
	go p.connectionWorker(connectionID, lane)
	return lane
}

// FreezeInput keeps the lines of player's queue where they are until t's
// current slice ends, and has the queue looked at again then. Call it before
// anything that changes the queue or decides what may leave it. Without a task
// the returned function has the queue looked at.
func (p *InputProcessor) FreezeInput(player types.ObjID, connectionID int64, t *task.State) (done func()) {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	if p.ctx.Err() != nil {
		return func() {}
	}
	lane, connectionID := p.laneLocked(player, connectionID)
	if lane == nil {
		lane = p.startLaneLocked(connectionID)
	}
	if t == nil {
		return lane.wake
	}
	// A worker takes an event under lane.mu, so it has either taken one before
	// this or takes none until the slice ends.
	lane.mu.Lock()
	defer lane.mu.Unlock()
	if lane.freeze(t) {
		t.AfterSlice(func() { lane.unfreeze(t) })
	}
	return func() {}
}

// AwaitInput gives t a receipt for every line in player's queue. Toast looks at
// the input queues again before a task goes on after suspend(0), so the lines
// that t's new option lets go run before that. Lines that stay held do not
// keep t waiting (see hold).
func (p *InputProcessor) AwaitInput(player types.ObjID, connectionID int64, t *task.State) {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.routePendingInputsLocked()
	lane, connectionID := p.laneLocked(player, connectionID)
	if lane == nil {
		return
	}
	lane.mu.Lock()
	defer lane.mu.Unlock()
	for i := range lane.pending() {
		if input := &lane.pending()[i]; input.OnProcessed == nil && isPendingLine(*input, player, connectionID) {
			input.OnProcessed = t.NewInputReceipt()
		}
	}
}

// HasPendingInput reports whether any line, out-of-band or not, is in the queue.
func (p *InputProcessor) HasPendingInput(player types.ObjID, connectionID int64) bool {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.routePendingInputsLocked()
	lane, connectionID := p.laneLocked(player, connectionID)
	if lane == nil {
		return false
	}
	lane.mu.Lock()
	defer lane.mu.Unlock()
	return slices.ContainsFunc(lane.pending(), func(input command.InputEvent) bool {
		return isPendingLine(input, player, connectionID)
	})
}

func (p *InputProcessor) dispatchLocked(input command.InputEvent) {
	if p.ctx.Err() != nil {
		input.Complete()
		return
	}
	ch, ok := p.workers[input.ConnID]
	if !ok {
		ch = p.startLaneLocked(input.ConnID)
	}
	if ch.offline && isLine(input) {
		// force_input() found the connection just before it was gone.
		input.ConnID, input.OnRemoved = 0, p.addOfflineLine(input.Player)
		p.dispatchLocked(input)
		return
	}
	ch.mu.Lock()
	ch.enqueueReady(input)
	ch.mu.Unlock()
}

func (lane *inputLane) enqueueReady(input command.InputEvent) {
	lane.enqueue(input)
	lane.wake()
}

// ReadPendingInput consumes the first pending in-band line for this connection.
func (p *InputProcessor) ReadPendingInput(player types.ObjID, connectionID int64) (string, bool) {
	input, found := p.takePendingInput(player, connectionID)
	if !found {
		return "", false
	}
	input.Diagnostic.Dequeued()
	input.Diagnostic.Classify("read_delivery")
	input.Diagnostic.FinishInput("processed")
	input.Complete()
	return input.Line, true
}

func (p *InputProcessor) takePendingInput(player types.ObjID, connectionID int64) (command.InputEvent, bool) {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.routePendingInputsLocked()
	lane, connectionID := p.laneLocked(player, connectionID)
	if lane == nil {
		return command.InputEvent{}, false
	}
	lane.mu.Lock()
	defer lane.mu.Unlock()
	_, disableOOB := p.inputOptions(player, connectionID)
	for i, input := range lane.pending() {
		if !isPendingLine(input, player, connectionID) {
			continue
		}
		line, outOfBand := dequeuedLine(&input, disableOOB)
		if outOfBand {
			continue
		}
		lane.remove(i)
		input.Line = line
		return input, true
	}
	return command.InputEvent{}, false
}

// FlushPendingInput removes pending lines, including OOB, without consuming
// connection lifecycle events. Their transport and force_input receipts still
// complete exactly once.
func (p *InputProcessor) FlushPendingInput(player types.ObjID, connectionID int64) []string {
	inputs := p.drainPendingInputs(player, connectionID)
	lines := make([]string, 0, len(inputs))
	for _, input := range inputs {
		lines = append(lines, input.Line)
		input.Complete()
	}
	return lines
}

func (p *InputProcessor) drainPendingInputs(player types.ObjID, connectionID int64) []command.InputEvent {
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	p.routePendingInputsLocked()
	lane, connectionID := p.laneLocked(player, connectionID)
	if lane == nil {
		return nil
	}
	lane.mu.Lock()
	defer lane.mu.Unlock()
	var drained []command.InputEvent
	pending := lane.pending()
	kept := pending[:0]
	_, disableOOB := p.inputOptions(player, connectionID)
	for _, input := range pending {
		if isPendingLine(input, player, connectionID) {
			input.Line, _ = dequeuedLine(&input, disableOOB)
			drained = append(drained, input)
		} else {
			kept = append(kept, input)
		}
	}
	lane.keepPending(len(kept))
	return drained
}

func isPendingLine(input command.InputEvent, player types.ObjID, connectionID int64) bool {
	return isLine(input) &&
		(connectionID != 0 || input.Player == player)
}

func isNotLine(input command.InputEvent) bool { return !isLine(input) }

func isLine(input command.InputEvent) bool {
	return !input.IsDisconnect && !input.IsTimeout && input.UserHook == ""
}

func (p *InputProcessor) connectionWorker(connID int64, ch *inputLane) {
	defer p.wg.Done()
	defer func() {
		p.workersMu.Lock()
		defer p.workersMu.Unlock()
		if p.workers[connID] == ch {
			delete(p.workers, connID)
		}
		ch.mu.Lock()
		defer ch.mu.Unlock()
		for _, input := range ch.pending() {
			input.Complete()
		}
	}()
	worker := p.runtime.NewCommandWorker()
	defer worker.Close()
	var elapsed time.Duration
	for {
		input, ok := p.dequeueLane(connID, ch, elapsed)
		elapsed = 0
		if ok {
			start := time.Now()
			if !p.processInputOnWorker(input, worker) {
				p.putBack(ch, input)
			}
			elapsed = time.Since(start)
			if connID == 0 {
				p.addOfflineUsage(ch, input.Player, elapsed)
				p.wakeDrainedReaders()
			}
			if input.IsDisconnect {
				ch.mu.Lock()
				ch.processing = false
				ch.usage += elapsed
				ch.mu.Unlock()
				return
			}
			continue
		}
		worker.Close()
		if connID == 0 {
			p.wakeDrainedReaders()
		}
		select {
		case <-p.ctx.Done():
			return
		case <-ch.ready:
		}
	}
}

func (p *InputProcessor) dequeueLane(connID int64, lane *inputLane, elapsed time.Duration) (takenInput, bool) {
	lane.mu.Lock()
	if p.ctx.Err() != nil {
		lane.mu.Unlock()
		return takenInput{}, false
	}
	// Read the channel first. A prior receive still bound for this lane
	// cannot complete its transfer while we hold the lane lock.
	if len(p.inputQueue) == 0 && !p.routingIngress.Load() {
		next := p.nextInput(lane, connID)
		if next.index < 0 || !lane.pending()[next.index].IsDisconnect {
			input, ok := lane.dequeue(next, elapsed)
			lane.mu.Unlock()
			return input, ok
		}
	}
	lane.mu.Unlock()
	p.workersMu.Lock()
	defer p.workersMu.Unlock()
	if p.ctx.Err() != nil {
		return takenInput{}, false
	}
	p.routePendingInputsLocked()
	lane.mu.Lock()
	defer lane.mu.Unlock()
	return lane.dequeue(p.nextInput(lane, connID), elapsed)
}

// nextEvent is what a lane's worker is to take now.
type nextEvent struct {
	index int // in pending(), or -1
	held  int // how many lines before it stay queued
	rules inputRules
}

// nextInput requires lane.mu. It chooses as Toast's run_ready_tasks does: the
// first line, or under hold-input, unless a task is reading, the first
// out-of-band one.
func (p *InputProcessor) nextInput(lane *inputLane, connID int64) nextEvent {
	pending := lane.pending()
	if len(pending) == 0 || lane.isFrozen() ||
		p.holding.Load() && !slices.ContainsFunc(pending, isNotLine) {
		return nextEvent{index: -1}
	}
	var rules inputRules
	known, held := false, 0
	for i := range pending {
		input := &pending[i]
		if !isLine(*input) {
			return nextEvent{index: i, held: held}
		}
		if lane.closing {
			held++
			continue
		}
		if !known || connID == 0 && input.Player != pending[i-1].Player {
			rules, known = p.inputRules(input.Player, connID), true
		}
		if rules.keeps(input) {
			held++
			continue
		}
		return nextEvent{i, held, rules}
	}
	return nextEvent{index: -1, held: held}
}

// keeps reports whether hold-input keeps the line in its queue.
func (rules inputRules) keeps(input *command.InputEvent) bool {
	if !rules.hold || rules.reading {
		return false
	}
	_, outOfBand := dequeuedLine(input, rules.disableOOB)
	return !outOfBand
}

func (p *InputProcessor) inputRules(player types.ObjID, connID int64) inputRules {
	var rules inputRules
	rules.hold, rules.disableOOB = p.inputOptions(player, connID)
	if rules.hold {
		if connID > 0 && p.connManager != nil {
			// The line can have been read before the connection logged in.
			if conn := p.connManager.getConnectionByConnID(connID); conn != nil {
				player = conn.inputPlayer()
			}
		}
		rules.reading = p.runtime.Session().IsReading(player)
	}
	return rules
}

// inputOptions returns hold-input and disable-oob of a queue.
func (p *InputProcessor) inputOptions(player types.ObjID, connID int64) (hold, disableOOB bool) {
	if connID == 0 {
		p.offlineMu.Lock()
		defer p.offlineMu.Unlock()
		if queue := p.offline[player]; queue != nil {
			return queue.hold, queue.disableOOB
		}
		return false, false
	}
	return p.runtime.Session().InputOptions(connID)
}

// dequeuedLine is what a line is once it leaves its queue (tasks.cc
// enqueue_input_task, dequeue_input_task). Toast classifies binary input as
// TASK_BINARY before any prefix test.
func dequeuedLine(input *command.InputEvent, disableOOB bool) (line string, outOfBand bool) {
	if disableOOB || input.IsBinary {
		return input.Line, false
	}
	if input.IsOutOfBand || strings.HasPrefix(input.Line, "#$#") {
		return input.Line, true
	}
	return strings.TrimPrefix(input.Line, "#$\""), false
}

// dequeue takes the event that nextInput chose.
func (lane *inputLane) dequeue(next nextEvent, elapsed time.Duration) (takenInput, bool) {
	for i := range lane.pending()[:next.held] {
		hold(&lane.pending()[i])
	}
	lane.processing = next.index >= 0
	lane.usage += elapsed
	if !lane.processing {
		if !lane.isFrozen() {
			lane.usage = 0
		}
		return takenInput{}, false
	}
	input := lane.remove(next.index)
	lane.running = input.Player
	return takenInput{input, next.rules, lane}, true
}

// hold is called for a line that its worker passes over. The line stays queued,
// but no one waits for it: hold-input can keep it for ever.
func hold(input *command.InputEvent) {
	if input.Done == nil && input.OnProcessed == nil && input.ReleaseBytes == nil && input.Diagnostic == nil {
		return
	}
	input.Diagnostic.Dequeued()
	input.Diagnostic.Classify("held_input")
	input.Diagnostic.FinishInput("processed")
	passed := *input
	passed.OnRemoved = nil
	passed.Complete()
	input.Done, input.OnProcessed, input.ReleaseBytes, input.ReservedBytes, input.Diagnostic = nil, nil, nil, 0, nil
}

// putBack returns a line that could not run now to the front of its lane.
func (p *InputProcessor) putBack(lane *inputLane, input takenInput) {
	lane.mu.Lock()
	defer lane.mu.Unlock()
	lane.events = slices.Insert(lane.events, lane.head, input.InputEvent)
}

// processInput runs one event that is in no lane.
func (p *InputProcessor) processInput(input command.InputEvent) {
	worker := p.runtime.NewCommandWorker()
	defer worker.Close()
	p.processInputOnWorker(takenInput{InputEvent: input, rules: p.inputRules(input.Player, input.ConnID)}, worker)
}

// processInputOnWorker runs an event. It returns false for a line that has to
// stay in its queue.
func (p *InputProcessor) processInputOnWorker(taken takenInput, worker *engine.CommandWorker) (done bool) {
	input := taken.InputEvent
	defer func() {
		if done {
			input.Diagnostic.FinishInput("processed")
			input.Complete()
		}
	}()
	input.Diagnostic.Dequeued()
	if input.UserHook != "" {
		if input.After != nil {
			<-input.After
		}
		isUser, ec := p.store.DirectTxn().HasObjectFlag(input.Player, dbstore.FlagUser)
		if ec == types.E_NONE && isUser {
			p.callUserHook(input.Handler, input.UserHook, input.Player)
		}
		return true
	}

	if input.IsDisconnect {
		p.processDisconnect(input)
		return true
	}
	if input.IsTimeout {
		p.processLoginTimeout(input)
		return true
	}
	// Toast chooses do_login_task or do_command_task when the queued line runs,
	// from the connection's player at that moment (tasks.cc run_ready_tasks),
	// not when the line was read: a login slice that yielded can log the
	// connection in after this line was read.
	if cm := p.connManager; cm != nil && input.ConnID > 0 {
		cm.mu.RLock()
		conn := cm.connections[input.ConnID]
		if conn == nil {
			cm.mu.RUnlock()
			return true
		}
		input.Player = conn.inputPlayer()
		// A displaced transport can still be open while writing its redirect.
		isCurrent := cm.playerConns[input.Player] == conn
		cm.mu.RUnlock()
		if !isCurrent {
			return true
		}
		if conn.ctx.Err() != nil {
			// Toast runs the rest after user_disconnected, on the same queue,
			// which has no connection any more (server.cc main_loop).
			p.markClosing(input.ConnID)
			return false
		}
	}
	var outOfBand bool
	if input.Line, outOfBand = dequeuedLine(&input, taken.rules.disableOOB); outOfBand {
		input.Diagnostic.Classify("out_of_band")
		p.processOutOfBand(input)
		return true
	}
	if p.runtime.Session().FeedHTTPReader(input.Player, input.ConnID, input.Line, taken.lane) || p.deliverToReadingTask(input.Player, input.Line) {
		input.Diagnostic.Classify("read_delivery")
		return true
	}
	if taken.rules.hold {
		// The reader that let this line past hold-input is gone.
		return false
	}

	if input.Player < 0 {
		input.Diagnostic.Classify("login")
		p.processPreLogin(input)
		return true
	}

	p.processCommand(input, worker)
	return true
}

// HoldUntilRun keeps the lines in the lane until the next slice of t, which is
// about to be woken, has ended or t is killed.
func (lane *inputLane) HoldUntilRun(t *task.State) {
	if lane == nil {
		return // the line came through processInput
	}
	type wake struct{ *task.State } // apart from what t's own slice freezes
	owner := &wake{t}
	lane.freeze(owner)
	stop := context.AfterFunc(t.KillContext(), func() { lane.unfreeze(owner) })
	t.AfterSlice(func() {
		stop()
		lane.unfreeze(owner)
	})
}

func (p *InputProcessor) markClosing(connID int64) {
	p.workersMu.RLock()
	lane := p.workers[connID]
	p.workersMu.RUnlock()
	if lane != nil {
		lane.mu.Lock()
		lane.closing = true
		lane.mu.Unlock()
	}
}

func (p *InputProcessor) processLoginTimeout(input command.InputEvent) {
	cm := p.connManager
	if cm == nil {
		return
	}
	conn := cm.getConnectionByConnID(input.ConnID)
	if conn == nil || conn.IsLoggedIn() {
		return
	}
	conn.setDisconnectHook("")
	p.callUserHook(conn.ListenerObject(), "user_disconnected", types.ObjID(-conn.ID))
	sendDisconnectMessage(conn, p.store, "timeout_msg", "*** Timed-out waiting for login. ***")
}

func (p *InputProcessor) processOutOfBand(input command.InputEvent) {
	conn := p.inputConnection(input)
	if conn == nil {
		return
	}

	words := command.CommandWordList(input.Line)
	args := make([]types.Value, len(words))
	for i, word := range words {
		args[i] = types.NewStr(word)
	}
	_, err := p.runtime.RunServerVerbTaskWithArgstr(conn.ListenerObject(), "do_out_of_band_command", args, input.Player, input.Line, nil)
	if err != nil && !errors.Is(err, engine.ErrServerVerbNotFound) {
		slog.Warn("out-of-band task dispatch failed", slog.Any("err", err))
	}
}

func (p *InputProcessor) deliverToReadingTask(player types.ObjID, line string) bool {
	// Deliver the line to the read()-suspended task and run it synchronously to
	// completion or to its next read() suspend. Running synchronously here (on
	// the single input goroutine) closes the window in which a follow-up line,
	// arriving before the runtime ticker re-ran the resumed task, would not be
	// found by FindReadingTask and would spawn a parallel do_login_command.
	return p.runtime.ResumeReadingTask(player, line)
}

func (p *InputProcessor) ForceInput(player types.ObjID, line string, atFront bool, onProcessed func()) {
	connID := int64(0)
	var onRemoved func()
	if p.connManager != nil {
		if conn, ok := p.connManager.GetConnection(player).(*Connection); ok && conn.inputBuffer != nil {
			connID = conn.ConnectionID()
			onRemoved = conn.inputBuffer.enqueued(len(line))
		}
	}
	// Toast's bf_force_input calls enqueue_input_task: the line joins the
	// connection's input queue and is processed by the server loop like a line
	// that arrived over the network, after the calling task's slice. It is never
	// delivered on the caller's goroutine. Doing so here ran a read()-suspended
	// task inline inside the calling task's builtin; once the caller held the
	// commit gate (its irreversible-effect boundary) and the resumed slice took
	// the gate too, the server deadlocked and no connection could log in again.
	if connID == 0 {
		onRemoved = p.addOfflineLine(player)
	}
	p.EnqueueInput(command.InputEvent{
		ConnID:      connID,
		Player:      player,
		Line:        line,
		AtFront:     atFront,
		Forced:      true,
		OnProcessed: onProcessed,
		OnRemoved:   onRemoved,
	})
}

func (p *InputProcessor) processDisconnect(input command.InputEvent) {
	cm := p.connManager
	if cm == nil {
		return
	}

	conn := cm.getConnectionByConnID(input.ConnID)
	if conn == nil {
		return
	}

	// A connection that has not logged in goes by its negative number.
	player := conn.inputPlayer()
	handler := conn.ListenerObject()
	var queue *offlineQueue
	if cm.GetConnection(player) == conn {
		// The lines are the player's before the connection stops being it, so
		// that a task finds them on one or the other.
		var run func()
		queue, run = p.keepLinesOffline(conn, player)
		defer run()
	}

	cm.mu.Lock()
	delete(cm.connections, conn.ID)
	cm.recordConnectionLocked(conn, true)
	replacementActive := false
	if mapped := cm.playerConns[player]; mapped == conn {
		delete(cm.playerConns, player)
	} else {
		replacementActive = mapped != nil
	}
	cm.mu.Unlock()

	if replacementActive {
		p.discardOfflineInput(player)
	}

	conn.cancel()
	p.runtime.Session().ForgetConnectionOptions(conn.ID)

	conn.SetLoginTaskID(0)

	trace.Connection("DISCONNECT", conn.ID, player)

	if hook := conn.getDisconnectHook(); hook != "" {
		_, _ = p.runtime.RunServerVerbTaskWithArgstr(handler, hook, []types.Value{types.NewObj(player)}, player, "",
			func(taskID int64) { p.connectedForHook(player, queue, taskID) })
		p.offlineMu.Lock()
		p.offlineQueueLocked(player) // drops a queue that only the hook had
		p.offlineMu.Unlock()
	}

	// Like Toast, the connection's running, forked and suspended tasks keep
	// going; only a task reading from it (read() or read_http()) is woken, with
	// E_INVARG, after the disconnect hook (server.cc:931-944 calls
	// user_disconnected, then free_shandle -> free_task_queue, tasks.cc:1001-1014).
	// A superseded connection can close after a replacement has already assumed
	// the same player. Held input and readers belong to that active player
	// connection, so the stale physical close must not discard or wake them.
	// Lines that are left go to the reader first; see wakeDrainedReaders.
	pending := p.HasPendingInput(player, 0)
	if !replacementActive && (!pending || !p.runtime.Session().IsReading(player)) {
		p.runtime.Session().CloseHeldHTTPInput(player)
	}
	if !replacementActive && cm.GetConnection(player) == nil && !pending {
		p.runtime.WakeReadersFor(player)
	}
	conn.markDisconnected()

	slog.Info("connection closed", slog.Int64("conn_id", conn.ID))
}

func (p *InputProcessor) processPreLogin(input command.InputEvent) {
	cm := p.connManager
	if cm == nil {
		return
	}

	conn := p.inputConnection(input)
	if conn == nil {
		return
	}

	// A read()-suspended login task has already taken this line through
	// deliverToReadingTask (run earlier in processInput), and each login task
	// runs synchronously to its first suspension, so a line never races a
	// login task that is about to read. A login task suspended for any other
	// reason (suspend(), a threaded builtin such as connection_name_lookup())
	// does not hold the line: Toast run_ready_tasks (tasks.cc) runs a new
	// do_login_task for it.
	line, ok := p.loginCommand(conn, input.Line)
	if !ok {
		return
	}
	p.dispatchLoginCommand(conn, input.Player, line)
}

// dispatchLoginCommand runs the listener's do_login_command as a registered,
// resumable engine task. The login verb may call read() any number of times
// (username, password, ...); each read() suspends and resumes the same task.
// Only a return before suspension can log in implicitly. A resumed task can
// use switch_player(); its eventual return value is ignored.
func (p *InputProcessor) dispatchLoginCommand(conn *Connection, connID types.ObjID, line string) {
	handler := conn.ListenerObject()
	if errCode := p.store.DirectTxn().ObjectExists(handler); errCode != types.E_NONE {
		return
	}

	if _, _, err := p.store.DirectTxn().FindCallableVerb(handler, "do_login_command"); err != nil {
		return
	}

	words := command.CommandWordList(line)
	args := make([]types.Value, len(words))
	for i, word := range words {
		args[i] = types.NewStr(word)
	}

	maxBeforeLogin := p.store.DirectTxn().MaxObject()
	var loginTaskID int64
	onStart := func(taskID int64) {
		loginTaskID = taskID
		conn.SetLoginTaskID(taskID)
		conn.SetLastInputTaskID(taskID)
	}
	onComplete := func(result types.Result) {
		if conn.GetLoginTaskID() == loginTaskID {
			conn.SetLoginTaskID(0)
		}
		completed := p.runtime.GetTask(loginTaskID)
		if completed == nil || completed.SuspendGeneration() != 0 || result.Flow == types.FlowException {
			return
		}
		// Don't log in a connection that has since disconnected (the live conn
		// for this connID was removed/replaced): that would resurrect a dead
		// connection or hijack a recycled connID. The queue it left is never
		// that connection (tasks.cc do_login_task tests tq->connected).
		if p.connManager == nil || p.connManager.getConnectionByConnID(conn.ID) != conn {
			return
		}
		// Complete an explicit switch using the player it installed. The
		// already-logged-in path still sends the login completion banner.
		player := conn.inputPlayer()
		if player < 0 {
			player = p.interpretLoginResult(result.Val)
		}
		if player >= 0 {
			p.loginPlayer(conn, player, player > maxBeforeLogin)
		}
	}

	_, err := p.runtime.CreateLoginHookTask(handler, "do_login_command", args, connID, line, onStart, onComplete)
	if err != nil {
		// The verb exists (checked above) but could not be compiled/dispatched.
		conn.SetLoginTaskID(0)
		slog.Warn("login task dispatch failed",
			slog.Int64("this", int64(handler)),
			slog.String("verb", "do_login_command"),
			slog.Int64("conn_id", conn.ID),
			slog.Any("err", err))
		return
	}
}

func (p *InputProcessor) processCommand(input command.InputEvent, worker *engine.CommandWorker) {
	conn := p.inputConnection(input)
	if conn == nil {
		return
	}

	player := conn.GetPlayer()
	location, errCode := p.store.DirectTxn().Location(player)
	if errCode != types.E_NONE {
		return
	}

	if p.processProgrammingInput(conn, input.Line, input.Diagnostic) {
		input.Diagnostic.Classify("programming")
		return
	}

	cmd := command.ParseCommand(input.Line)
	cmd.Diagnostic = input.Diagnostic
	input.Diagnostic.Classify("command")
	if len(cmd.Words) == 0 {
		return
	}

	if p.executeBeforeDoCommandIntrinsic(conn, player, location, cmd) {
		return
	}

	outputPrefix, outputSuffix := conn.outputDelimiters()
	if outputPrefix != "" {
		_ = conn.Send(outputPrefix)
	}

	// The hook can rename or move an object and decline the command. Match
	// against the pre-hook world, but only do the scans on fallthrough.
	var snapshot *dbstore.StoreTxn
	if cmd.Dobjstr != "" || cmd.Iobjstr != "" {
		snapshot = p.store.BeginSnapshot(0)
	}
	handled, _ := p.callDoCommand(worker, conn.ListenerObject(), player, cmd.Words, input.Line, p.commandTaskStarted(conn, input.Diagnostic))
	if snapshot != nil {
		if !handled {
			cmd.ResolveObjects(snapshot, player, location)
		}
		snapshot.Release()
	}
	if handled {
		if outputSuffix != "" {
			_ = conn.Send(outputSuffix)
		}
		return
	}

	// The task finds its verb again in its own transaction. When another task
	// removed it in between, the line is matched against the new world.
	for p.dispatchCommand(worker, conn, player, location, cmd, outputSuffix) {
	}
}

// dispatchCommand runs the verb the command matches now. It reports whether
// that verb was gone when its task began, in which case nothing ran.
func (p *InputProcessor) dispatchCommand(worker *engine.CommandWorker, conn *Connection, player, location types.ObjID, cmd *command.ParsedCommand, outputSuffix string) (gone bool) {
	match := command.FindVerb(p.store, player, location, cmd)
	if match == nil {
		if p.executeAfterVerbMissIntrinsic(conn, player, cmd, outputSuffix) {
			return false
		}

		usePlayerHuh := false
		if option, ok := getServerOption(p.store.DirectTxn(), 0, "player_huh"); ok {
			usePlayerHuh = option.Type() == types.TYPE_INT && option.Truthy()
		}

		if huhMatch := command.FindHuhVerb(p.store, player, location, usePlayerHuh); huhMatch != nil {
			return p.executeCommandMatch(worker, conn, player, cmd, huhMatch, outputSuffix)
		}
		conn.SetLastInputTaskID(0)
		_ = conn.sendFinalResponse("I couldn't understand that.", outputSuffix, cmd.Diagnostic)
		return false
	}

	return p.executeCommandMatch(worker, conn, player, cmd, match, outputSuffix)
}

func (p *InputProcessor) executeCommandMatch(worker *engine.CommandWorker, conn *Connection, player types.ObjID, cmd *command.ParsedCommand, match *command.VerbMatch, outputSuffix string) (gone bool) {
	err := worker.ExecuteVerbTaskSyncWithStart(player, match, cmd, outputSuffix, p.commandTaskStarted(conn, cmd.Diagnostic))
	if errors.Is(err, engine.ErrVerbGone) {
		return true
	}
	if err != nil {
		_ = conn.sendFinalResponse(err.Error(), outputSuffix, cmd.Diagnostic)
	}
	return false
}

func (p *InputProcessor) executeBeforeDoCommandIntrinsic(conn *Connection, player, location types.ObjID, cmd *command.ParsedCommand) bool {
	intrinsic := command.LookupIntrinsic(cmd.Verb, command.IntrinsicBeforeDoCommand)
	switch intrinsic {
	case command.IntrinsicProgram:
		programmer, _ := p.store.DirectTxn().HasObjectFlag(player, dbstore.FlagProgrammer)
		if !programmer || !p.runtime.Session().IntrinsicCommandEnabled(conn.ID, ".program") {
			return false
		}
		if len(cmd.Args) != 1 {
			_ = conn.sendCommandResponse("Usage:  .program object:verb", cmd.Diagnostic)
			return true
		}
		p.startProgrammingMode(conn, player, location, cmd.Args[0], cmd.Diagnostic)
		return true
	case command.IntrinsicPrefix, command.IntrinsicSuffix:
		if !p.runtime.Session().IntrinsicCommandEnabled(conn.ID, cmd.Verb) {
			return false
		}
		conn.mu.Lock()
		if intrinsic == command.IntrinsicPrefix {
			conn.outputPrefix = cmd.Argstr
		} else {
			conn.outputSuffix = cmd.Argstr
		}
		conn.mu.Unlock()
		return true
	default:
		return false
	}
}

func (p *InputProcessor) executeAfterVerbMissIntrinsic(conn *Connection, player types.ObjID, cmd *command.ParsedCommand, outputSuffix string) bool {
	switch command.LookupIntrinsic(cmd.Verb, command.IntrinsicAfterVerbMiss) {
	case command.IntrinsicEval:
		if p.connManager == nil || conn.ID != 0 && p.connManager.GetConnection(player) != conn || conn.ctx.Err() != nil {
			return true
		}
		programmer, _ := p.store.DirectTxn().HasObjectFlag(player, dbstore.FlagProgrammer)
		if !programmer {
			return false
		}
		code := strings.TrimSpace(cmd.Argstr)
		if code != "" {
			p.runtime.StartEval(player, strings.Split(code, "\n"), func(out engine.EvalOutcome) {
				_ = conn.sendFinalResponse(out.CommandOutput(), outputSuffix, cmd.Diagnostic)
			}, p.commandTaskStarted(conn, cmd.Diagnostic))
		} else if outputSuffix != "" {
			_ = conn.Send(outputSuffix)
		}
		return true
	default:
		return false
	}
}

const (
	maxProgrammingLines = 65536
	maxProgrammingBytes = maxLineBytes
)

func (p *InputProcessor) processProgrammingInput(conn *Connection, line string, diagnostic *metrics.Command) bool {
	conn.mu.Lock()
	mode := conn.programming
	if mode == nil {
		conn.mu.Unlock()
		return false
	}
	if line != "." {
		if mode.Overflow {
			conn.mu.Unlock()
			return true
		}
		if len(mode.Lines) >= maxProgrammingLines || len(line) >= maxProgrammingBytes-mode.Bytes {
			mode.Overflow = true
			mode.Lines = nil
			conn.mu.Unlock()
			_ = conn.sendCommandResponse("Programming source limit exceeded", diagnostic)
			return true
		}
		mode.Lines = append(mode.Lines, line)
		mode.Bytes += len(line) + 1
		conn.mu.Unlock()
		return true
	}
	conn.mu.Unlock()
	defer func() {
		conn.mu.Lock()
		if conn.programming == mode {
			conn.programming = nil
		}
		conn.mu.Unlock()
	}()

	if mode.Overflow {
		return true
	}
	if !p.runtime.Session().IntrinsicCommandEnabled(conn.ID, ".program") {
		sendProgrammingError(conn, types.E_PERM, diagnostic)
		return true
	}
	tx := p.store.BeginSnapshot(0)
	defer tx.Release()
	if !tx.Valid(mode.Target) {
		_ = conn.sendCommandResponse("That object appears to have disappeared ...", diagnostic)
		return true
	}
	if errCode := checkProgrammingTarget(tx, mode.Player, mode.Target, mode.Verb); errCode != types.E_NONE {
		sendProgrammingError(conn, errCode, diagnostic)
		return true
	}
	_, diagnostics := p.runtime.Registry().Compiler().CompileMOO(mode.Lines)
	for _, problem := range diagnostics {
		_ = conn.sendCommandResponse(problem.Error(), diagnostic)
	}
	count := fmt.Sprintf("%d error(s).", len(diagnostics))
	if len(diagnostics) > 0 {
		_ = conn.sendCommandResponse(count, diagnostic)
		_ = conn.sendCommandResponse("Verb not programmed.", diagnostic)
		return true
	}
	if errCode := tx.SetVerbCode(mode.Target, mode.Verb, mode.Lines); errCode != types.E_NONE {
		sendProgrammingError(conn, errCode, diagnostic)
		return true
	}
	if errCode := p.commitProgramming(conn, mode, tx); errCode != types.E_NONE {
		sendProgrammingError(conn, errCode, diagnostic)
		return true
	}
	_ = conn.sendCommandResponse(count, diagnostic)
	_ = conn.sendCommandResponse("Verb programmed.", diagnostic)
	return true
}

func (p *InputProcessor) commitProgramming(conn *Connection, mode *programmingMode, tx *dbstore.StoreTxn) types.ErrorCode {
	cm := p.connManager
	if cm == nil {
		return types.E_INTRPT
	}
	// Match the lock order of connection mutations: commit gate, manager,
	// then connection. Hold both the routing identity and the editing session
	// stable through publication.
	grant, err := p.store.AcquireExclusive(conn.ctx)
	if err != nil {
		return types.E_INTRPT
	}
	defer grant.Release()
	if !p.runtime.Session().IntrinsicCommandEnabled(conn.ID, ".program") {
		return types.E_PERM
	}
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if conn.ID != 0 && (cm.connections[conn.ID] != conn || cm.playerConns[mode.Player] != conn) {
		return types.E_INTRPT
	}
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.ctx.Err() != nil || conn.programming != mode || !conn.loggedIn || conn.player != mode.Player {
		return types.E_INTRPT
	}
	tx.BindExclusiveGrant(grant)
	return tx.Commit()
}

func (p *InputProcessor) startProgrammingMode(conn *Connection, player, location types.ObjID, spec string, diagnostic *metrics.Command) {
	tx := p.store.BeginSnapshot(0)
	defer tx.Release()
	target, verbName, message, ok := p.findVerbForProgramming(tx, player, location, spec)
	if !ok {
		_ = conn.sendCommandResponse(message, diagnostic)
		return
	}
	conn.mu.Lock()
	if !conn.loggedIn || conn.player != player {
		conn.mu.Unlock()
		return
	}
	conn.programming = &programmingMode{
		Player: player,
		Target: target,
		Verb:   verbName,
		Lines:  make([]string, 0),
	}
	conn.mu.Unlock()
	// Toast logs this when programming starts (tasks.cc start_programming).
	name, _ := tx.ObjectName(player)
	slog.Info(fmt.Sprintf("CODE_CHANGE: %s (#%d) set verb #%d:%s via .PROGRAM", name, player, target, verbName))
	_ = conn.sendCommandResponse(message, diagnostic)
}

// findVerbForProgramming resolves the argument of .program and returns the
// line the player is told, as find_verb_for_programming in tasks.cc does.
func (p *InputProcessor) findVerbForProgramming(tx *dbstore.StoreTxn, player, location types.ObjID, spec string) (target types.ObjID, verbName, message string, ok bool) {
	objText, verbName, _ := strings.Cut(spec, ":")
	if verbName == "" {
		return types.ObjNothing, "", "You must specify a verb; use the format object:verb.", false
	}
	if property, system := strings.CutPrefix(objText, "$"); system {
		target = types.ObjNothing
		if value, errCode := tx.PropertyValue(0, property); errCode == types.E_NONE && value.Type() == types.TYPE_OBJ {
			target = value.ID()
		}
	} else {
		target = command.MatchObject(p.store, player, location, objText)
	}
	if !tx.Valid(target) {
		switch target {
		case types.ObjFailedMatch:
			message = fmt.Sprintf("I don't see \"%s\" here.", objText)
		case types.ObjAmbiguous:
			message = fmt.Sprintf("I don't know which \"%s\" you mean.", objText)
		default:
			message = fmt.Sprintf("\"%s\" is not a valid object.", objText)
		}
		return target, verbName, message, false
	}
	switch checkProgrammingTarget(tx, player, target, verbName) {
	case types.E_NONE:
	case types.E_VERBNF:
		return target, verbName, "That object does not have that verb definition.", false
	default:
		return target, verbName, "Permission denied.", false
	}
	verb, err := tx.FindVerbOnObject(target, verbName)
	if err != nil {
		return target, verbName, "That object does not have that verb definition.", false
	}
	name, _ := tx.ObjectName(target)
	return target, verbName, fmt.Sprintf("Now programming %s:%s.  Use \".\" to end.", name, strings.Join(verb.Names, " ")), true
}

func checkProgrammingTarget(tx *dbstore.StoreTxn, player, target types.ObjID, name string) types.ErrorCode {
	flags, errCode := tx.ObjectFlags(player)
	if errCode != types.E_NONE || !flags.Has(dbstore.FlagProgrammer) {
		return types.E_PERM
	}
	verb, err := tx.FindVerbOnObject(target, name)
	if err != nil {
		return types.E_VERBNF
	}
	if flags.Has(dbstore.FlagWizard) {
		return types.E_NONE
	}
	if !verb.Perms.Has(dbstore.VerbWrite) && player != verb.Owner {
		return types.E_PERM
	}
	if value, ok := getServerOption(tx, 0, "protect_set_verb_code"); ok && value.Truthy() {
		return types.E_PERM
	}
	return types.E_NONE
}

func sendProgrammingError(conn *Connection, code types.ErrorCode, diagnostic *metrics.Command) {
	message := code.String()
	switch code {
	case types.E_VERBNF, types.E_INVIND:
		message = "That verb appears to have disappeared ..."
	case types.E_PERM:
		message = "Permission denied."
	}
	_ = conn.sendCommandResponse(message, diagnostic)
}
