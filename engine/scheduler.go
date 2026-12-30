package engine

import (
	"cmp"
	"container/heap"
	"context"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// schedulerResult associates a completed execution with its task.
type schedulerResult struct {
	Task *Task
	Err  error
}

type workItem struct {
	task    *Task
	results chan<- schedulerResult
}

// scheduler orders ready tasks and dispatches retry-compatible batches.
type scheduler struct {
	mu          sync.Mutex
	waiting     taskQueue
	pending     []*Task
	queueSeq    atomic.Int64
	workers     int
	retryable   func(*Task) bool
	order       func([]*Task)
	run         func(*Task, *task.CPUWorker) error
	work        chan workItem
	inputClocks chan struct{}
	wg          sync.WaitGroup
	ctx         context.Context
	cancel      context.CancelFunc

	pool          []*dispatchWorker // runs what Dispatch starts; input runs on its connection
	inFlight      int
	admission     *admission.Controller
	notify        func()
	runAdmitted   func(*Task, *task.CPUWorker, *admission.Scope, time.Duration) error
	parked        map[admission.Key]int // tasks waiting for a permit
	permitWaiters int                   // the sum of parked
	lanesInFlight map[any]bool

	// catalog lists the runtime's unfinished tasks, as Dispatch's caller passes
	// them. Without it a commit yield is requeued like any other yield.
	catalog func() []*Task

	// suspend(0) lets work the yielding task started finish its slice before the
	// task resumes. Each dispatched slice takes the next flight number; a
	// yielding task records the newest one and waits for every slice at or
	// below it that belongs to its fork family. Slices of unrelated tasks do
	// not hold it: one of those can run for its whole seconds limit.
	flightSeq     int64
	flights       map[int64]*Task
	yieldBarriers map[*Task]int64

	backgroundUsage map[types.ObjID]*backgroundQueueUsage

	// index, when set, reports which tasks changed. Dispatch then keeps ready
	// tasks in backlog instead of scanning the catalog it is given.
	index   *TaskManager
	backlog *backlog
	orders  map[orderKey]*orderQueue // backlog.orders
	turns   *turnLedger              // nil unless TrackTurns was called

	// awaiting are tasks the index holds until the slice that readied them ends.
	awaiting map[*Task]struct{}

	inboxMu sync.Mutex // a leaf lock
	inbox   []*Task    // enqueued since the last receiveLocked
}

// newWorkerScheduler starts a scheduler with workerCount workers.
func newWorkerScheduler(workerCount int, retryable func(*Task) bool, run func(*Task, *task.CPUWorker) error) *scheduler {
	if workerCount < 1 {
		workerCount = 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &scheduler{workers: workerCount, retryable: retryable, run: run, work: make(chan workItem), ctx: ctx, cancel: cancel, lanesInFlight: make(map[any]bool),
		inputClocks: make(chan struct{}, workerCount),
		pool:        make([]*dispatchWorker, workerCount),
		backlog:     newBacklog(),
		awaiting:    make(map[*Task]struct{}),
		flights:     make(map[int64]*Task), yieldBarriers: make(map[*Task]int64)}
	s.orders = s.backlog.orders
	heap.Init(&s.waiting)
	for i := range s.pool {
		s.pool[i] = &dispatchWorker{}
	}
	for range workerCount {
		s.wg.Add(1)
		go s.worker()
	}
	return s
}

func (s *scheduler) worker() {
	defer s.wg.Done()
	var cpu task.CPUWorker
	defer cpu.Close()
	for {
		var work workItem
		select {
		case <-s.ctx.Done():
			return
		case work = <-s.work:
		default:
			// Keep the clock for consecutive work, but never park a pinned
			// goroutine waiting for the next batch. The OS wakeup would
			// cost much more than opening a fresh clock.
			cpu.Close()
			select {
			case <-s.ctx.Done():
				return
			case work = <-s.work:
			}
		}
		work.results <- schedulerResult{Task: work.task, Err: s.run(work.task, &cpu)}
	}
}

// Stop deterministically joins all workers.
func (s *scheduler) Stop() {
	s.mu.Lock()
	if s.ctx.Err() == nil {
		s.cancel()
		for i := range s.pool {
			if ch := s.pool[i].work; ch != nil {
				close(ch)
			}
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// SetOrdering is configured at runtime construction, before dispatch starts.
func (s *scheduler) SetOrdering(order func([]*Task)) { s.order = order }

// ReleaseExecution publishes a slice's physical handoff between readiness
// scans. Otherwise a scan can hold its child while the parent is active, then
// select the parent after its lease clears midway through the same scan.
func (s *scheduler) ReleaseExecution(t *Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.SetExecutionActive(false)
}

// Enqueue assigns a task's FIFO sequence and sends it to the ready-time heap.
// It does not take s.mu, which the dispatcher holds much of the time on a busy
// server: a task forks while it holds its programmer's permit.
func (s *scheduler) Enqueue(t *Task) {
	t.SetQueueSeq(s.queueSeq.Add(1))
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	s.inbox = append(s.inbox, t)
}

// receiveLocked moves enqueued tasks to the heap. Whatever looks at the heap
// calls it first.
func (s *scheduler) receiveLocked() {
	s.inboxMu.Lock()
	arrived := s.inbox
	s.inbox = nil
	s.inboxMu.Unlock()
	for _, t := range arrived {
		s.pushWaitingLocked(t)
	}
}

// RequeueYield places a suspend(0) task behind work that was already ready.
func (s *scheduler) RequeueYield(t *Task, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.receiveLocked()
	t.PrepareYieldRequeue(s.queueSeq.Add(1), now)
	t.keepsOrderMark = t.CommitYieldMarked() && t.orderMark.seq != 0
	s.yieldBarriers[t] = s.flightSeq
	// A Dispatch worker can hand this task directly to its next flight.
	// Its barrier keeps it visible to selection but held until this flight
	// exits. The worker restores the heap entry on every declined rollover.
	if s.catalog != nil && len(s.pending) == 0 && s.backlog.size == 0 && len(s.awaiting) == 0 && s.waiting.Len() == 0 {
		for _, running := range s.flights {
			if running == t {
				return
			}
		}
	}
	s.pushWaitingLocked(t)
}

// yieldHeldLocked reports whether a slice of t's fork family that was running
// when t yielded is still running.
func (s *scheduler) yieldHeldLocked(t *Task) bool {
	barrier, yielded := s.yieldBarriers[t]
	if !yielded {
		return false
	}
	family := t.ForkFamily()
	for flight, running := range s.flights {
		if flight <= barrier && running.ForkFamily() == family {
			return true
		}
	}
	return false
}

// ResumeAtRow applies a resume() by readier published at version of t's row
// and queues a task it woke in the given order, as ready since now. The
// selection lock keeps the state change and its queue position atomic with
// respect to readiness scans.
func (s *scheduler) ResumeAtRow(t *Task, version uint64, value types.Value, readier *task.State, order task.Order, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.ResumeAtRow(version, value, readier, order, s.queueSeq.Add(1), now) {
		s.pushWaitingLocked(t)
	}
}

// waitingMark records the keys a task had when it entered a scheduler's
// ready-time heap. The heap relies on those keys not changing while the task
// is in it, so a scan may read them here instead of locking the task.
type waitingMark struct {
	// index is updated by the heap under the owning scheduler's mutex.
	index int
	seq   int64
	// order is the heap's ordering key: the wake time when there is one,
	// otherwise the start time.
	order time.Time
	// due is the later of the start and wake times. A queued task cannot be
	// selected, and holds no readier back, before it.
	due time.Time
}

func (s *scheduler) pushWaitingLocked(t *Task) {
	if t.waiting.Load() == s {
		heap.Remove(&s.waiting, t.waitingMark.index)
	}
	// Ownership is visible before reading task state. A concurrent kill can
	// either be detected below or wait for this scheduler to finish insertion.
	// Do not reuse the mark while another scheduler owns it.
	if !t.waiting.CompareAndSwap(nil, s) {
		delete(s.yieldBarriers, t)
		return
	}
	start, wake, seq := t.SchedulingSnapshot()
	if state := t.GetState(); state == task.TaskKilled || state == task.TaskCompleted {
		t.waiting.Store(nil)
		delete(s.yieldBarriers, t)
		return
	}
	t.waitingMark = waitingMark{seq: seq, order: taskScheduleOrder(start, wake), due: start}
	if wake.After(start) {
		t.waitingMark.due = wake
	}
	if s.timesWaits() {
		at := time.Now()
		if t.waitingMark.due.After(at) {
			at = t.waitingMark.due
		}
		t.dispatchWait = &dispatchWait{since: at}
	}
	heap.Push(&s.waiting, t)
}

// removeWaiting takes a finished task out of the heap. A commit that kills a
// task calls it while holding a permit, so it does not wait for a scan:
// receiveLocked drops a finished task, and until then every scan passes it by,
// as it must between the kill and this call.
func (s *scheduler) removeWaiting(t *Task) {
	if !s.mu.TryLock() {
		s.inboxMu.Lock()
		defer s.inboxMu.Unlock()
		s.inbox = append(s.inbox, t)
		return
	}
	defer s.mu.Unlock()
	if t.waiting.Load() == s {
		heap.Remove(&s.waiting, t.waitingMark.index)
		delete(s.yieldBarriers, t)
	}
}

// inWaitingLocked reports whether t is in this scheduler's heap.
func (s *scheduler) inWaitingLocked(t *Task) bool {
	return t.waiting.Load() == s
}

// notDueInWaitingLocked reports whether t is in this scheduler's heap and
// cannot be selected at now. Such a task has never been dispatched from the
// heap, is not ready, and holds no readier back, so the catalog scans skip it.
// A world can hold hundreds of delayed forks; visiting each one on every scan
// kept s.mu held for most of the wall clock.
func (s *scheduler) notDueInWaitingLocked(t *Task, now time.Time) bool {
	return s.inWaitingLocked(t) && t.waitingMark.due.After(now)
}

// waitingOrderLocked returns the key the heap orders t by.
func (s *scheduler) waitingOrderLocked(t *Task) time.Time {
	if s.inWaitingLocked(t) {
		return t.waitingMark.order
	}
	start, wake, _ := t.SchedulingSnapshot()
	if !wake.IsZero() {
		return wake
	}
	return start
}

// eachWaitingLocked visits heap entries from the earliest ordering key on.
// prune receives an entry's key before the entry is visited; when it returns
// true the entry and everything below it in the heap, whose keys are no
// earlier, are left unvisited.
func (s *scheduler) eachWaitingLocked(prune func(order time.Time) bool, visit func(*Task)) {
	if len(s.waiting) == 0 {
		return
	}
	// A depth-first walk needs at most one deferred sibling per level. A
	// heap indexed by int cannot grow deeper than this array.
	var stackBuf [64]int
	stack := stackBuf[:1]
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		t := s.waiting[i]
		if prune(s.waitingOrderLocked(t)) {
			continue
		}
		visit(t)
		for child := 2*i + 1; child <= 2*i+2 && child < len(s.waiting); child++ {
			stack = append(stack, child)
		}
	}
}

// Ready selects tasks ready at now, including resumed catalog tasks. Selection
// does not claim execution: unstarted siblings must remain visible to MOO code.
func (s *scheduler) Ready(now time.Time, catalog []*Task) []*Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emptyBacklogLocked()
	ready := s.readyLocked(now, catalog)
	s.orderBatchLocked(ready)
	s.takeTurns(ready)
	return ready
}

// timesWaits reports whether tasks record why scans leave them waiting.
func (s *scheduler) timesWaits() bool {
	return s.turns != nil || metrics.RuntimeDiagnosticsEnabled()
}

// takeTurns ends the wait of tasks that are about to run.
func (s *scheduler) takeTurns(tasks []*Task) {
	for _, t := range tasks {
		s.turns.started(s, t.backlogMark.sequence, t.dispatchWait, 0)
		t.backlogMark.sequence = 0
	}
}

// ReadyBatch admits arrivals and selects at most one retry-compatible batch.
// Unselected tasks retain their admission order without claiming execution.
func (s *scheduler) ReadyBatch(now time.Time, catalog []*Task) []*Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emptyBacklogLocked()
	ready := s.readyLocked(now, catalog)
	if s.order != nil {
		s.order(ready)
	}
	s.orderBatchLocked(ready)
	if len(ready) == 0 {
		return nil
	}
	n := 1
	if s.retryable(ready[0]) {
		for n < len(ready) && n < s.workers && s.retryable(ready[n]) && !sharesOrder(ready[:n], ready[n]) {
			n++
		}
	}
	s.pending = append(s.pending, ready[n:]...)
	s.takeTurns(ready[:n])
	// Give the caller separate storage: claiming a batch compacts its slice.
	return append([]*Task(nil), ready[:n]...)
}

// Assign each interval to the last observed reason for deferral. Time up
// to the first scan includes the queue order and scheduler wakeup delay.
type dispatchWait struct {
	since   time.Time
	reason  int
	elapsed [dispatchReasons]time.Duration
}

const (
	dispatchDue = iota
	dispatchCapacity
	dispatchAdmission
	dispatchHeld
	dispatchReasons
)

func (d *dispatchWait) mark(now time.Time, reason int) {
	if d == nil {
		return
	}
	if now.After(d.since) {
		d.elapsed[d.reason] += now.Sub(d.since)
		d.since = now
	}
	d.reason = reason
}

func (s *scheduler) markCapacityLocked(tasks []*Task, now time.Time) {
	if s.timesWaits() {
		reason := dispatchCapacity
		if s.admission != nil {
			reason = dispatchAdmission
		}
		for _, t := range tasks {
			t.dispatchWait.mark(now, reason)
		}
	}
}

// Dispatch starts every ready task that can run beside the work already in
// flight and returns how many it started, without waiting for any of them. A
// task that cannot share a batch still runs one at a time, but it no longer
// holds back batchable work: a continuation whose external call finished must
// not wait for an unrelated long slice to end. done runs after each task's
// slice, once the scheduler has released its slot.
func (s *scheduler) Dispatch(now time.Time, catalog []*Task, claim func(*Task) bool, done func(schedulerResult)) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return 0
	}
	if s.index != nil {
		return s.dispatchBacklogLocked(now, claim, done)
	}
	ready := s.readyLocked(now, catalog)
	before := s.inFlight + s.permitWaiters
	start := len(s.pending)
	var behind []*Task
	if s.timesWaits() {
		for _, t := range ready {
			if t.dispatchWait == nil {
				t.dispatchWait = &dispatchWait{since: now}
			}
		}
		for _, t := range s.pending {
			t.dispatchWait.mark(now, dispatchHeld)
		}
	}
	if s.orderReadyLocked(ready) {
		first := ready[:0]
		for _, t := range ready {
			if t.behind {
				t.dispatchWait.mark(now, dispatchHeld)
				behind = append(behind, t)
			} else {
				first = append(first, t)
			}
		}
		clear(ready[len(first):])
		ready = first
	}
	if s.admission != nil && !s.dispatchFullLocked() && len(ready) > 0 {
		ready = s.dispatchAgedScanLocked(now, ready, claim, done)
	}
	if s.order != nil {
		s.order(ready)
	}
	if start == 0 {
		// At most one retained task per input, so compact in place.
		s.pending = ready[:0]
	}
	for i, t := range ready {
		// A worker needs s.mu to release its slot. Once full, keep the
		// remaining admission order without inspecting each task's VM.
		if s.dispatchFullLocked() {
			s.markCapacityLocked(ready[i:], now)
			s.pending = append(s.pending, ready[i:]...)
			break
		}
		if s.waitingAdmissionLocked(t) {
			t.dispatchWait.mark(now, dispatchAdmission)
			s.pending = append(s.pending, t)
			continue
		}
		lane := s.laneOf(t)
		if s.heldLocked(lane) || s.yieldHeldLocked(t) || t.Held() {
			t.dispatchWait.mark(now, dispatchHeld)
			s.pending = append(s.pending, t)
			continue
		}
		s.dispatchLocked(t, lane, claim, done)
	}
	if start == 0 {
		clear(ready[len(s.pending):])
	}
	s.pending = append(s.pending, behind...)
	if len(s.pending) == 0 {
		s.pending = nil
	}
	return s.inFlight + s.permitWaiters - before
}

// dispatchFullLocked reports that no more tasks may be dispatched. Permits
// bound how many slices run, and startLocked finds a worker for every permit, so
// busy workers stop nothing: a slice lends its permit only to work that waits
// for one, so a ready task has to ask. Enough different requests wait once there
// is one for each worker, unless a permit is free. Then they all wait for
// something else, such as their programmers' own limits, and the next task may
// be one that can run.
func (s *scheduler) dispatchFullLocked() bool {
	if s.admission == nil {
		return s.inFlight >= s.workers
	}
	return len(s.parked) >= s.workers && !s.admission.Free()
}

func (s *scheduler) waitingAdmissionLocked(t *Task) bool {
	return len(s.parked) != 0 && s.enoughWaitingLocked(backgroundAdmissionKey(t))
}

// backgroundWaiters keeps a principal's next short tasks at hand, so that one
// can follow another without a pass of the dispatcher between them. Command
// continuations ask one at a time; each grant lets the next one ask. Visitors
// who have not logged in share one key, so theirs ask together as others do.
const backgroundWaiters = 4

func (s *scheduler) enoughWaitingLocked(key admission.Key) bool {
	n := s.parked[key]
	return n >= backgroundWaiters || key.Command && key.Group != admission.Anonymous && n > 0
}

func (s *scheduler) hasParkedLocked(key admission.Key) bool {
	return s.parked[key] > 0
}

// dispatchAgedScanLocked mirrors backlog.each's bounded periodic turn on the
// full-scan Dispatch path so both paths make the same choice.
func (s *scheduler) dispatchAgedScanLocked(now time.Time, ready []*Task, claim func(*Task) bool, done func(schedulerResult)) []*Task {
	seen := make(map[admission.Key]struct{}, len(ready))
	var agedKeys []admission.Key
	var agedDues []uint64
	for _, t := range ready {
		key := backgroundAdmissionKey(t)
		if _, ok := seen[key]; ok || s.enoughWaitingLocked(key) || s.hasParkedLocked(key) {
			continue
		}
		seen[key] = struct{}{}
		agedKeys = append(agedKeys, key)
		agedDues = append(agedDues, t.backlogMark.due)
	}
	aged := s.admission.AgedOrder(agedKeys, agedDues, s.backlog.lastAged)
	if len(aged) == 0 {
		return ready
	}
	for _, aIdx := range aged {
		targetKey := agedKeys[aIdx]
		for i, t := range ready {
			if backgroundAdmissionKey(t) != targetKey {
				continue
			}
			lane := s.laneOf(t)
			if s.heldLocked(lane) || s.yieldHeldLocked(t) || t.Held() {
				t.dispatchWait.mark(now, dispatchHeld)
				continue
			}
			s.dispatchLocked(t, lane, claim, done)
			s.backlog.lastAged = s.admission.Grants()
			return slices.Delete(ready, i, i+1)
		}
	}
	return ready
}

// dispatchLocked starts t or asks for its permit. It reports whether t could be
// claimed.
func (s *scheduler) dispatchLocked(t *Task, lane any, claim func(*Task) bool, done func(schedulerResult)) bool {
	sequence := t.backlogMark.sequence
	t.backlogMark.sequence = 0
	if !claim(t) {
		s.turns.canceled(sequence)
		return false
	}
	s.turns.asked(sequence)
	delete(s.yieldBarriers, t)
	t.keepsOrderMark = false
	if lane != nil {
		s.lanesInFlight[lane] = true
	}
	s.flightSeq++
	s.flights[s.flightSeq] = t
	s.takeOrderLocked(t.backlogMark.order, t)
	item := dispatchItem{task: t, lane: lane, order: t.backlogMark.order, flight: s.flightSeq, claim: claim, done: done, delays: t.dispatchWait, sequence: sequence, due: t.backlogMark.due}
	t.dispatchWait = nil
	if item.delays != nil {
		item.delays.mark(time.Now(), dispatchAdmission)
	}
	if s.admission != nil {
		principal := backgroundAdmissionKey(t)
		start := time.Now()
		// The request is in line before the next task asks, so tasks of one
		// key are served in the order of their places.
		scope, request := s.admission.EnterOrAsk(principal, item.due)
		if request != nil {
			if q := s.orders[item.order]; q != nil {
				q.request = request
			}
			// Wait outside the pool, keeping the hard lane and flight (in
			// particular, the fork-family yield barrier). A few may wait
			// per principal and priority (enoughWaitingLocked), and no
			// worker is kept for any of them.
			if s.parked == nil {
				s.parked = make(map[admission.Key]int)
			}
			s.parked[principal]++
			s.permitWaiters++
			s.wg.Go(func() { s.awaitAdmission(item, request, principal, start) })
			return true
		}
		item.scope = scope
		item.wait = time.Since(start)
	}
	s.turns.started(s, item.sequence, item.delays, item.wait)
	s.startLocked(item)
	return true
}

func (s *scheduler) awaitAdmission(item dispatchItem, request *admission.Request, key admission.Key, start time.Time) {
	ctx, cancel := context.WithCancel(s.ctx)
	item.task.SetCancelFunc(cancel)
	scope, err := request.Enter(ctx)
	cancel()
	item.scope, item.wait = scope, time.Since(start)
	s.mu.Lock()
	if q := s.orders[item.order]; q != nil && q.request == request {
		q.request = nil
	}
	// The dispatcher passed over ready tasks and NextWake left out timers
	// while the requests, or those of this key, were as many as may wait.
	// Nothing else calls it back when one of them stops waiting.
	wasFull, wasEnough := s.dispatchFullLocked(), s.enoughWaitingLocked(key)
	if s.parked[key]--; s.parked[key] == 0 {
		delete(s.parked, key)
	}
	s.permitWaiters--
	reopened := wasFull && !s.dispatchFullLocked() || wasEnough && !s.enoughWaitingLocked(key) && s.backlog.lanes[key] != nil
	if err == nil && s.ctx.Err() == nil {
		// It runs now even if every worker became busy while it waited.
		// Handing the permit back would put it behind slices that ask again
		// every quantum, again and again.
		s.turns.started(s, item.sequence, item.delays, item.wait)
		s.startLocked(item)
		if reopened && s.notify != nil {
			s.notify()
		}
		s.mu.Unlock()
		return
	}
	defer metrics.ObserveRuntime(metrics.BackgroundAdmission, taskRuntimeIdentity(item.task), item.wait, 0)
	scope.Finish()
	if s.leaveOrderLocked(item.order, item.task) {
		reopened = true
	}
	delete(s.flights, item.flight)
	delete(s.lanesInFlight, item.lane)
	item.task.ReleaseAdmission()
	if item.task.GetState() == task.TaskQueued {
		item.task.dispatchWait = item.delays
		if item.delays != nil {
			item.delays.mark(time.Now(), dispatchAdmission)
		}
		// The task never ran, so it keeps its turn.
		s.turns.returned(item.sequence)
		item.task.backlogMark.sequence = item.sequence
		item.task.backlogMark.due = item.due
		s.pending = append(s.pending, item.task)
		if reopened && s.notify != nil {
			s.notify()
		}
		s.mu.Unlock()
		return
	}
	s.turns.canceled(item.sequence)
	s.mu.Unlock()
	item.done(schedulerResult{Task: item.task})
}

func (s *scheduler) runDispatched(w *dispatchWorker, item dispatchItem, cpu *task.CPUWorker) {
	if d := item.delays; d != nil {
		slog.Debug("scheduler dispatch", "task_id", item.task.ID,
			"due_ns", d.elapsed[dispatchDue].Nanoseconds(), "capacity_ns", d.elapsed[dispatchCapacity].Nanoseconds(),
			"admission_ns", d.elapsed[dispatchAdmission].Nanoseconds(),
			"held_ns", d.elapsed[dispatchHeld].Nanoseconds(), "grant_ns", item.wait.Nanoseconds())
	}
	for slices := 1; ; slices++ {
		var err error
		if item.scope != nil {
			item.scope.AllowCarry()
			err = s.runAdmitted(item.task, cpu, item.scope, item.wait)
		} else {
			err = s.run(item.task, cpu)
		}
		carried := item.scope.TakeCarried()
		commit := item.task.TakeCommitYield()
		unheld := commit && s.commitYieldUnheld(item.task)
		var catalog []*Task
		if (!commit || !item.task.FromCommand) && s.catalog != nil && slices < continuationQuantum && err == nil && item.task.GetState() == task.TaskQueued {
			catalog = s.catalog()
		}
		s.mu.Lock()
		delete(s.flights, item.flight)
		// Waiting tasks no longer lend this one their priority.
		item.task.backlogMark.hurried.Store(false)
		_, yielded := s.yieldBarriers[item.task]
		next := item.order
		if yielded {
			next = orderKeyOf(item.task)
		}
		if yielded && err == nil && s.ctx.Err() == nil && slices < continuationQuantum && s.laneOf(item.task) == item.lane && (next == item.order || s.orders[next] == nil) &&
			(unheld || (catalog != nil && (!commit || len(s.flights) == 0) && s.idleForYieldLocked(item.task, catalog))) &&
			s.claimCommitYieldLocked(item.task, item.claim) && s.admitRolloverLocked(&item, carried) {
			// The slot and lane stay taken; the next slice is a new flight.
			if next != item.order {
				s.leaveOrderLocked(item.order, item.task)
				s.takeOrderLocked(next, item.task)
				item.order = next
			}
			s.flightSeq++
			item.flight = s.flightSeq
			s.flights[item.flight] = item.task
			s.mu.Unlock()
			item.done(schedulerResult{Task: item.task, Err: err})
			continue
		}
		if carried {
			item.scope.Finish()
		}
		if yielded && !s.inWaitingLocked(item.task) && item.task.GetState() == task.TaskQueued {
			s.pushWaitingLocked(item.task)
		}
		s.leaveOrderLocked(item.order, item.task)
		delete(s.lanesInFlight, item.lane)
		s.turns.sliceEnded()
		s.releaseLocked(w)
		s.mu.Unlock()
		item.done(schedulerResult{Task: item.task, Err: err})
		return
	}
}

// Give newly runnable work a regular selection even for a chain of yin calls.
const continuationQuantum = 16

func (s *scheduler) admitRolloverLocked(item *dispatchItem, carried bool) bool {
	if s.admission == nil {
		return true
	}
	if carried {
		if item.scope.For(backgroundAdmissionKey(item.task)) {
			item.wait = 0
			return true
		}
		item.scope.Finish()
	}
	start := time.Now()
	item.scope = s.admission.TryEnter(backgroundAdmissionKey(item.task))
	item.wait = time.Since(start)
	if item.scope == nil {
		item.task.ReleaseAdmission()
		return false
	}
	return true
}

// A real suspend(0) yields to all due work, including external completions
// that only the catalog knows about. Do not change lanes or skip admission.
func (s *scheduler) idleForYieldLocked(t *Task, catalog []*Task) bool {
	if len(s.pending) != 0 || s.backlog.size != 0 || len(s.awaiting) != 0 {
		return false
	}
	s.receiveLocked()
	now := time.Now()
	if s.waiting.Len() != 0 && s.waiting.Peek() != t && !s.waitingOrderLocked(s.waiting.Peek()).After(now) {
		return false
	}
	for _, other := range catalog {
		if other == nil || other == t || s.notDueInWaitingLocked(other, now) {
			continue
		}
		if other.PendingReadier(now) == &t.State {
			return false
		}
		if at := other.ReadyDeadline(now); !at.IsZero() && !at.After(now) {
			return false
		}
	}
	return true
}

// commitYieldUnheld reports whether t is a player's command whose slice just
// ended at a yin() that yielded only to commit (task.State.YieldToCommit)
// and no task t forked or resumed holds its next slice back. Background loops
// can roll over only in complete isolation. Under load, one kept running commits far more often, and on
// Mongoose #0:server_started's commits change property slots, which fails
// every concurrent commit that used the property memo (16p aborts 3.7% ->
// 4.1-4.4%, goodput 3-4% lower). Such a yield is not a MOO suspension:
// Toast's yin() returns at once there and the task runs on. Requeued, the task
// gave up its dispatch slot at every commit and queued behind all other ready
// work for one; a yin()-heavy command (hundreds of commits) spent seconds of a
// busy server's time there. Only t's own slices fork or resume tasks, so while
// t is between slices no new readier relation to it can appear. The scan
// of every unfinished task runs only while some task names t as its readier,
// and without the scheduler mutex every readiness scan and slice handoff
// needs.
func (s *scheduler) commitYieldUnheld(t *Task) bool {
	if s.catalog == nil || !t.FromCommand {
		return false
	}
	if !t.MayHoldReadier() {
		return true
	}
	if s.index != nil && s.index.HoldsFiled(&t.State) {
		return false
	}
	now := time.Now()
	for _, other := range s.catalog() {
		if other != nil && other.PendingReadier(now) == &t.State {
			return false
		}
	}
	return true
}

// claimCommitYieldLocked claims t's next slice for the worker that ran the
// last one, keeping its slot and lane, when every other rule a requeued task
// meets still lets it run now: it is queued and due, no slice of its fork
// family that was running when it yielded is still running, and nothing holds
// it. The slice still goes through admission.
func (s *scheduler) claimCommitYieldLocked(t *Task, claim func(*Task) bool) bool {
	if t.GetState() != task.TaskQueued {
		return false
	}
	now := time.Now()
	if deadline := t.ReadyDeadline(now); deadline.IsZero() || deadline.After(now) {
		return false
	}
	if s.yieldHeldLocked(t) || t.Held() || !claim(t) {
		return false
	}
	if s.inWaitingLocked(t) {
		heap.Remove(&s.waiting, t.waitingMark.index)
	}
	delete(s.yieldBarriers, t)
	t.keepsOrderMark = false
	return true
}

// soloLane is shared by every task that cannot share a batch.
type soloLane struct{}

// laneOf returns nil for a task that runs beside any other work, and otherwise
// the lane in which it runs one at a time.
func (s *scheduler) laneOf(t *Task) any {
	if s.retryable(t) {
		return nil
	}
	return soloLane{}
}

// heldLocked reports whether dispatched work in flight occupies lane.
// dispatchFullLocked answers for the workers.
func (s *scheduler) heldLocked(lane any) bool {
	return lane != nil && s.lanesInFlight[lane]
}

// SetCatalog is configured at runtime construction, before dispatch starts.
func (s *scheduler) SetCatalog(catalog func() []*Task) { s.catalog = catalog }

func (s *scheduler) readyLocked(now time.Time, catalog []*Task) []*Task {
	s.receiveLocked()
	// Eval and batch callers use this scan without Dispatch. A finished yield
	// barrier must not keep its task, VM locals and context alive on those paths.
	for t := range s.yieldBarriers {
		if t.GetState() != task.TaskQueued {
			delete(s.yieldBarriers, t)
		}
	}
	blocked := s.blockedReadiersLocked(now, catalog)
	s.holdBlockedBacklogLocked(blocked)
	// Compact the previous admissions in place. Held tasks get separate
	// storage so new arrivals can still follow all previous admissions.
	admitted := s.pending[:0]
	var held []*Task
	seen := make(map[int64]bool, len(s.pending))
	for _, t := range s.pending {
		if t.GetState() == task.TaskQueued && !seen[t.ID] {
			if deadline := t.ReadyDeadline(now); blocked[&t.State] || deadline.IsZero() || deadline.After(now) {
				held = append(held, t)
			} else {
				admitted = append(admitted, t)
			}
			seen[t.ID] = true
		}
	}
	clear(s.pending[len(admitted):])
	if len(admitted) == 0 {
		admitted = nil
	}
	s.pending = held
	var ready []*Task
	for s.waiting.Len() > 0 {
		t := s.waiting.Peek()
		if s.waitingOrderLocked(t).After(now) {
			break
		}
		t.becameReady(t.waitingMark.order, t.waitingMark.seq)
		heap.Pop(&s.waiting) // clears the mark
		if t.GetState() == task.TaskQueued && !seen[t.ID] {
			if deadline := t.ReadyDeadline(now); blocked[&t.State] || deadline.IsZero() || deadline.After(now) {
				s.pending = append(s.pending, t)
			} else {
				ready = append(ready, t)
			}
			seen[t.ID] = true
		}
	}
	found := len(ready)
	for _, t := range catalog {
		if t == nil || seen[t.ID] || blocked[&t.State] || s.notDueInWaitingLocked(t, now) {
			continue
		}
		if wake, parked := t.ParkedWake(); parked && (wake.IsZero() || wake.After(now)) {
			continue
		}
		if deadline := t.ReadyDeadline(now); deadline.IsZero() || deadline.After(now) {
			continue
		}
		_, wake, seq := t.SchedulingSnapshot()
		if at := t.ExecReadyTime(); !at.IsZero() {
			wake = at
		} else if wake.IsZero() {
			wake = now
		}
		if t.ResumeDue(now) {
			t.becameReady(wake, seq)
			ready = append(ready, t)
			seen[t.ID] = true
			continue
		}
		if state, saved := t.catalogContinuation(); state == task.TaskQueued && saved {
			t.becameReady(wake, seq)
			ready = append(ready, t)
			seen[t.ID] = true
		}
	}
	// The catalog is a map.
	slices.SortFunc(ready[found:], func(a, b *Task) int { return cmp.Or(a.orderMark.compare(b.orderMark), cmp.Compare(a.ID, b.ID)) })
	// Toast admits completed external tasks at time zero, ahead of waiting
	// forks. Preserve the existing order of all other work; re-sorting ordinary
	// resumptions by their old StartTime can repeatedly overtake fresh forks.
	var completions map[*Task]time.Time
	for _, t := range ready {
		if at := t.ExecReadyTime(); !at.IsZero() {
			if completions == nil {
				completions = make(map[*Task]time.Time)
			}
			completions[t] = at
		}
	}
	if len(completions) != 0 {
		sort.SliceStable(ready, func(i, j int) bool {
			a, aok := completions[ready[i]]
			b, bok := completions[ready[j]]
			if !aok {
				return false
			}
			return !bok || a.Before(b)
		})
	}
	// Toast appends newly admitted work to an existing background queue. Its
	// time-zero external completion priority does not displace admitted work.
	ready = append(admitted, ready...)
	s.backlog.number(ready)
	s.backlog.number(s.pending)
	slices.SortFunc(ready, func(a, b *Task) int { return cmp.Compare(a.backlogMark.sequence, b.backlogMark.sequence) })
	s.refreshBackgroundQueueUsageLocked(ready)
	return ready
}

// A task that forked/resumed ready work and yielded must observe that work's
// next completed slice. Unrelated tasks remain eligible for optimistic batches.
func (s *scheduler) blockedReadiersLocked(now time.Time, catalog []*Task) map[*task.State]bool {
	var blocked map[*task.State]bool
	visit := func(t *Task) {
		if t == nil {
			return
		}
		if readier := t.PendingReadier(now); readier != nil {
			if blocked == nil {
				blocked = make(map[*task.State]bool)
			}
			blocked[readier] = true
		}
	}
	for readier := range s.backlog.readiers {
		if state := readier.GetState(); state == task.TaskCompleted || state == task.TaskKilled {
			// It never runs again, so nothing has to hold it back.
			delete(s.backlog.readiers, readier)
			continue
		}
		if blocked == nil {
			blocked = make(map[*task.State]bool)
		}
		blocked[readier] = true
	}
	for _, t := range s.pending {
		visit(t)
	}
	// A heap entry that is not due holds no readier back, and neither does
	// anything ordered after it.
	s.eachWaitingLocked(func(order time.Time) bool { return order.After(now) }, visit)
	for _, t := range catalog {
		if t != nil && !s.notDueInWaitingLocked(t, now) {
			visit(t)
		}
	}
	return blocked
}

// NextWake includes queued heap work, retained batches and timed/resumed VMs.
// It does not mutate readiness or consume change notifications.
func (s *scheduler) NextWake(now time.Time, catalog []*Task) time.Time {
	return s.NextWakeWithParked(now, catalog, time.Time{})
}

// NextWakeWithParked is NextWake for a catalog without its sleeping tasks,
// whose earliest deadline is parked. That task can turn out to be held when
// its deadline comes; the scan then visits it like any other awake task.
func (s *scheduler) NextWakeWithParked(now time.Time, catalog []*Task, parked time.Time) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.receiveLocked()
	if s.dispatchFullLocked() {
		// Every task is held behind the work in flight, and that work's
		// completion requests the next scan.
		return time.Time{}
	}
	blocked := s.blockedReadiersLocked(now, catalog)
	next := parked
	visit := func(t *Task, lane any) {
		// Read the synchronized deadline before inspecting VM-derived lanes.
		// Logical suspension/requeue can precede the physical VM handoff; an
		// active or admission-reserved task has no deadline and is unsafe to
		// classify. Dispatch claims and ReleaseExecution share s.mu, keeping
		// the VM handoff ordered with this scan.
		at := t.ReadyDeadline(now)
		if at.IsZero() {
			return
		}
		// A task held behind dispatched work is woken by that work's completion,
		// not by a timer that would fire immediately and select nothing.
		if blocked[&t.State] || s.heldLocked(lane) || s.yieldHeldLocked(t) || s.orderHeldLocked(t) {
			return
		}
		// A held task is woken by its signal's scan request, not a timer. A
		// due task whose programmer has enough requests waiting is asked for
		// when one of them is granted (awaitAdmission). One that is not due
		// yet keeps its timer, so that it has its place by then.
		if t.Held() || !at.After(now) && s.waitingAdmissionLocked(t) {
			return
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	look := func(t *Task) {
		// Only a task with a deadline has a VM that is safe to classify.
		if !t.ReadyDeadline(now).IsZero() {
			visit(t, s.laneOf(t))
		}
	}
	// A task's deadline is never earlier than its ordering key, so an entry
	// keyed at or after the earliest wake found, and everything below it,
	// cannot bring the wake forward.
	s.eachWaitingLocked(func(order time.Time) bool { return !next.IsZero() && !order.Before(next) }, look)
	for _, t := range s.pending {
		look(t)
	}
	s.backlog.each(nil, s.enoughWaitingLocked, nil, func(t *Task) bool {
		visit(t, t.backlogMark.exclude)
		return next.IsZero() || next.After(now)
	})
	for _, t := range catalog {
		// Fresh direct foreground tasks live in the catalog but are dispatched
		// by their caller. Only saved continuations use catalog admission. A
		// task in the heap was considered above.
		if t == nil || s.inWaitingLocked(t) {
			continue
		}
		if wake, parked := t.ParkedWake(); parked && (wake.IsZero() || !next.IsZero() && !wake.Before(next)) {
			continue
		}
		if state, saved := t.catalogContinuation(); state == task.TaskSuspended || saved {
			look(t)
		}
	}
	return next
}

// Plan partitions tasks into optimistic retry-safe batches.
func (s *scheduler) Plan(ready []*Task) [][]*Task {
	if s.workers <= 1 {
		out := make([][]*Task, 0, len(ready))
		for _, t := range ready {
			out = append(out, []*Task{t})
		}
		return out
	}
	// Another Ready scan can rewrite the order keys that sharesOrder
	// reads until these tasks are claimed at dispatch.
	s.mu.Lock()
	defer s.mu.Unlock()
	var out [][]*Task
	for _, t := range ready {
		if !s.retryable(t) {
			out = append(out, []*Task{t})
			continue
		}
		if len(out) == 0 || len(out[len(out)-1]) >= s.workers || !s.retryable(out[len(out)-1][0]) || sharesOrder(out[len(out)-1], t) {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], t)
	}
	return out
}

// Run dispatches a batch and returns results in input order.
func (s *scheduler) Run(batch []*Task) []schedulerResult {
	results := make(chan schedulerResult, len(batch))
	sent := 0
dispatch:
	for _, t := range batch {
		select {
		case s.work <- workItem{task: t, results: results}:
			sent++
		case <-s.ctx.Done():
			break dispatch
		}
	}

	ordered := make([]schedulerResult, len(batch))
	for i, t := range batch[sent:] {
		t.ReleaseAdmission()
		ordered[sent+i] = schedulerResult{Task: t, Err: s.ctx.Err()}
	}

	// An accepted item always publishes its actual worker result.
	byID := make(map[int64]schedulerResult, sent)
	for range sent {
		result := <-results
		byID[result.Task.ID] = result
	}
	for i, t := range batch[:sent] {
		ordered[i] = byID[t.ID]
	}
	return ordered
}

type taskQueue []*Task

func taskScheduleOrder(start, wake time.Time) time.Time {
	if !wake.IsZero() {
		return wake
	}
	return start
}

func taskScheduleLess(a time.Time, aSeq int64, b time.Time, bSeq int64) bool {
	if a.Equal(b) {
		return aSeq < bSeq
	}
	return a.Before(b)
}

func (q taskQueue) Len() int { return len(q) }
func (q taskQueue) Less(i, j int) bool {
	a, b := &q[i].waitingMark, &q[j].waitingMark
	return taskScheduleLess(a.order, a.seq, b.order, b.seq)
}
func (q taskQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].waitingMark.index = i
	q[j].waitingMark.index = j
}
func (q *taskQueue) Push(x any) {
	t := x.(*Task)
	t.waitingMark.index = len(*q)
	*q = append(*q, t)
}

// Pop hands the last task to container/heap and clears its slot. The scheduler
// outlives any one drain, so a slot left populated past len would keep the
// popped task, and everything it reaches, alive until a later push reuses it.
func (q *taskQueue) Pop() any {
	old := *q
	n := len(old)
	x := old[n-1]
	old[n-1] = nil
	*q = old[:n-1]
	x.waitingMark = waitingMark{}
	x.waiting.Store(nil)
	return x
}
func (q taskQueue) Peek() *Task {
	if len(q) == 0 {
		return nil
	}
	return q[0]
}
