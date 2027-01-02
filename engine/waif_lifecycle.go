package engine

import (
	"maps"
	"slices"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine/internal/finalization"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// liveWaifs returns the identity set of every waif reachable from persistent
// state, the supplied sibling references, the anonymous objects in anonRoots,
// and the given VMs. A WAIF reached through a live anonymous object a task
// holds is live, as Toast's reference counts keep it.
func (s *Runtime) liveWaifs(siblingWaifs []types.Value, anonRoots map[types.ObjID]struct{}, rootVMs ...*vm.VM) *types.WaifSet {
	live := types.NewWaifSetOver(s.store.PersistentWaifRootSet())
	values := siblingWaifs
	anons := anonRoots
	if len(rootVMs) > 0 {
		values = append([]types.Value(nil), siblingWaifs...)
		anons = make(map[types.ObjID]struct{}, len(anonRoots))
		for id := range anonRoots {
			anons[id] = struct{}{}
		}
		for _, exec := range rootVMs {
			vm.CollectWaifsFromVM(exec, &values)
			vm.CollectAnonymousRefsFromVM(exec, anons)
		}
	}
	s.store.AddReachableWaifs(live, values, anons)
	return live
}

// pendingWaifAnonRoots is siblingAnon together with the anonymous objects the
// finished tasks of a WAIF batch held directly.
func pendingWaifAnonRoots(siblingAnon map[types.ObjID]struct{}, batch []finalization.PendingWaif) map[types.ObjID]struct{} {
	roots := make(map[types.ObjID]struct{}, len(siblingAnon))
	for id := range siblingAnon {
		roots[id] = struct{}{}
	}
	for _, entry := range batch {
		for id := range entry.DirectRoots.AnonRefs {
			roots[id] = struct{}{}
		}
	}
	return roots
}

// pendingWaifEntry is one waif awaiting a deferred liveness check, together with
// the task context it was pending under (used for :recycle perms) and the waif
// references its own task's VM held at defer time. ownRefs is captured at defer
// time, by the goroutine owning that VM, because the VM is released once the task
// completes and so cannot be walked when the flush finally runs.

const (
	gcSweepInterval = 2 * time.Second
	// While sweeps stay cheaper than this, the deferred batches are flushed on
	// every runtime pass (matching the old per-task promptness on small
	// databases); once a sweep costs more, flushes throttle to gcSweepInterval.
	cheapGCSweep = 50 * time.Millisecond
)

// deferPendingWaifs queues waifs for batched finalization. Per-task
// finalization would pay a full-database waif-roots sweep on every call,
// which is prohibitive on large databases where busy worlds surface pending
// waifs after nearly every task. Deferral only delays when an orphaned
// waif's :recycle runs (by up to waifSweepInterval); a waif that is still
// referenced anywhere is skipped at flush time exactly as before.
//
// ownVM is the deferring task's own VM, walked here on the goroutine that owns it
// so its references survive as roots after the VM is released.
func (s *Runtime) deferPendingWaifs(ctx *task.Context, pending []types.Value, ownVM *vm.VM) {
	if len(pending) == 0 || ctx == nil {
		return
	}
	var ownRefs []types.Value
	if ownVM != nil {
		vm.CollectWaifsFromVM(ownVM, &ownRefs)
	}
	// Only the VM's direct references must be captured now, while this
	// goroutine still owns the VM. Reducing them to canonical shutdown roots
	// walks every persistent property tree, so that happens only if a shutdown
	// actually claims this entry (here, or later in flushDeferredGC).
	direct := vm.CollectDirectFinalizationRoots(ownVM)
	s.lifecycle.Mu.Lock()
	if s.ShutdownRequested() {
		shutdownRoots := vm.CanonicalizePendingFinalizationValues(s.store, direct)
		published := s.lifecycle.ShutdownPublished
		if !published {
			s.lifecycle.PendingShutdownRoots = append(s.lifecycle.PendingShutdownRoots, shutdownRoots...)
		}
		s.lifecycle.Mu.Unlock()
		if published {
			s.appendPendingFinalizations(shutdownRoots)
		}
		return
	}
	if ownVM == nil {
		pending = s.queueReleasedWaifsLocked(ctx, pending)
	} else {
		for _, waif := range pending {
			s.lifecycle.PendingWaifs = append(s.lifecycle.PendingWaifs, finalization.PendingWaif{
				Waif: waif, Ctx: ctx, Task: ownVM.Task, OwnRefs: ownRefs, DirectRoots: direct,
			})
		}
	}
	if len(pending) != 0 {
		s.store.RecordFinalization(dbstore.FinalizationChange{Batch: s.lifecycle.Batch, Waifs: pending, AnonymousFrom: types.ObjNothing})
	}
	s.noteDeferredGCQueuedLocked()
	s.lifecycle.Mu.Unlock()
}

// queueReleasedWaifsLocked queues WAIFs released without a VM whose references
// are roots, and returns those it added. One already queued this way is not
// queued again: such an entry says nothing but which WAIF to check, and tasks
// that each touch a list of the same WAIFs otherwise queue millions of copies
// between two sweeps, all of which a sweep walks while no task can start.
// Caller holds lifecycle.Mu.
func (s *Runtime) queueReleasedWaifsLocked(ctx *task.Context, waifs []types.Value) []types.Value {
	if s.lifecycle.ReleasedWaifs == nil {
		s.lifecycle.ReleasedWaifs = make(map[types.WaifIdentity]struct{}, len(waifs))
	}
	added := make([]types.Value, 0, len(waifs))
	for _, waif := range waifs {
		id := waif.WaifIdentity()
		if _, queued := s.lifecycle.ReleasedWaifs[id]; queued {
			continue
		}
		s.lifecycle.ReleasedWaifs[id] = struct{}{}
		s.lifecycle.PendingWaifs = append(s.lifecycle.PendingWaifs, finalization.PendingWaif{Waif: waif, Ctx: ctx})
		added = append(added, waif)
	}
	return added
}

// deferAnonGC queues an orphan-anonymous collection request for the next
// deferred-GC flush, for the same reason as deferPendingWaifs: the per-task
// sweep walks every persistent property tree and is prohibitive on large
// databases whose worlds create anonymous objects on nearly every task.
//
// ownVM is the deferring task's own VM (nil when the task is suspending, since its
// VM stays registered and the flush reads it directly). When non-nil it is walked
// here, on the goroutine that owns it, so its references survive the VM's release.
func (s *Runtime) deferAnonGC(ctx *task.Context, minID types.ObjID, ownVM *vm.VM) {
	if ctx == nil {
		return
	}
	var ownRefs map[types.ObjID]struct{}
	var owner *task.State
	if ownVM != nil {
		ownRefs = make(map[types.ObjID]struct{})
		vm.CollectAnonymousRefsFromVM(ownVM, ownRefs)
		owner = ownVM.Task
	}
	s.lifecycle.Mu.Lock()
	if s.ShutdownRequested() {
		roots := vm.CollectPendingFinalizationValues(s.store, ownVM)
		published := s.lifecycle.ShutdownPublished
		if ownVM != nil && !published {
			s.lifecycle.PendingShutdownRoots = append(s.lifecycle.PendingShutdownRoots, roots...)
		}
		s.lifecycle.Mu.Unlock()
		if ownVM != nil && published {
			s.appendPendingFinalizations(roots)
		}
		return
	}
	s.store.RecordFinalization(dbstore.FinalizationChange{Batch: s.lifecycle.Batch, AnonymousFrom: minID})
	s.lifecycle.PendingAnonGC = append(s.lifecycle.PendingAnonGC, vm.AnonGCRequest{
		Ctx: s.gcRecycleContext(ctx), MinID: minID, OwnRefs: ownRefs, TaskOwned: ownVM == nil, Task: owner,
	})
	s.noteDeferredGCQueuedLocked()
	s.lifecycle.Mu.Unlock()
}

// releaseValues queues every WAIF and anonymous object that values refer to
// directly, for a holder that is gone and is not a VM settling its own slice:
// a finished or killed task, a standalone hook, a freed WAIF, a destroyed
// anonymous object. The sweep recycles those nothing else holds.
func (s *Runtime) releaseValues(ctx *task.Context, values ...types.Value) {
	waifs := types.NewWaifSet(nil)
	anons := make(map[types.ObjID]struct{})
	for _, value := range values {
		value.VisitDirectFinalizationRefs(func(ref types.Value) {
			if ref.IsAnonymous() {
				anons[ref.ID()] = struct{}{}
			} else if !ref.WaifRecycleBegun() || len(ref.WaifReferences()) != 0 {
				waifs.Add(ref)
			}
		})
	}
	if ctx == nil || len(waifs.Values) == 0 && len(anons) == 0 {
		return
	}
	s.lifecycle.Mu.Lock()
	defer s.lifecycle.Mu.Unlock()
	// Publication collects these queues, also under a shutdown.
	if s.lifecycle.ShutdownPublished {
		return
	}
	change := dbstore.FinalizationChange{Batch: s.lifecycle.Batch, AnonymousFrom: types.ObjNothing}
	for _, waif := range s.queueReleasedWaifsLocked(ctx, waifs.Values) {
		// One whose verb has begun waits only to be freed, which no save keeps.
		if !waif.WaifRecycleBegun() {
			change.Waifs = append(change.Waifs, waif)
		}
	}
	if len(anons) != 0 {
		change.AnonymousFrom = slices.Min(slices.Collect(maps.Keys(anons)))
		s.lifecycle.PendingAnonGC = append(s.lifecycle.PendingAnonGC, vm.AnonGCRequest{
			Ctx: s.gcRecycleContext(ctx), MinID: change.AnonymousFrom,
		})
	}
	s.store.RecordFinalization(change)
	s.noteDeferredGCQueuedLocked()
}

// releaseHookValues releases what a standalone hook's run let go: the values
// its VM recorded, the anonymous objects it created and, when it is over, its
// result. A suspended hook's VM still protects what it holds.
func (s *Runtime) releaseHookValues(t *Task, ctx *task.Context, exec *vm.VM, result types.Result) {
	if result.Flow == types.FlowSuspend {
		exec.ReleaseDeadTemporaries()
	}
	exec.TakePendingWaifs()
	released := slices.Clone(exec.PendingFinalizations)
	for _, id := range t.TakeCreatedAnonymous() {
		released = append(released, types.NewAnon(id))
	}
	if result.Flow != types.FlowSuspend {
		released = append(released, result.Val, t.GetTaskLocal())
	}
	if slices.ContainsFunc(released, types.Value.MayHoldFinalizable) {
		s.releaseValues(ctx, released...)
	}
}

// releaseFinishedTask releases what a finished task still holds: its result,
// its task-local value and, when it was killed, its saved VM or the
// environment of a fork that never ran. A task whose slice is still executing
// is left to the end of that slice.
func (s *Runtime) releaseFinishedTask(t *Task, result types.Value) {
	if state := t.GetState(); state != task.TaskCompleted && state != task.TaskKilled {
		return
	}
	s.mu.Lock()
	if s.lifecycle.ExecutingTasks[t.leaseKey()] != 0 {
		s.mu.Unlock()
		return
	}
	held := []types.Value{result, t.GetTaskLocal(), t.PendingWakeValue()}
	if machine := t.VM(); machine != nil {
		direct := vm.CollectDirectFinalizationRoots(machine)
		held = append(held, direct.Waifs...)
		for id := range direct.AnonRefs {
			held = append(held, types.NewAnon(id))
		}
	} else if t.GetState() == task.TaskKilled && t.hasForkBody() {
		held = append(held, t.ForkInfo.ThisValue)
		for _, value := range t.ForkInfo.Variables {
			held = append(held, value)
		}
	}
	s.mu.Unlock()
	if slices.ContainsFunc(held, types.Value.MayHoldFinalizable) {
		s.releaseValues(t.ContextValue(), held...)
	}
}

// recycleWaif runs the :recycle verb of a dead WAIF, once. The WAIF can still
// be held afterwards, by the verb's suspended task or anything the verb stored
// it in, so when it holds references it is queued again: a sweep that finds it
// dead after its verb frees it (Toast's recycle_waifs, free_waif).
func (s *Runtime) recycleWaif(ctx *task.Context, waif types.Value) types.Result {
	result := s.callVerbWithArgstr(waif, ":recycle", nil, types.ObjNothing, "", vmOwnershipSweep, 0, nil)
	s.releaseValues(ctx, waif)
	return result
}

// waifsHeldByDead returns the WAIFs of batch that another dead WAIF of batch
// still holds. Each is released when its holder is freed, as a reference count
// would have it. The members of an unreferenced cycle are not among them.
func waifsHeldByDead(batch []finalization.PendingWaif, live *types.WaifSet) *types.WaifSet {
	var dead []types.Value
	for _, entry := range batch {
		if !live.Has(entry.Waif) && len(entry.Waif.WaifReferences()) != 0 {
			dead = append(dead, entry.Waif)
		}
	}
	if len(dead) == 0 {
		return types.NewWaifSet(nil)
	}
	reach := func(holders []types.Value) *types.WaifSet {
		reached := types.NewWaifSetOver(live)
		for _, holder := range holders {
			for _, value := range holder.WaifReferences() {
				reached.AddReachable(value, false)
			}
		}
		return reached
	}
	inner := reach(dead)
	outermost := slices.DeleteFunc(dead, inner.Has)
	return reach(outermost)
}

// settleCompletedTaskFinalizations chooses exactly one owner for a terminal
// task's roots. An explicit shutdown transfers them to the checkpoint domain;
// generic cancellation and normal completion retain the ordinary GC path.
//
// finalize, when not nil, asks for the boundary decision of a committed slice
// (decideConfined); its dead values are for the caller to recycle in their
// own transactions.
func (s *Runtime) settleCompletedTaskFinalizations(ctx *task.Context, exec *vm.VM, minID types.ObjID, hasAnonymousCreations, committed bool, finalize *boundaryFinalization) {
	if exec == nil {
		return
	}
	// A kill or an exhausted budget ends the run without unwinding it.
	exec.ReleaseFrames()
	if s.ShutdownRequested() {
		roots := exec.TakePendingFinalizationValues()
		s.lifecycle.Mu.Lock()
		published := s.lifecycle.ShutdownPublished
		if !published {
			s.lifecycle.PendingShutdownRoots = append(s.lifecycle.PendingShutdownRoots, roots...)
		}
		s.lifecycle.Mu.Unlock()
		if published {
			s.appendPendingFinalizations(roots)
		}
		return
	}
	waifs := exec.TakePendingWaifs()
	if finalize != nil {
		finalize.verdict = s.decideConfined(finalize.task, exec, waifs, finalize.held, finalize.grantSeq)
		waifs = finalize.verdict.sweepWaifs
	}
	s.deferPendingWaifs(ctx, waifs, exec)
	// A failed publication did not release the property references it staged.
	// Keep its cleanup limited to the original creation floor.
	if committed {
		minID, hasAnonymousCreations = exec.AnonymousGCFloor(minID, hasAnonymousCreations)
	}
	if hasAnonymousCreations {
		s.deferAnonGC(ctx, minID, exec)
	}
}

// gcRecycleContext derives the context an orphan's :recycle runs under at flush
// time. It deliberately carries no store transaction: when collection ran inline
// the :recycle writes joined the task's transaction and were committed with it,
// but a deferred sweep runs after that transaction has committed and been
// released — writing through it would silently discard the recycle's side effects
// (a :recycle that bumps a counter would never be observed). The sweep-owned
// verb runner gives each finalizer its own transaction and resumable task.
//
// The task's own context is never mutated: the suspend path also defers, and that
// task's transaction is still live.
func (s *Runtime) gcRecycleContext(parent *task.Context) *task.Context {
	gcCtx := task.NewContext()
	gcCtx.Player = parent.Player
	gcCtx.Programmer = parent.Programmer
	gcCtx.ThisObj = parent.ThisObj
	gcCtx.TaskID = parent.TaskID
	gcCtx.Store = s.store
	gcCtx.RuntimeOptions = s.options
	gcCtx.DeferredGC = true
	return gcCtx
}

// flushDeferredGC settles the deferred waif and anonymous-object batches.
// Called after each runTask releases its physical execution lease, with an
// end-of-runtime-pass call as a fallback. Liveness is judged at flush time
// against persistent state plus all live task VMs, so deferral only changes
// WHEN an orphan's :recycle runs: immediately while sweeps stay cheap, on
// gcSweepInterval once they become expensive.
func (s *Runtime) flushDeferredGC() { s.flushDeferredGCBarrier(0, false) }

// deferredWorkPendingLocked reports whether a sweep has anything to do. The
// caller holds lifecycle.Mu.
func (s *Runtime) deferredWorkPendingLocked() bool {
	return len(s.lifecycle.PendingWaifs) != 0 || len(s.lifecycle.PendingAnonGC) != 0 || s.oraclePendingLocked()
}

// maintenanceBarrierPatience is how long the maintenance worker keeps trying
// for the sweep barrier. A finishing task's flush holds it for the length of
// one quiescence test; a checkpoint holds it for a whole serialization, which
// the worker must not wait out.
const maintenanceBarrierPatience = 20 * time.Millisecond

// flushDeferredGCBarrier is flushDeferredGC for a caller that says how long it
// may keep trying for the sweep barrier. A task boundary may not wait at all:
// it can still hold an admission reservation. The maintenance worker holds
// none, so it tries for maintenanceBarrierPatience. A single try there loses,
// every time under load, to the opportunistic flushes of tasks finishing
// beside it: each holds the barrier for a moment and finds its siblings still
// executing, so nobody sweeps. With handshake, the caller also asks executing
// VMs to park at their tick checkpoint and sweeps beside them.
func (s *Runtime) flushDeferredGCBarrier(patience time.Duration, handshake bool) {
	// Queue writers set the hint under Mu and only a drain clears it.
	// The optional oracle has a separate queue.
	if !s.lifecycle.DeferredGCPending.Load() && !s.oraclePendingLocked() {
		return
	}
	// Avoid contending on the sweep barrier when there is plainly no work.
	s.lifecycle.Mu.Lock()
	if s.ShutdownRequested() || s.lifecycle.GCRunning || s.lifecycle.FinalizationHeld || !s.deferredWorkPendingLocked() {
		s.lifecycle.Mu.Unlock()
		return
	}
	s.lifecycle.Mu.Unlock()

	// Serialize sweeps, then stop new VM starts before testing quiescence. Both
	// locks remain held through root capture, batch drain, and every recycle hook.
	// This makes the captured VM roots valid for the complete sweep.
	// A task may still borrow an outer admission reservation here. Never wait
	// behind a maintenance owner while retaining that reservation; the separate
	// worker will retry a skipped opportunistic sweep.
	if !s.lifecycle.SweepMu.TryLockFor(patience) {
		return
	}
	// A sweep that asks tasks to park is a pause from here on. An opportunistic
	// one is recorded only once nothing runs, and most never get there.
	start := time.Now()
	var pause *activePause
	defer func() {
		if pause != nil {
			pause.finish()
		}
	}()
	defer s.lifecycle.SweepMu.Unlock()
	if handshake {
		pause = s.beginPause(PauseSweep, start)
		// Park first, then hold VM starts only for the walk and sweep. A lease
		// that does not park in time (one holding the commit gate, or inside a
		// builtin) fails the round closed, exactly as an unparked one below.
		release := s.requestGCHandshake()
		defer release()
		defer pause.release()
		if !s.awaitGCParked(patience) {
			pause.giveUp()
			return
		}
	}
	if !s.lifecycle.VMStartMu.TryLockFor(patience) {
		return
	}
	defer s.lifecycle.VMStartMu.Unlock()
	// A VM that started between the wait above and VMStartMu gets the same
	// patience to park; no further VM can start now.
	if handshake && !s.awaitGCParked(patience) {
		pause.giveUp()
		return
	}

	// Another flush may have settled the batch while this goroutine waited.
	s.lifecycle.Mu.Lock()
	if s.ShutdownRequested() || s.lifecycle.GCRunning || s.lifecycle.FinalizationHeld || !s.deferredWorkPendingLocked() {
		s.lifecycle.Mu.Unlock()
		return
	}
	due := time.Since(s.lifecycle.LastGCSweep) >= gcSweepInterval
	if !due && s.lifecycle.LastGCCost >= cheapGCSweep {
		s.lifecycle.Mu.Unlock()
		return
	}
	s.lifecycle.Mu.Unlock()

	// A VM that acquired its lease before vmStartMu and is not parked cannot be
	// inspected. Leave the batches queued; that VM's lifecycle release or the
	// maintenance worker will retry the flush.
	siblingAnon, siblingWaifs, quiescent := s.collectAllGCRefs()
	if !quiescent {
		if pause != nil {
			pause.giveUp()
		} else {
			s.pauses.skipped.Add(1)
		}
		return
	}
	if pause == nil {
		pause = s.beginPause(PauseSweep, start)
		defer pause.release()
	}
	pause.reached()
	siblingWaifs = s.addParkedHistoryRoots(siblingAnon, siblingWaifs)
	pause.part("retained history")

	s.lifecycle.Mu.Lock()
	if s.ShutdownRequested() {
		s.lifecycle.Mu.Unlock()
		return
	}
	waifBatch := s.lifecycle.PendingWaifs
	anonBatch := s.lifecycle.PendingAnonGC
	s.lifecycle.PendingWaifs = nil
	s.lifecycle.ReleasedWaifs = nil
	s.lifecycle.PendingAnonGC = nil
	batch := s.lifecycle.Batch
	s.lifecycle.Batch++
	s.lifecycle.DeferredGCPending.Store(false)
	pause.took(waifBatch, len(anonBatch), s.lifecycle.PendingSince)
	s.lifecycle.PendingSince = time.Time{}
	s.lifecycle.RetryAfter = time.Time{}
	s.lifecycle.LastGCSweep = time.Now()
	s.lifecycle.GCRunning = true
	s.lifecycle.Mu.Unlock()

	sweepStart := time.Now()
	completed := false
	defer func() {
		cost := time.Since(sweepStart)
		if s.metrics != nil {
			s.metrics.SweepFinished(cost, completed)
		}
		s.admission.NoteMaintenance(cost)
		s.lifecycle.Mu.Lock()
		s.lifecycle.LastGCCost = cost
		s.lifecycle.GCRunning = false
		// A shutdown keeps what is left of the batch and settles it when it
		// has saved that (publishShutdown).
		if !s.ShutdownRequested() {
			s.store.RecordFinalization(dbstore.FinalizationChange{Batch: batch, Settled: true, AnonymousFrom: types.ObjNothing})
		}
		s.wakeDeferredGCMaintenanceLocked()
		publish := s.canPublishShutdownLocked()
		if publish {
			s.lifecycle.ShutdownPublishing = true
		}
		s.lifecycle.Mu.Unlock()
		if publish {
			s.publishShutdown()
		}
	}()
	s.oracleCheck(siblingAnon, siblingWaifs, waifBatch, anonBatch)

	waifHookRan := false
	if len(waifBatch) > 0 {
		roots := append([]types.Value(nil), siblingWaifs...)
		for _, entry := range waifBatch {
			roots = append(roots, entry.OwnRefs...)
		}
		pause.part("collect roots")
		live := s.liveWaifs(roots, pendingWaifAnonRoots(siblingAnon, waifBatch))
		pause.part("find live WAIFs")
		held := waifsHeldByDead(waifBatch, live)
		pause.part("order dead WAIFs")
		for index, entry := range waifBatch {
			// A preceding hook may have published a reference to this WAIF.
			if live.Has(entry.Waif) || held.Has(entry.Waif) || (waifHookRan && s.store.PersistentWaifRootSet().Has(entry.Waif)) {
				continue
			}
			if !entry.Waif.BeginWaifRecycle() {
				if !waifHookRan && entry.Waif.BeginWaifFree() {
					s.releaseValues(entry.Ctx, entry.Waif.WaifReferences()...)
				} else if waifHookRan {
					// The hook can also have handed it to a task, which only the
					// next sweep's roots show.
					s.releaseValues(entry.Ctx, entry.Waif)
				}
				continue
			}
			_ = s.recycleWaif(entry.Ctx, entry.Waif)
			pause.recycled++
			waifHookRan = true
			s.lifecycle.Mu.Lock()
			shutdown := s.ShutdownRequested()
			if shutdown {
				for offset, remaining := range waifBatch[index:] {
					direct := remaining.DirectRoots
					if remaining.Task == nil {
						// A suspended task pruned this WAIF from its ledger, so the
						// entry is its only record. The current entry has recycled.
						if offset == 0 {
							continue
						}
						if remaining.Waif.WaifRecycleBegun() {
							continue
						}
						direct = vm.DirectFinalizationRoots{Waifs: []types.Value{remaining.Waif}}
					} else if remaining.Ctx == nil {
						continue
					}
					roots := vm.CanonicalizePendingFinalizationValues(s.store, direct)
					s.lifecycle.PendingShutdownRoots = append(s.lifecycle.PendingShutdownRoots, roots...)
				}
			}
			s.lifecycle.Mu.Unlock()
			if shutdown {
				break
			}
		}
	}

	pause.part("recycle WAIFs")
	if !s.ShutdownRequested() {
		if waifHookRan && len(anonBatch) != 0 {
			// Recycle hooks can suspend or publish other tasks, which may hold
			// anonymous objects that did not exist at the start of this sweep.
			refreshed, _, quiescent := s.collectAllGCRefs()
			if !quiescent {
				s.lifecycle.Mu.Lock()
				s.lifecycle.PendingAnonGC = append(anonBatch, s.lifecycle.PendingAnonGC...)
				for _, request := range anonBatch {
					s.store.RecordFinalization(dbstore.FinalizationChange{Batch: s.lifecycle.Batch, AnonymousFrom: request.MinID})
				}
				s.noteDeferredGCQueuedLocked()
				s.lifecycle.Mu.Unlock()
				return
			}
			s.addParkedHistoryRoots(refreshed, nil)
			for id := range refreshed {
				siblingAnon[id] = struct{}{}
			}
		}
		markedContexts := make(map[*task.Context]struct{})
		for _, req := range anonBatch {
			if req.Ctx == nil {
				continue
			}
			if _, marked := markedContexts[req.Ctx]; marked {
				continue
			}
			markedContexts[req.Ctx] = struct{}{}
			s.acquireSweepContext(req.Ctx)
		}
		defer func() {
			for ctx := range markedContexts {
				s.releaseSweepContext(ctx)
			}
		}()
		vm.RecycleOrphanAnonymousBatch(s.store, s.session, anonBatch, siblingAnon,
			func(ctx *task.Context, held types.Value) { s.releaseValues(ctx, held) })
		pause.part("recycle anonymous objects")
		completed = true
	} else {
		roots := s.deferredFinalizationRoots(nil, anonBatch)
		s.lifecycle.Mu.Lock()
		s.lifecycle.PendingShutdownRoots = append(s.lifecycle.PendingShutdownRoots, roots...)
		s.lifecycle.Mu.Unlock()
	}
}

// deferredFinalizationRoots converts a claimed batch to checkpoint roots.
// The committed graph walk runs outside the lifecycle lock.
func (s *Runtime) deferredFinalizationRoots(waifBatch []finalization.PendingWaif, anonBatch []vm.AnonGCRequest) []types.Value {
	if len(waifBatch) == 0 && len(anonBatch) == 0 {
		return nil
	}
	direct := s.deferredFinalizationCandidates(waifBatch, anonBatch, s.store.CommittedAnonymousReachability)
	return vm.CanonicalizePendingFinalizationValues(s.store, direct)
}

// deferredFinalizationCandidates returns what a batch would finalize, except
// the anonymous objects reachable returns. It is called only if one is needed.
func (s *Runtime) deferredFinalizationCandidates(waifBatch []finalization.PendingWaif, anonBatch []vm.AnonGCRequest, reachable func() map[types.ObjID]struct{}) vm.DirectFinalizationRoots {
	direct := vm.DirectFinalizationRoots{AnonRefs: make(map[types.ObjID]struct{})}
	waifs := types.NewWaifSet(nil)
	// One whose :recycle has begun is not recycled again after a reload
	// (Toast server.cc write_values_pending_finalization).
	add := func(waif types.Value) {
		if !waif.WaifRecycleBegun() {
			waifs.Add(waif)
		}
	}
	for _, entry := range waifBatch {
		add(entry.Waif)
		for _, waif := range entry.DirectRoots.Waifs {
			add(waif)
		}
		for id := range entry.DirectRoots.AnonRefs {
			direct.AnonRefs[id] = struct{}{}
		}
	}
	direct.Waifs = waifs.Values
	var floor types.ObjID
	hasFloor := false
	for _, request := range anonBatch {
		if request.TaskOwned {
			continue
		}
		if !hasFloor || request.MinID < floor {
			floor = request.MinID
			hasFloor = true
		}
		for id := range request.OwnRefs {
			direct.AnonRefs[id] = struct{}{}
		}
	}
	if hasFloor {
		for _, id := range s.store.AnonymousRecycleCandidates(reachable(), floor) {
			direct.AnonRefs[id] = struct{}{}
		}
	}
	return direct
}

// PendingFinalizations returns the values whose :recycle verbs a running
// server may still have to run, and leaves them queued. Call it within the
// checkpoint barrier, which no sweep overlaps. Deciding which are garbage walks
// every value holding a WAIF or an anonymous object, too long for the barrier,
// so live ones are among them and the checkpoint drops those once it is over.
func (s *Runtime) PendingFinalizations() []types.Value {
	s.lifecycle.Mu.Lock()
	waifs := slices.Clone(s.lifecycle.PendingWaifs)
	anons := slices.Clone(s.lifecycle.PendingAnonGC)
	s.lifecycle.Mu.Unlock()
	for i := range anons {
		// A checkpoint does not save a suspended task's own ledger
		// (task.VMSnapshot), so its requests count here too.
		anons[i].TaskOwned = false
	}
	direct := s.deferredFinalizationCandidates(waifs, anons, func() map[types.ObjID]struct{} { return nil })
	values := direct.Waifs
	for _, id := range slices.Sorted(maps.Keys(direct.AnonRefs)) {
		values = append(values, types.NewAnon(id))
	}
	return values
}

// AdoptPendingFinalizations transfers values loaded from the database into the
// runtime's deferred finalizer. They are no longer checkpoint roots unless a
// new shutdown wins before their recycle begins.
func (s *Runtime) AdoptPendingFinalizations(values []types.Value) {
	if len(values) == 0 {
		return
	}
	waifs := types.NewWaifSet(nil)
	anons := make(map[types.ObjID]struct{})
	for _, value := range values {
		value.VisitDirectFinalizationRefs(func(ref types.Value) {
			if ref.IsAnonymous() {
				anons[ref.ID()] = struct{}{}
			} else {
				waifs.Add(ref)
			}
		})
	}
	s.lifecycle.Mu.Lock()
	s.store.RecordFinalization(dbstore.FinalizationChange{Batch: s.lifecycle.Batch, Waifs: waifs.Values, AnonymousFrom: types.ObjNothing})
	for _, waif := range waifs.Values {
		ctx := task.NewContext()
		ctx.Player = waif.Owner()
		ctx.Programmer = waif.Owner()
		ctx.Store = s.store
		ctx.StoreTxn = s.store.DirectTxn()
		ctx.RuntimeOptions = s.options
		s.lifecycle.PendingWaifs = append(s.lifecycle.PendingWaifs, finalization.PendingWaif{Waif: waif, Ctx: ctx})
	}
	for id := range anons {
		s.store.RecordFinalization(dbstore.FinalizationChange{Batch: s.lifecycle.Batch, AnonymousFrom: id})
		ctx := task.NewContext()
		ctx.Store = s.store
		ctx.StoreTxn = s.store.DirectTxn()
		ctx.RuntimeOptions = s.options
		ctx.DeferredGC = true
		s.lifecycle.PendingAnonGC = append(s.lifecycle.PendingAnonGC, vm.AnonGCRequest{Ctx: ctx, MinID: id})
	}
	s.noteDeferredGCQueuedLocked()
	s.lifecycle.Mu.Unlock()
}
