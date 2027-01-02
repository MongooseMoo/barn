// Package engine owns MOO evaluation, verb execution, task lifecycle, retry,
// and runtime garbage-collection coordination.
package engine

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine/internal/finalization"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// Runtime manages task and VM execution.
type Runtime struct {
	readHints               readHints
	taskManager             *TaskManager
	lifecycle               finalization.Coordinator
	scheduler               *scheduler
	admission               *admission.Controller
	inputAdmissionContext   context.Context
	closeInputAdmission     context.CancelFunc
	leasedTasks             map[int64]*Task // includes direct tasks absent from the catalog
	lastStandaloneLeaseID   int64           // negative execution keys, under mu
	admissionRoots          map[*admissionRoot][]types.Value
	gcHandshake             atomic.Bool      // a deferred sweep asks running VMs to park
	gcRelease               chan struct{}    // closed when that sweep releases them; under mu
	gcParkChanged           chan struct{}    // coalesced parked-set and lease progress; under mu
	gcParked                map[int64]*vm.VM // task id -> VM parked at its tick checkpoint; under mu
	gcYielding              map[int64]*vm.VM // task id -> VM at its tick checkpoint waiting for a turn; under mu
	pauses                  pauseLog
	nextTaskID              int64
	registry                *builtins.Registry
	metrics                 Recorder
	uncaughtExceptions      atomic.Int64
	emergencyMode           atomic.Bool // Eval roots inputs the way Toast's emergency mode does
	session                 *builtins.Session
	store                   *dbstore.Store
	pendingFinalizationSink func([]types.Value)
	taskLineSender          func(types.ObjID, string, *metrics.Command)
	tracebackSender         func(types.ObjID, types.Result, *metrics.Command)
	taskOutputFlusher       func(types.ObjID, string)
	options                 config.Options
	replayDir               string
	replayMu                sync.Mutex
	gateHolds               gateHoldStats
	slowTimelines           slowTimelines
	mu                      sync.Mutex
	ctx                     context.Context
	sliceParents            []context.Context
	cancel                  context.CancelFunc
}

const ambiguousExecutionOwnerID int64 = -1 << 63

// NewRuntime creates an execution runtime with default options.
func NewRuntime(store *dbstore.Store) *Runtime {
	return NewRuntimeWithOptions(store, config.DefaultOptions())
}

// NewRuntimeWithOptions creates an execution runtime with the supplied options.
func NewRuntimeWithOptions(store *dbstore.Store, options config.Options) *Runtime {
	return newRuntimeWithWorkerCount(store, options, runtime.GOMAXPROCS(0))
}

func newRuntimeWithWorkerCount(store *dbstore.Store, options config.Options, workerCount int) *Runtime {
	registry, err := builtins.NewRegistryFromDescriptors(options.Capabilities(), vm.Descriptors())
	if err != nil {
		panic(err)
	}
	return newRuntimeWithRegistry(store, options, workerCount, registry)
}

// NewRuntimeWithRegistry binds runtime execution to an already constructed
// immutable registry. Embedders supply all descriptors before this boundary.
func NewRuntimeWithRegistry(store *dbstore.Store, options config.Options, registry *builtins.Registry) *Runtime {
	return newRuntimeWithRegistry(store, options, runtime.GOMAXPROCS(0), registry)
}

func newRuntimeWithRegistry(store *dbstore.Store, options config.Options, workerCount int, registry *builtins.Registry) *Runtime {
	if registry == nil {
		panic("runtime requires a builtin registry")
	}
	if workerCount < 1 {
		workerCount = 1
	}
	// Attaching and detaching every slice under a single parent serializes
	// all workers on that context's child map. Spread the children over
	// runtime-owned roots, all cancelled synchronously on shutdown.
	parents := make([]context.Context, workerCount)
	stops := make([]context.CancelFunc, workerCount)
	for i := range parents {
		parents[i], stops[i] = context.WithCancel(context.Background())
	}
	ctx := parents[0]
	inputContext, closeInput := context.WithCancel(ctx)
	manager := NewTaskManager()

	s := &Runtime{
		inputAdmissionContext: inputContext,
		closeInputAdmission:   closeInput,
		taskManager:           manager,
		lifecycle:             finalization.NewCoordinator(),
		nextTaskID:            1,
		registry:              registry,
		store:                 store,
		options:               options,
		ctx:                   ctx,
		sliceParents:          parents,
		cancel: func() {
			for _, stop := range stops {
				stop()
			}
		},
	}
	host := builtins.Host{TaskManager: manager, RuntimeContext: ctx}
	host.BackgroundQueueUsage = func(owner types.ObjID) (int64, bool) {
		return s.scheduler.backgroundQueuePosition(owner)
	}
	host.WithQueueSlot = func(execution *builtins.Execution, programmer types.ObjID, enqueue func()) bool {
		return manager.withBackgroundQueueSlot(execution.StoreTxn, programmer, enqueue)
	}
	host.VerbCaller = func(objID types.ObjID, verbName string, args []types.Value, execution *builtins.Execution) types.Result {
		var tc *task.Context
		if execution != nil {
			tc = execution.Context
		}
		player := types.ObjNothing
		if tc != nil {
			player = tc.Player
			if player == types.ObjNothing {
				player = tc.Programmer
			}
		}
		if tc != nil && execution.Task != nil && tc.StoreTxn != nil && !tc.StoreTxn.IsDirect() {
			return s.CallVerbInContext(objID, verbName, args, execution)
		}
		// A no-transaction recycle context needs standalone server-hook semantics,
		// but inherits the sweep barrier instead of acquiring vmStartMu. Transaction
		// contexts retain CallVerbInContext's shared transaction/caller semantics;
		// that path handles sweep ownership itself.
		if s.isSweepOwnedContext(tc) {
			return s.callVerbWithArgstr(types.NewObj(objID), verbName, args, types.ObjNothing, "", vmOwnershipSweep, 0, nil)
		}
		if ownerID, claimed, attributable := s.executionContextClaim(tc); claimed {
			if !attributable {
				ownerID = ambiguousExecutionOwnerID
			}
			return s.callVerbWithArgstr(types.NewObj(objID), verbName, args, player, "", vmOwnershipExecution, ownerID, tc.Admission)
		}
		return s.CallVerb(objID, verbName, args, player)
	}
	host.RunGC = func(execution *builtins.Execution, beforeSweep func() bool) error {
		ctx := execution.Context
		// A recycle hook may call run_gc() while its owning sweep is still active.
		// Re-entry is a successful no-op; blocking here would self-deadlock.
		if !s.lifecycle.SweepMu.TryLock() {
			return nil
		}
		pause := s.beginPause(PauseRunGC, time.Now())
		defer pause.finish()
		defer s.lifecycle.SweepMu.Unlock()
		s.lifecycle.VMStartMu.Lock()
		defer s.lifecycle.VMStartMu.Unlock()
		defer pause.release()
		pause.reached()

		current := execution.Task
		if ownerID, claimed, attributable := s.executionContextClaim(ctx); claimed && !attributable {
			return nil
		} else if claimed {
			current = &task.State{ID: ownerID}
		}
		siblingAnon, ok := s.collectExplicitGlobalGCSiblingRefs(current)
		if !ok {
			return nil
		}
		// resume() hands its value to the target only when this transaction
		// commits; until then the staged row is the value's only holder.
		if ctx != nil {
			ctx.StoreTxn.VisitStagedTaskRowValues(func(value types.Value) {
				types.CollectAnonymousRefs(value, siblingAnon, true)
			})
		}
		if !beforeSweep() {
			return nil
		}
		renewTransaction := func() error {
			if ctx == nil {
				return nil
			}
			next, publishedWrites, errCode := ctx.StoreTxn.CommitAndRenew()
			if errCode != types.E_NONE {
				return errors.New(errCode.String())
			}
			ctx.StoreTxn = next
			if publishedWrites || ctx.LiveStoreMutated {
				ctx.LiveStoreMutated = true
				next.MarkLiveMutated()
			}
			if publishedWrites {
				if execution.Task != nil {
					execution.Task.CreatedForks = nil
				}
				builtins.FlushPendingEffects(execution)
			}
			return nil
		}
		if err := renewTransaction(); err != nil {
			return err
		}
		s.acquireSweepContext(ctx)
		defer s.releaseSweepContext(ctx)
		vm.AutoRecycleOrphanAnonymousSince(store, s.session, execution, 0, siblingAnon)
		return renewTransaction()
	}
	// Barn's tracing collector has two stable externally observable sets rather
	// than Toast's incremental seven-color work queues. Report live anonymous
	// objects as green and currently collectible objects as white; the remaining
	// colors are genuine empty sets, not fabricated substitutes.
	host.AnonymousGCStats = func() builtins.AnonymousGCStats {
		reachable := store.PersistentAnonymousReachability()
		return builtins.AnonymousGCStats{
			Green: int64(len(reachable)),
			White: int64(len(store.AnonymousRecycleCandidates(reachable, 0))),
		}
	}
	s.session = builtins.NewSession(registry, host)
	manager.coverage = s.session.Coverage()
	s.scheduler = newWorkerScheduler(workerCount, taskIsConflictRetryable, s.runTaskOnWorker)
	s.scheduler.index = manager
	s.scheduler.SetCatalog(func() []*Task { return manager.Awake(time.Now()) })
	if store != nil {
		manager.SetTaskRows(store)
		store.SetTaskSchedulingObserver(s.applyTaskRows)
	}
	limit := options.AdmissionLimit
	if limit == 0 {
		limit = workerCount
	}
	s.admission = admission.New(admission.Options{Limit: limit, PrincipalLimit: options.AdmissionPrincipalLimit,
		InputWeight: options.AdmissionInputWeight, BackgroundWeight: options.AdmissionBackgroundWeight,
		AnonymousWeight: options.AdmissionAnonymousWeight, SystemWeight: options.AdmissionSystemWeight})
	s.scheduler.admission = s.admission
	s.scheduler.backlog.grants = s.admission.Grants
	s.scheduler.notify = manager.NotifyScheduleChange
	s.scheduler.runAdmitted = s.runTaskWithGrant
	s.scheduler.SetOrdering(func(tasks []*Task) { orderByAdmission(s.admission, tasks) })
	go s.runDeferredGCMaintenance()

	return s
}

// orderByAdmission sorts ready tasks by their principals' service, keeping the
// admission order of tasks that rank equally.
func orderByAdmission(controller *admission.Controller, tasks []*Task) {
	keys := make([]admission.Key, len(tasks))
	for i, t := range tasks {
		keys[i] = backgroundAdmissionKey(t)
	}
	order := controller.Order(keys)
	before := append([]*Task(nil), tasks...)
	for i, j := range order {
		tasks[i] = before[j]
	}
}

// Registry returns the runtime's shared builtin dispatch registry.
func (s *Runtime) Registry() *builtins.Registry { return s.registry }

// Session returns the runtime's mutable builtin session so the owning server
// can wire process capabilities and manage session state.
func (s *Runtime) Session() *builtins.Session { return s.session }

// maxTaskID is the largest task id a checkpoint may hold. Toast reads every
// saved task id with "%d" into a C int (tasks.cc read_task_queue) and draws its
// own ids from lrand48 (new_task_id), so its ids are 1..2^31-1.
const maxTaskID = math.MaxInt32

// newTaskID allocates the next task id. Every task in the server is born here,
// which makes it the one place worth counting them. The counter starts above
// the highest loaded id (task_load.go), wraps to 1 after maxTaskID, and skips
// ids the catalog still holds, such as a loaded queued or suspended task.
func (s *Runtime) newTaskID() int64 {
	for {
		id := atomic.AddInt64(&s.nextTaskID, 1)
		if id > maxTaskID {
			atomic.CompareAndSwapInt64(&s.nextTaskID, id, 0)
			continue
		}
		if s.taskManager.GetTask(id) == nil {
			return id
		}
	}
}

// LastTaskID returns the number of the newest task.
func (s *Runtime) LastTaskID() int64 { return atomic.LoadInt64(&s.nextTaskID) }

// StartAfterTask numbers new tasks from the one after id. Call it before any
// task is loaded.
func (s *Runtime) StartAfterTask(id int64) { atomic.StoreInt64(&s.nextTaskID, id) }

// TaskSummary identifies an unfinished task in diagnostic logs.
type TaskSummary struct {
	ID         int64       `json:"task_id"`
	Verb       string      `json:"verb"`
	This       types.ObjID `json:"this"`
	Programmer types.ObjID `json:"programmer"`
	State      string      `json:"state"`
}

// UnfinishedTaskSummaries describes the tasks TaskManager.Unfinished reports,
// oldest (lowest ID) first. Each task's fields are read under its lock.
func (s *Runtime) UnfinishedTaskSummaries() []TaskSummary {
	tasks := s.taskManager.Unfinished()
	summaries := make([]TaskSummary, 0, len(tasks))
	for _, t := range tasks {
		t.Mu.RLock()
		summaries = append(summaries, TaskSummary{
			ID: t.ID, Verb: t.VerbName, This: t.This, Programmer: t.Programmer, State: t.Status.String(),
		})
		t.Mu.RUnlock()
	}
	slices.SortFunc(summaries, func(a, b TaskSummary) int { return cmp.Compare(a.ID, b.ID) })
	return summaries
}

// LiveTaskCount reports how many tasks the runtime is currently holding.
func (s *Runtime) LiveTaskCount() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(s.taskManager.Len())
}

func (s *Runtime) acquireTaskExecution(t *Task) bool {
	_, acquired := s.startTaskExecution(t, false)
	return acquired
}

func (s *Runtime) startTaskExecution(t *Task, standalone bool) (int64, bool) {
	if s.lifecycle.ExecutionStartObserver != nil {
		s.lifecycle.ExecutionStartObserver()
	}
	s.lifecycle.VMStartMu.Lock()
	defer s.lifecycle.VMStartMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !t.StartExecution() {
		return 0, false
	}
	leaseID := t.ID
	if standalone {
		leaseID = s.standaloneLeaseLocked()
	}
	s.lifecycle.ExecutingTasks[leaseID]++
	if s.leasedTasks == nil {
		s.leasedTasks = make(map[int64]*Task)
	}
	s.leasedTasks[leaseID] = t
	return leaseID, true
}

// standaloneLeaseLocked returns an unused lease key that is no task's number.
// Keep public task IDs unchanged. Negative lease keys belong to
// standalone executions, apart from the ambiguous-owner sentinel.
func (s *Runtime) standaloneLeaseLocked() int64 {
	for {
		s.lastStandaloneLeaseID--
		if s.lastStandaloneLeaseID == ambiguousExecutionOwnerID {
			s.lastStandaloneLeaseID = -1
		}
		if s.lifecycle.ExecutingTasks[s.lastStandaloneLeaseID] == 0 {
			return s.lastStandaloneLeaseID
		}
	}
}

// leaseKey is the key t's execution lease is held under, and of t in the indexes
// of unfinished tasks. It changes under State.Mu and the indexes' own lock.
func (t *Task) leaseKey() int64 { return cmp.Or(t.lease, t.ID) }

// giveUpTaskNumber frees the number of a task whose last slice has run and is
// being reported, for the hook that reports it. The slice keeps its execution
// lease, under a key of its own. It returns false, changing nothing, for a task
// that goes on after the slice.
func (s *Runtime) giveUpTaskNumber(t *Task) bool {
	if state := t.GetState(); t.ID == 0 || state != task.TaskRunning && state != task.TaskKilled {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.lease != 0 {
		return true
	}
	if s.lifecycle.ExecutingTasks[t.ID] != 1 || s.leasedTasks[t.ID] != t {
		return false
	}
	s.taskManager.giveUpNumber(t, s.standaloneLeaseLocked())
	delete(s.lifecycle.ExecutingTasks, t.ID)
	delete(s.leasedTasks, t.ID)
	s.lifecycle.ExecutingTasks[t.lease] = 1
	s.leasedTasks[t.lease] = t
	return true
}

// A fresh task never exposed its VM to a readiness scan. If it completed
// without any readier relationships, clearing its lease cannot make it or
// another task ready. All other handoffs must happen between scans.
func (s *Runtime) releaseSliceExecution(t *Task, fresh bool) {
	if fresh && t.GetState() == task.TaskCompleted && !t.MayHoldReadier() && t.Readier() == nil {
		s.mu.Lock()
		s.releaseTaskExecutionLocked(t.leaseKey())
		s.mu.Unlock()
		return
	}
	s.releaseTaskExecution(t.leaseKey())
}

func (s *Runtime) releaseTaskExecution(taskID int64) {
	// Readiness scans can be long. Wait for them before taking the runtime
	// mutex, so this handoff cannot stall unrelated VM starts and GC roots.
	s.scheduler.mu.Lock()
	defer s.scheduler.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseTaskExecutionLocked(taskID)
}

func (s *Runtime) releaseTaskExecutionLocked(taskID int64) {
	if count := s.lifecycle.ExecutingTasks[taskID]; count > 1 {
		s.lifecycle.ExecutingTasks[taskID] = count - 1
	} else {
		delete(s.lifecycle.ExecutingTasks, taskID)
		if t := s.leasedTasks[taskID]; t != nil {
			t.SetExecutionActive(false)
		}
		delete(s.leasedTasks, taskID)
		s.taskManager.NotifyScheduleChange()
	}
	s.notifyGCLeaseChangeLocked()
}

// acquireInheritedTaskExecution records a synchronously nested standalone VM
// under an execution lease that already passed vmStartMu. It must not acquire
// vmStartMu again, but the extra refcount makes run_gc fail closed while both
// the outer and inner VMs both hold roots for the same task.
func (s *Runtime) acquireInheritedTaskExecution(taskID int64) {
	s.mu.Lock()
	s.lifecycle.ExecutingTasks[taskID]++
	s.mu.Unlock()
}

func (s *Runtime) acquireExecutionContext(ctx *task.Context, taskID int64) {
	if ctx == nil {
		return
	}
	s.mu.Lock()
	owners := s.lifecycle.ExecutionContexts[ctx]
	owners.Acquire(taskID)
	s.lifecycle.ExecutionContexts[ctx] = owners
	s.mu.Unlock()
}

func (s *Runtime) releaseExecutionContext(ctx *task.Context, taskID int64) {
	if ctx == nil {
		return
	}
	s.mu.Lock()
	if owners, ok := s.lifecycle.ExecutionContexts[ctx]; ok {
		if owners.Release(taskID) {
			delete(s.lifecycle.ExecutionContexts, ctx)
		} else {
			s.lifecycle.ExecutionContexts[ctx] = owners
		}
	}
	s.mu.Unlock()
}

func (s *Runtime) executionContextOwner(ctx *task.Context) (int64, bool) {
	ownerID, claimed, attributable := s.executionContextClaim(ctx)
	return ownerID, claimed && attributable
}

// executionContextClaim distinguishes an unowned context from one whose
// physical execution owner is ambiguous. Ambiguity makes global GC a
// successful no-op; treating it as absent could fall back to ctx.Task and
// exclude the wrong sole lease.
func (s *Runtime) executionContextClaim(ctx *task.Context) (ownerID int64, claimed, attributable bool) {
	if ctx == nil {
		return 0, false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lifecycle.ExecutionContexts[ctx].Claim()
}

func (s *Runtime) acquireSweepContext(ctx *task.Context) {
	if ctx == nil {
		return
	}
	s.mu.Lock()
	s.lifecycle.SweepContexts[ctx]++
	s.mu.Unlock()
}

func (s *Runtime) releaseSweepContext(ctx *task.Context) {
	if ctx == nil {
		return
	}
	s.mu.Lock()
	if count := s.lifecycle.SweepContexts[ctx]; count > 1 {
		s.lifecycle.SweepContexts[ctx] = count - 1
	} else {
		delete(s.lifecycle.SweepContexts, ctx)
	}
	s.mu.Unlock()
}

func (s *Runtime) isSweepOwnedContext(ctx *task.Context) bool {
	if ctx == nil {
		return false
	}
	s.mu.Lock()
	owned := s.lifecycle.SweepContexts[ctx] > 0
	s.mu.Unlock()
	return owned
}

func (s *Runtime) populateContextDependencies(ctx *task.Context) {
	if ctx == nil {
		return
	}
	ctx.Store = s.store
	ctx.StoreTxn = s.store.DirectTxn()
	ctx.RuntimeOptions = s.options
}

// Stop cancels runtime-owned task contexts.
func (s *Runtime) Stop() {
	s.cancel()
	s.scheduler.Stop()
	<-s.lifecycle.MaintenanceDone
}

// BeginShutdown closes ordinary finalization ownership and returns a channel
// that closes after every admitted producer has published either pending roots
// or a complete task-owned suspended state.
func (s *Runtime) BeginShutdown(exec *vm.VM) <-chan struct{} {
	var callerRoots []types.Value
	if exec != nil && (exec.Context == nil || !exec.Context.DeferredGC) {
		callerRoots = vm.CollectPendingFinalizationValues(s.store, exec)
	}
	return s.BeginShutdownWithRoots(callerRoots)
}

// BeginShutdownWithRoots closes ordinary finalization ownership using roots
// supplied by the active execution, without exposing its concrete VM to the
// server lifecycle layer.
func (s *Runtime) BeginShutdownWithRoots(callerRoots []types.Value) <-chan struct{} {
	s.lifecycle.Mu.Lock()
	ready := s.lifecycle.ShutdownReady
	if s.lifecycle.ShutdownPublished {
		s.lifecycle.Mu.Unlock()
		s.appendPendingFinalizations(callerRoots)
		return ready
	}
	s.lifecycle.PendingShutdownRoots = append(s.lifecycle.PendingShutdownRoots, callerRoots...)
	s.lifecycle.ShutdownRequested.Store(true)
	publish := s.canPublishShutdownLocked()
	if publish {
		s.lifecycle.ShutdownPublishing = true
	}
	s.lifecycle.Mu.Unlock()
	if publish {
		s.publishShutdown()
	}
	return ready
}

// beginFinalizationProducer reports whether the caller must finish the
// producer. After shutdown publication, roots go directly to the sink.
func (s *Runtime) beginFinalizationProducer() bool {
	s.lifecycle.ActiveFinalizationProducers.Add(1)
	if !s.ShutdownRequested() {
		return true
	}
	// A publisher may have passed its last zero check before the increment.
	s.lifecycle.Mu.Lock()
	defer s.lifecycle.Mu.Unlock()
	if s.lifecycle.ShutdownPublished {
		s.lifecycle.ActiveFinalizationProducers.Add(-1)
		return false
	}
	return true
}

func (s *Runtime) finishFinalizationProducer() {
	left := s.lifecycle.ActiveFinalizationProducers.Add(-1)
	if left < 0 {
		s.lifecycle.ActiveFinalizationProducers.Add(1)
		panic("engine finalization producer underflow")
	}
	// BeginShutdown stores the request before reading the count. Either
	// it sees zero, or the last producer sees the request and rechecks
	// publication under Mu, accounting for any producer that joined.
	if left != 0 || !s.ShutdownRequested() {
		return
	}
	s.lifecycle.Mu.Lock()
	publish := s.canPublishShutdownLocked()
	if publish {
		s.lifecycle.ShutdownPublishing = true
	}
	s.lifecycle.Mu.Unlock()
	if publish {
		s.publishShutdown()
	}
}

func (s *Runtime) canPublishShutdownLocked() bool {
	return s.ShutdownRequested() && !s.lifecycle.ShutdownPublishing && !s.lifecycle.ShutdownPublished &&
		!s.lifecycle.GCRunning && s.lifecycle.ActiveFinalizationProducers.Load() == 0
}

func (s *Runtime) publishShutdown() {
	for {
		s.lifecycle.Mu.Lock()
		if s.lifecycle.GCRunning || s.lifecycle.ActiveFinalizationProducers.Load() != 0 {
			s.lifecycle.ShutdownPublishing = false
			s.lifecycle.Mu.Unlock()
			return
		}
		waifs, anons := s.lifecycle.PendingWaifs, s.lifecycle.PendingAnonGC
		settled := s.lifecycle.Batch
		s.lifecycle.Batch++
		s.lifecycle.PendingWaifs = nil
		s.lifecycle.ReleasedWaifs = nil
		s.lifecycle.PendingAnonGC = nil
		s.lifecycle.DeferredGCPending.Store(false)
		pending := s.lifecycle.PendingShutdownRoots
		s.lifecycle.PendingShutdownRoots = nil
		s.lifecycle.Mu.Unlock()
		deferred := s.deferredFinalizationRoots(waifs, anons)
		s.appendPendingFinalizations(append(deferred, pending...))

		s.lifecycle.Mu.Lock()
		s.store.RecordFinalization(dbstore.FinalizationChange{Batch: settled, Settled: true, AnonymousFrom: types.ObjNothing})
		if len(s.lifecycle.PendingShutdownRoots) != 0 || len(s.lifecycle.PendingWaifs) != 0 || len(s.lifecycle.PendingAnonGC) != 0 {
			s.lifecycle.Mu.Unlock()
			continue
		}
		if s.lifecycle.GCRunning || s.lifecycle.ActiveFinalizationProducers.Load() != 0 {
			s.lifecycle.ShutdownPublishing = false
			s.lifecycle.Mu.Unlock()
			return
		}
		s.lifecycle.ShutdownPublished = true
		s.lifecycle.ShutdownPublishing = false
		close(s.lifecycle.ShutdownReady)
		s.lifecycle.Mu.Unlock()
		return
	}
}

func (s *Runtime) appendPendingFinalizations(values []types.Value) {
	if len(values) != 0 && s.pendingFinalizationSink != nil {
		s.pendingFinalizationSink(values)
	}
}

// ShutdownRequested distinguishes lifecycle publication from generic runtime
// cancellation; only an explicit lifecycle request transfers task roots.
func (s *Runtime) ShutdownRequested() bool {
	return s.lifecycle.ShutdownRequested.Load()
}

// HoldFinalizationUntilStarted defers every recycle until
// ReleaseStartupFinalization. Toast queues the values loaded as pending
// finalization, runs #0:server_started, and only then enters the main loop
// that recycles them, so a shutdown() from server_started dumps them unrecycled.
func (s *Runtime) HoldFinalizationUntilStarted() {
	s.lifecycle.Mu.Lock()
	s.lifecycle.FinalizationHeld = true
	s.lifecycle.Mu.Unlock()
}

// ReleaseStartupFinalization ends the startup hold once #0:server_started has
// returned and settles whatever was deferred behind it.
func (s *Runtime) ReleaseStartupFinalization() {
	s.lifecycle.Mu.Lock()
	s.lifecycle.FinalizationHeld = false
	s.wakeDeferredGCMaintenanceLocked()
	s.lifecycle.Mu.Unlock()
	s.flushDeferredGC()
}

func (s *Runtime) SetPendingFinalizationSink(sink func([]types.Value)) {
	s.pendingFinalizationSink = sink
}

func (s *Runtime) SetTaskLineSender(sender func(types.ObjID, string, *metrics.Command)) {
	s.taskLineSender = sender
}

func (s *Runtime) SetTracebackSender(sender func(types.ObjID, types.Result, *metrics.Command)) {
	s.tracebackSender = sender
}

func (s *Runtime) SetTaskOutputFlusher(flusher func(types.ObjID, string)) {
	s.taskOutputFlusher = flusher
}

// flushTaskOutput consumes the input command suffix at its first return or
// suspension. Resumed tasks still flush output, but never repeat the suffix.
func (s *Runtime) flushTaskOutput(t *Task, suffixOnly bool) {
	if s.taskOutputFlusher != nil {
		if suffix := t.TakeCommandOutputSuffix(); !suffixOnly || suffix != "" {
			s.taskOutputFlusher(t.Owner, suffix)
		}
	}
}

// ProcessReadyTasks executes a snapshot of ready tasks in retry-compatible
// batches. Each batch claims execution only at dispatch, so earlier tasks can
// still observe or kill siblings that have not started. The pass visits every
// selected batch; it does not abandon unclaimed siblings on an early return.
func (s *Runtime) ProcessReadyTasks() int {
	now := time.Now()
	readyTasks := s.scheduler.Ready(now, s.taskManager.Awake(now))

	s.runReadyTasks(readyTasks)
	// Every task in the pass has joined by now (runTaskBatch waits on all of them),
	// so no task VM is being mutated. This is the point where the deferred-GC
	// batches are guaranteed to see complete roots.
	s.flushDeferredGC()
	return len(readyTasks)
}

// ProcessReadyBatch executes one bounded batch, retaining undispatched tasks
// for the next selection. Server loops can reconsider input between batches.
func (s *Runtime) ProcessReadyBatch() int {
	now := time.Now()
	readyTasks := s.scheduler.ReadyBatch(now, s.taskManager.Awake(now))
	count := s.runReadyTasks(readyTasks)
	s.flushDeferredGC()
	return count
}

// DispatchReady starts the ready tasks that can run beside work already in
// flight and returns how many it started. It does not wait for them: each
// task's completion requests a fresh scan through ScheduleChanged.
func (s *Runtime) DispatchReady() int {
	return s.scheduler.Dispatch(time.Now(), nil, (*Task).ReserveAdmission, func(result schedulerResult) {
		s.settleTaskResult(result.Task, result.Err)
		s.flushDeferredGC()
		s.taskManager.NotifyScheduleChange()
	})
}

func (s *Runtime) ScheduleChanged() <-chan struct{} { return s.taskManager.ScheduleChanged() }

// NextTaskWake is zero when no timer is needed. ScheduleChanged must be
// observed alongside it; a change racing this scan stays buffered for selection.
func (s *Runtime) NextTaskWake() time.Time {
	now := time.Now()
	awake := s.taskManager.Awake(now)
	return s.scheduler.NextWakeWithParked(now, awake, s.taskManager.NextParkedWake())
}

func (s *Runtime) runReadyTasks(readyTasks []*Task) int {
	if len(readyTasks) == 0 {
		return 0
	}
	count := 0
	for _, batch := range s.scheduler.Plan(readyTasks) {
		claimed := batch[:0]
		for _, t := range batch {
			if t.ReserveAdmission() {
				claimed = append(claimed, t)
			}
		}
		if len(claimed) != 0 {
			count += len(claimed)
			s.runTaskBatch(claimed)
		}
	}
	return count
}

func (s *Runtime) runTaskBatch(readyTasks []*Task) {
	for _, result := range s.scheduler.Run(readyTasks) {
		s.settleTaskResult(result.Task, result.Err)
	}
}

func (s *Runtime) settleTaskResult(t *Task, err error) {
	if errors.Is(err, ErrVerbGone) {
		// Nothing ran. The caller looks for another verb and sends the suffix.
		t.TakeCommandOutputSuffix()
		t.CloseDoneIfSettled()
		return
	}
	if err != nil {
		slog.Error("task error",
			slog.Int64("task_id", t.ID),
			slog.Int64("this", int64(t.This)),
			slog.String("verb", t.VerbName),
			slog.Any("err", err))
	}

	s.flushTaskOutput(t, false)

	// runTask returns nil for both suspend/yield and terminal completion.
	// Only signal Done when the task has actually terminated (Completed or
	// Killed); a merely suspended task is still alive and will be closed
	// later when it truly finishes. A suspended slice settles after releasing
	// its execution lease, so another worker may be finishing the task here;
	// Done then waits until that worker has delivered the result.
	t.CloseDoneIfSettled()
}

// collectAllGCRefs snapshots the anonymous-object and waif references held by every
// live task's saved VM, for the deferred-GC flush. It is the flush-time analogue of
// collectSiblingGCRefs, with one stricter requirement: the flush must see EVERY live
// task's locals as roots, not merely the ones it happens to be able to read.
//
// An actively executing task is therefore fatal rather than skippable. Its VM is being
// mutated on another goroutine, so it can neither be walked here nor ignored (its locals
// are roots). Logical TaskRunning is insufficient because suspend records a suspended
// state before VM handoff completes. When any physical execution lease is active and not
// parked at its tick checkpoint (parkForGC), the caller leaves the batches queued for the
// next pass. A parked VM is walked together with its transaction's staged writes.
func (s *Runtime) collectAllGCRefs() (anonRefs map[types.ObjID]struct{}, waifRefs []types.Value, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.leasesParkedLocked() {
		return nil, nil, false
	}
	anonRefs = make(map[types.ObjID]struct{})
	waifSet := types.NewWaifSet(nil)
	s.collectAdmissionRoots(anonRefs, waifSet)
	for _, exec := range s.gcParked {
		collectParkedRoots(exec, anonRefs, waifSet)
	}
	for _, t := range s.taskManager.Unfinished() {
		if t == nil || s.gcParked[t.ID] != nil {
			continue
		}
		switch t.GetState() {
		case task.TaskCompleted, task.TaskKilled:
			continue
		case task.TaskRunning:
			return nil, nil, false
		}
		collectTaskRoots(t, anonRefs, waifSet)
	}
	return anonRefs, waifSet.Values, true
}

// collectExplicitGlobalGCSiblingRefs snapshots the anonymous references held by
// every live task other than the run_gc() caller. A global sweep cannot safely
// inspect an actively executing sibling's mutating VM, and unlike per-task floor
// GC it also cannot prove that the sibling has no reference to an existing
// candidate. It therefore fails closed on any other physical execution lease.
func (s *Runtime) collectExplicitGlobalGCSiblingRefs(exclude *task.State) (anonRefs map[types.ObjID]struct{}, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, count := range s.lifecycle.ExecutingTasks {
		if count > 0 && (exclude == nil || id != exclude.ID || count != 1) {
			return nil, false
		}
	}
	anonRefs = make(map[types.ObjID]struct{})
	s.collectAdmissionRoots(anonRefs, nil)
	for _, sibling := range s.taskManager.Unfinished() {
		if sibling == nil || (exclude != nil && sibling.ID == exclude.ID) {
			continue
		}
		switch sibling.GetState() {
		case task.TaskCompleted, task.TaskKilled:
			continue
		case task.TaskRunning:
			return nil, false
		}
		collectTaskRoots(sibling, anonRefs, nil)
	}
	return anonRefs, true
}

// collectSiblingGCRefs snapshots the anonymous-object and waif references held by
// every OTHER task's saved VM, for use when `exclude` runs orphan GC / waif
// finalization. The references are collected here, under s.mu, rather than by handing
// VM pointers back to be walked after the lock is dropped — that is the whole point:
//
//   - A physically executing sibling may be mutating its VM on another goroutine even
//     after it has logically suspended, so the collection fails closed. Skipping it
//     would omit roots it acquired after this caller's floor was sampled.
//   - A queued/suspended sibling's VM is read here while s.mu is held. Because task
//     dispatch and physical execution-lease acquisition both take s.mu, no sibling
//     can begin executing — and thus begin mutating its VM — while we read it. Walking
//     the pointers after releasing s.mu would race exactly that transition.
func (s *Runtime) collectSiblingGCRefs(exclude *task.State) (anonRefs map[types.ObjID]struct{}, waifRefs []types.Value, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for id, count := range s.lifecycle.ExecutingTasks {
		if count > 0 && (exclude == nil || id != exclude.ID || count != 1) {
			return nil, nil, false
		}
	}
	anonRefs = make(map[types.ObjID]struct{})
	waifSet := types.NewWaifSet(nil)
	s.collectAdmissionRoots(anonRefs, waifSet)
	for _, queued := range s.taskManager.Unfinished() {
		if queued == nil || (exclude != nil && queued.ID == exclude.ID) {
			continue
		}
		state := queued.GetState()
		if state == task.TaskCompleted || state == task.TaskKilled {
			continue
		}
		if state == task.TaskRunning {
			return nil, nil, false
		}
		collectTaskRoots(queued, anonRefs, waifSet)
	}
	return anonRefs, waifSet.Values, true
}

// collectTaskRoots runs under the runtime lock with the task quiescent.
// After a fork starts, its VM owns the current locals and may already
// have dropped values from the initial environment.
func collectTaskRoots(t *Task, anonRefs map[types.ObjID]struct{}, waifs *types.WaifSet) {
	visit := func(value types.Value) {
		types.CollectAnonymousRefs(value, anonRefs, true)
		if waifs != nil {
			waifs.AddReachable(value, true)
		}
	}
	visit(t.PendingWakeValue())
	if exec := t.VM(); exec != nil {
		vm.CollectAnonymousRefsFromVM(exec, anonRefs)
		if waifs != nil {
			vm.CollectWaifsFromVMInto(exec, waifs)
		}
	} else if t.hasForkBody() {
		visit(t.GetTaskLocal())
		visit(t.ForkInfo.ThisValue)
		for name, value := range t.ForkInfo.Variables {
			// The named fork slot already holds the integer task ID.
			if name != t.ForkInfo.VarName {
				visit(value)
			}
		}
	}
}

func (s *Runtime) isWizard(objID types.ObjID) bool {
	hasWizard, errCode := s.store.DirectTxn().HasObjectFlag(objID, dbstore.FlagWizard)
	return errCode == types.E_NONE && hasWizard
}

var (
	ErrTicksExceeded = errors.New("tick limit exceeded")
	ErrNotSuspended  = errors.New("task not suspended")
	ErrResumeFailed  = errors.New("failed to resume task")
	ErrPermission    = errors.New("permission denied")
)
