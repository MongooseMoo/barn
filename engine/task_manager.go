package engine

import (
	"sync"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/coverage"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// TaskManager tracks the tasks owned by one execution engine.
type TaskManager struct {
	tasks           map[int64]*Task
	mu              sync.RWMutex
	scheduleChanged chan struct{}
	metrics         Recorder

	// unfinished holds the catalog's unsettled tasks, including terminal tasks
	// whose physical slice is still running. State's settlement notifications
	// keep it exact. unfinishedMu is a leaf lock: it is taken under a task's
	// lock and never the other way round.
	unfinishedMu sync.Mutex
	unfinished   map[int64]*Task
	parked       parkedIndex
	queued       queuedIndex
	// settled holds the catalog's tasks finished since the last cleanup. One
	// may be reopened, and one the catalog forgets (RemoveTask, as every eval
	// does) leaves it at once: a caller that never runs a cleanup (barn eval
	// --file) must not keep every task it ran reachable.
	settled map[*Task]struct{}

	// readingMu is a leaf lock like unfinishedMu. Cached queue sequence
	// allows input lookup without acquiring the locks of waiting tasks.
	readingMu sync.RWMutex
	readers   map[types.ObjID]map[*Task]int64

	// queueAdmission serializes a quota check with the corresponding enqueue.
	queueAdmission sync.Mutex

	// coverage, when set, is told when each task finishes, which ends the
	// coverage_start() recording it owns or takes it out of the one it is in.
	coverage *coverage.Registry

	// rows, when set, holds each registered task's store row: a task gets one
	// when it is registered and loses it when it finishes.
	rows *dbstore.Store
}

// SetTaskRows gives each task registered from now on a row in store.
func (m *TaskManager) SetTaskRows(store *dbstore.Store) {
	m.rows = store
}

// registrationRow is the row a task gets when it is registered.
func registrationRow(t *Task) (dbstore.TaskRow, bool) {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	// Task control checks the launch programmer: the verb owner for commands
	// and hooks, or the programmer that scheduled a fork.
	owner := t.Programmer
	if owner == types.ObjNothing {
		owner = t.Owner
	}
	row := dbstore.TaskRow{Owner: owner, Status: dbstore.TaskRowRunning}
	switch {
	case t.ID == 0 || t.Status == task.TaskCompleted || t.Status == task.TaskKilled:
		return row, false
	case t.Status != task.TaskSuspended:
	case t.ReadingPlayer != types.ObjNothing:
		row.Owner = t.ReadingPlayer
	case t.IsHTTPReadSuspended:
		row.Owner = t.HTTPReadConnection
	case t.IsExecSuspended:
	default:
		row.Status = dbstore.TaskRowSuspended
		if t.Context != nil {
			row.Owner = t.Context.Programmer
		}
	}
	return row, true
}

// NewTaskManager creates an empty task manager for one execution engine.
func NewTaskManager() *TaskManager {
	return &TaskManager{
		tasks:           make(map[int64]*Task),
		unfinished:      make(map[int64]*Task),
		parked:          parkedIndex{awake: make(map[int64]*Task)},
		queued:          queuedIndex{forks: make(map[types.ObjID][]*Task)},
		settled:         make(map[*Task]struct{}),
		scheduleChanged: make(chan struct{}, 1),
	}
}

// ScheduleChanged requests a fresh readiness scan. Notifications coalesce; the
// catalog is the source of truth. This channel is never closed, so late external
// completions remain safe after the runtime stops listening.
func (m *TaskManager) ScheduleChanged() <-chan struct{} { return m.scheduleChanged }

func (m *TaskManager) NotifyScheduleChange() {
	select {
	case m.scheduleChanged <- struct{}{}:
	default:
	}
}

// GetTask retrieves a task by ID
func (m *TaskManager) GetTask(id int64) *Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tasks[id]
}

// RegisterTask registers an externally created task with the manager
// This allows builtins to find tasks created by the execution runtime.
func (m *TaskManager) RegisterTask(t *Task) {
	m.registerTask(t, true)
	m.NotifyScheduleChange()
}

// registerForeground is for a caller that owns the first slice and runs it
// inline. There is no new work for the scheduler until the task yields.
func (m *TaskManager) registerForeground(t *Task) {
	m.registerTask(t, true)
}

// registerTask registers t, giving it its row now when withRow is set. A
// forked child is registered without one: its row is written by its parent's
// commit. The caller signals readiness after publishing schedulable work.
func (m *TaskManager) registerTask(t *Task, withRow bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if replaced := m.tasks[t.ID]; replaced != nil && replaced != t {
		m.forget(replaced)
	}
	t.rowFinished.Store(false)
	if row, ok := registrationRow(t); ok && withRow && m.rows != nil {
		t.NoteRowVersion(m.rows.PutTaskRow(t.ID, row))
	}
	m.tasks[t.ID] = t
	t.Mu.Lock()
	t.BindSchedulingLocked(t, m.scheduleChanged)
	t.catalog = m
	if player := t.ReadWaiterLocked(); player != types.ObjNothing {
		m.updateReadWaiter(t, types.ObjNothing, player, t.QueueSeq)
	}
	t.PublishParkedWakeLocked() // a restored suspension has not yet
	if m.metrics != nil && t.measurement == nil && !t.SettledLocked() {
		kind := metrics.CommandTask
		switch {
		case t.Kind == task.TaskForked:
			kind = metrics.ForkTask
		case t.Kind == task.TaskSuspendedTask:
			kind = metrics.RestoredTask
		case t.IntrinsicEval || t.Context != nil && t.Context.ServerInitiated:
			kind = metrics.SystemTask
		}
		registeredAt := time.Now()
		t.measurement = &taskMeasurement{kind: kind, registeredAt: registeredAt, outcome: metrics.TaskAborted}
		if t.ExecutionActiveLocked() {
			t.measurement.activeAt = registeredAt
		}
		if t.Status == task.TaskQueued {
			t.TaskBecameQueued(registeredAt)
		}
		m.metrics.TaskStarted(kind)
	}
	m.noteFinished(t, t.SettledLocked())
	t.Mu.Unlock()
}

// giveUpNumber takes t out of the catalog under its number and keeps it among
// the unfinished under key, until its slice ends.
func (m *TaskManager) giveUpNumber(t *Task, key int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if m.tasks[t.ID] == t {
		delete(m.tasks, t.ID)
	}
	m.coverage.Finished(t.ID)
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	listed, awake := m.unfinished[t.ID] == t, m.parked.awake[t.ID] == t
	if listed {
		delete(m.unfinished, t.ID)
	}
	if awake {
		delete(m.parked.awake, t.ID)
	}
	t.lease = key
	if listed {
		m.unfinished[key] = t
	}
	if awake {
		m.parked.awake[key] = t
	}
}

// noteFinished records that scheduling is done with t, or that it is not. The
// caller holds t's lock. A finished task's row goes: one whose last commit did
// not remove it (a panic, a failed commit, a kill) must not be found by
// kill_task() or resume().
func (m *TaskManager) noteFinished(t *Task, finished bool) {
	// The row and the coverage of a task that gave up its number are its hook's.
	ownsNumber := t.ID != 0 && t.lease == 0
	if finished && m.rows != nil && ownsNumber && !t.rowFinished.Load() {
		m.rows.RemoveTaskRow(t.ID)
	}
	if finished && ownsNumber {
		m.coverage.Finished(t.ID)
	}
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	if !finished {
		m.unfinished[t.leaseKey()] = t
		m.queued.place(t)
		m.placeLocked(t)
	} else if m.unfinished[t.leaseKey()] == t {
		delete(m.unfinished, t.leaseKey())
		m.queued.remove(t)
		m.parked.remove(t)
	}
	if finished && t.catalog == m {
		m.settled[t] = struct{}{}
	} else if finished {
		delete(m.settled, t)
	}
}

// forget detaches a task that has left the catalog, so a later state change
// does not put it back among the unfinished. The caller holds m.mu.
func (m *TaskManager) forget(t *Task) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	m.forgetLocked(t)
}

// forgetLocked detaches t with both m.mu and t.Mu held.
func (m *TaskManager) forgetLocked(t *Task) {
	if t.catalog == m {
		if player := t.ReadWaiterLocked(); player != types.ObjNothing {
			m.updateReadWaiter(t, player, types.ObjNothing, t.QueueSeq)
		}
		t.catalog = nil
	}
	m.noteFinished(t, true)
}

func (m *TaskManager) updateReadWaiter(t *Task, previous, player types.ObjID, queueSeq int64) {
	m.readingMu.Lock()
	defer m.readingMu.Unlock()
	if previous != types.ObjNothing && previous != player {
		waiters := m.readers[previous]
		delete(waiters, t)
		if len(waiters) == 0 {
			delete(m.readers, previous)
		}
	}
	if player == types.ObjNothing {
		return
	}
	if m.readers == nil {
		m.readers = make(map[types.ObjID]map[*Task]int64)
	}
	waiters := m.readers[player]
	if waiters == nil {
		waiters = make(map[*Task]int64)
		m.readers[player] = waiters
	}
	waiters[t] = queueSeq
}

// RemoveTask removes a task from the manager
func (m *TaskManager) RemoveTask(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.tasks[id]; t != nil {
		m.forget(t)
	}
	delete(m.tasks, id)
}

// RemoveTaskIf removes id only when it still names expected. It is used by
// lifecycle cleanup paths which must not remove a newer task reusing the ID.
func (m *TaskManager) RemoveTaskIf(id int64, expected *Task) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tasks[id] != expected {
		return false
	}
	if expected != nil {
		m.forget(expected)
	}
	delete(m.tasks, id)
	return true
}

// Snapshot returns a stable copy of the manager's current task catalog.
func (m *TaskManager) Snapshot() []*Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tasks := make([]*Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		tasks = append(tasks, t)
	}
	return tasks
}

// Unfinished returns the tasks scheduling still has to consider: every task
// that is neither completed nor killed, and every finished task whose slice is
// still executing, because PendingReadier holds its readier until that slice
// ends. The rest stay in the catalog until the periodic cleanup, and under load
// they outnumber live ones a hundred to one, so a scheduling scan must not walk
// them: this reads the index and takes no task lock.
func (m *TaskManager) Unfinished() []*Task {
	m.unfinishedMu.Lock()
	defer m.unfinishedMu.Unlock()
	tasks := make([]*Task, 0, len(m.unfinished))
	for _, t := range m.unfinished {
		tasks = append(tasks, t)
	}
	return tasks
}

// Len returns the number of tasks in the catalog.
func (m *TaskManager) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.tasks)
}

// GetAllTasks returns all tasks (for debugging)
func (m *TaskManager) GetAllTasks() []*task.State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	states := make([]*task.State, 0, len(m.tasks))
	for _, t := range m.tasks {
		states = append(states, &t.State)
	}
	return states
}

// withBackgroundQueueSlot runs enqueue if programmer may queue another
// background task. Every fork and suspension on the server takes this lock, so
// nothing here visits the waiting forks, of which there can be thousands.
func (m *TaskManager) withBackgroundQueueSlot(txn *dbstore.StoreTxn, programmer types.ObjID, enqueue func()) bool {
	limit := int(builtins.QueuedTaskLimit(txn, programmer))
	if limit == 0 {
		return false
	}
	m.queueAdmission.Lock()
	defer m.queueAdmission.Unlock()
	if limit > 0 {
		defer txn.ObserveTaskQueue()()
		if m.backgroundQueueFull(txn, programmer, limit) {
			return false
		}
	}
	enqueue()
	return true
}

func (m *TaskManager) backgroundQueueFull(txn *dbstore.StoreTxn, programmer types.ObjID, limit int) bool {
	queued, others, near := m.waitingForks(programmer, limit)
	if !near {
		return false
	}
	// Tasks the calling attempt has already killed do not count.
	txn.VisitStagedTaskEnds(func(id int64) {
		if t := m.GetTask(id); t != nil && m.isWaitingFork(t, programmer) {
			queued--
		}
	})
	for _, t := range others {
		if queued >= limit {
			break
		}
		if owner, background := t.BackgroundQueueOwner(); !background || owner != programmer || t.RanOnPastYin() {
			continue
		}
		if row, staged := txn.StagedTaskRow(t.ID); staged && !row.Live() {
			continue
		}
		queued++
	}
	return queued >= limit
}

// FindReadingTask returns the oldest suspended task that is read()ing from the
// given player. QueueSeq provides FIFO order; task ID breaks equal-sequence ties.
// Returns nil if no task is currently reading from that player.
func (m *TaskManager) FindReadingTask(player types.ObjID) *Task {
	m.readingMu.RLock()
	defer m.readingMu.RUnlock()
	var oldest *Task
	var oldestQueueSeq int64
	for t, queueSeq := range m.readers[player] {
		if oldest == nil || queueSeq < oldestQueueSeq || queueSeq == oldestQueueSeq && t.ID < oldest.ID {
			oldest = t
			oldestQueueSeq = queueSeq
		}
	}
	return oldest
}

// CleanupCompletedTasks removes terminal tasks once their physical slices end.
func (m *TaskManager) CleanupCompletedTasks() {
	m.cleanupCompletedTasks()
}

func (m *TaskManager) cleanupCompletedTasks() []*Task {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.unfinishedMu.Lock()
	settled := make([]*Task, 0, len(m.settled))
	for t := range m.settled {
		settled = append(settled, t)
	}
	clear(m.settled)
	m.unfinishedMu.Unlock()
	var removed []*Task
	for _, candidate := range settled {
		candidate.Mu.Lock()
		if m.tasks[candidate.ID] == candidate && candidate.SettledLocked() {
			m.forgetLocked(candidate)
			delete(m.tasks, candidate.ID)
			removed = append(removed, candidate)
		}
		candidate.Mu.Unlock()
	}
	return removed
}

// FindTaskState exposes language-visible state to builtin consumers.
func (m *TaskManager) FindTaskState(id int64) *task.State {
	if t := m.GetTask(id); t != nil {
		return &t.State
	}
	return nil
}

// FindReadingTaskState exposes the selected reader's language-visible state.
func (m *TaskManager) FindReadingTaskState(player types.ObjID) *task.State {
	if t := m.FindReadingTask(player); t != nil {
		return &t.State
	}
	return nil
}
