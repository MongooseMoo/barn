package vm

import (
	"sort"
	"sync"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// CollectAnonymousRefsFromVM gathers the anonymous-object IDs reachable from a VM's
// frames and stack into out. It touches only VM state (no Store lock), so callers may
// run it while holding the engine lock to snapshot a sibling task's references
// without racing that task's execution.
func CollectAnonymousRefsFromVM(exec *VM, out map[types.ObjID]struct{}) {
	collectAnonymousRefsFromVM(exec, out)
}

func collectAnonymousRefsFromVM(exec *VM, out map[types.ObjID]struct{}) {
	if exec == nil {
		return
	}
	exec.visitValues(func(value types.Value, kind valueRootKind) {
		if kind == valueRootLive {
			types.CollectAnonymousRefs(value, out, true)
		}
	})
}

// directWaifRoots holds WAIFs in first-seen order, deduplicated by identity.
// Small sets scan the slice; past directWaifIndexThreshold a pooled identity
// index keeps each add O(1).
type directWaifRoots struct {
	values []types.Value
	index  map[types.WaifIdentity]struct{}
}

const (
	directWaifIndexThreshold = 8
	maxPooledDirectWaifRoots = 4096
)

var directWaifIndexPool = sync.Pool{New: func() any {
	return make(map[types.WaifIdentity]struct{})
}}

func (roots *directWaifRoots) add(waif types.Value) {
	if roots.index == nil {
		id := waif.WaifIdentity()
		for _, existing := range roots.values {
			if existing.WaifIdentity() == id {
				return
			}
		}
		roots.values = append(roots.values, waif)
		if len(roots.values) > directWaifIndexThreshold {
			roots.index = directWaifIndexPool.Get().(map[types.WaifIdentity]struct{})
			for _, existing := range roots.values {
				roots.index[existing.WaifIdentity()] = struct{}{}
			}
		}
		return
	}
	id := waif.WaifIdentity()
	if _, exists := roots.index[id]; exists {
		return
	}
	roots.index[id] = struct{}{}
	roots.values = append(roots.values, waif)
}

// release hands back the ordered values. An index larger than the benchmarked
// working sets is discarded because clear retains its capacity.
func (roots *directWaifRoots) release() []types.Value {
	if roots.index != nil {
		if len(roots.values) <= maxPooledDirectWaifRoots {
			clear(roots.index)
			directWaifIndexPool.Put(roots.index)
		}
		roots.index = nil
	}
	return roots.values
}

func buildPersistentAnonymousReachability(store *dbstore.Store) map[types.ObjID]struct{} {
	if store == nil {
		return map[types.ObjID]struct{}{}
	}
	return store.PersistentAnonymousReachability()
}

func pendingFinalizationValues(store *dbstore.Store, refs map[types.ObjID]struct{}) []types.Value {
	if len(refs) == 0 || store == nil {
		return nil
	}

	reachable := store.CommittedAnonymousReachability()
	return store.UnreachableAnonymousValues(reachable, refs)
}

func expandAnonymousReachability(store *dbstore.Store, tx *dbstore.StoreTxn, reachable map[types.ObjID]struct{}, refs map[types.ObjID]struct{}) {
	if store != nil {
		store.DirectTxn().ExpandAnonymousReachability(reachable, refs)
	}
	if !tx.IsDirect() {
		// Add the owning task's in-flight property graph without replacing the
		// live expansion: refs from sibling VMs may postdate this transaction's
		// snapshot and must remain protected by the live-store walk.
		tx.ExpandAnonymousReachability(reachable, refs)
	}
}

// DirectFinalizationRoots are the anonymous-object ids and WAIF values a VM
// holds directly (frames, stack, pending lists). Capturing them is cheap and
// must happen on the goroutine that owns the VM, before it is released;
// reducing them to canonical roots walks persistent state and can run later.
type DirectFinalizationRoots struct {
	AnonRefs map[types.ObjID]struct{}
	Waifs    []types.Value
}

// Empty reports whether the VM held no finalizable value at all.
func (r DirectFinalizationRoots) Empty() bool {
	return len(r.AnonRefs) == 0 && len(r.Waifs) == 0
}

// CollectDirectFinalizationRoots snapshots the direct anonymous and WAIF
// identities held by a live VM without touching the store.
func CollectDirectFinalizationRoots(exec *VM) DirectFinalizationRoots {
	if exec == nil {
		return DirectFinalizationRoots{}
	}
	direct := DirectFinalizationRoots{AnonRefs: make(map[types.ObjID]struct{})}
	var waifs directWaifRoots
	exec.visitValues(func(value types.Value, _ valueRootKind) {
		value.VisitDirectFinalizationRefs(func(ref types.Value) {
			if ref.IsAnonymous() {
				direct.AnonRefs[ref.ID()] = struct{}{}
			} else {
				waifs.add(ref)
			}
		})
	})
	direct.Waifs = waifs.release()
	return direct
}

// CollectPendingFinalizationValues snapshots direct anonymous and WAIF identities
// held by a live VM. Nested graphs are reduced to one covering root so a child
// WAIF retained by its parent is not promoted to a second top-level finalization.
func CollectPendingFinalizationValues(store *dbstore.Store, exec *VM) []types.Value {
	if store == nil || exec == nil {
		return nil
	}
	return CanonicalizePendingFinalizationValues(store, CollectDirectFinalizationRoots(exec))
}

// CanonicalizePendingFinalizationValues reduces direct roots to the canonical
// pending-finalization values: anonymous objects not persistently reachable, and
// WAIFs not covered by persistent state or by another root's closure. This is
// the expensive half — it walks every persistent property tree — so it runs
// only when the roots are actually needed (shutdown), never on the per-task
// deferral path.
func CanonicalizePendingFinalizationValues(store *dbstore.Store, direct DirectFinalizationRoots) []types.Value {
	if store == nil || direct.Empty() {
		return nil
	}

	refs := direct.AnonRefs
	waifs := direct.Waifs
	candidates := pendingFinalizationValues(store, refs)
	type candidateRoot struct {
		value   types.Value
		closure map[types.ObjID]struct{}
	}
	ordered := make([]candidateRoot, 0, len(candidates))
	for _, candidate := range candidates {
		closure := make(map[types.ObjID]struct{})
		store.ExpandCommittedAnonymousReachability(closure, map[types.ObjID]struct{}{
			candidate.ID(): {},
		})
		ordered = append(ordered, candidateRoot{value: candidate, closure: closure})
	}
	// A root that reaches another candidate must be considered first. Closure
	// size provides a deterministic topological order for acyclic reachability;
	// equal closures are the same cycle, so identity order chooses one member.
	sort.Slice(ordered, func(i, j int) bool {
		if len(ordered[i].closure) != len(ordered[j].closure) {
			return len(ordered[i].closure) > len(ordered[j].closure)
		}
		return ordered[i].value.ID() < ordered[j].value.ID()
	})

	covered := store.CommittedAnonymousReachability()
	roots := canonicalWaifRoots(waifs, store.CommittedWaifRootSet())
	for _, candidate := range ordered {
		if _, seen := covered[candidate.value.ID()]; seen {
			continue
		}
		roots = append(roots, candidate.value)
		for id := range candidate.closure {
			covered[id] = struct{}{}
		}
	}
	return roots
}

func canonicalWaifRoots(candidates []types.Value, persistent *types.WaifSet) []types.Value {
	// covered starts as the persistent closure (already expanded through waif
	// properties by the store) and grows as roots are chosen.
	covered := types.NewWaifSetOver(persistent)
	type candidateRoot struct {
		value   types.Value
		closure []types.Value
		order   int
	}
	ordered := make([]candidateRoot, 0, len(candidates))
	for index, candidate := range candidates {
		if candidate.Type() != types.TYPE_WAIF || covered.Has(candidate) {
			continue
		}
		closure := types.NewWaifSet(nil)
		closure.AddReachable(candidate, false)
		ordered = append(ordered, candidateRoot{value: candidate, closure: closure.Values, order: index})
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if len(ordered[i].closure) != len(ordered[j].closure) {
			return len(ordered[i].closure) > len(ordered[j].closure)
		}
		return ordered[i].order < ordered[j].order
	})
	roots := make([]types.Value, 0, len(ordered))
	for _, candidate := range ordered {
		if covered.Has(candidate.value) {
			continue
		}
		roots = append(roots, candidate.value)
		for _, value := range candidate.closure {
			covered.Add(value)
		}
	}
	return roots
}

// Scratch holds only temporary roots; appendPendingFinalizationRoots copies
// them into VM-owned storage before scratch is cleared and returned.
type pendingFinalizationScratch struct {
	refs  map[types.ObjID]struct{}
	waifs []types.Value
}

const maxPendingFinalizationScratch = 256

var pendingFinalizationScratchPool = sync.Pool{New: func() any {
	return &pendingFinalizationScratch{refs: make(map[types.ObjID]struct{})}
}}

func (scratch *pendingFinalizationScratch) reset() bool {
	reusable := len(scratch.refs) <= maxPendingFinalizationScratch && cap(scratch.waifs) <= maxPendingFinalizationScratch
	clear(scratch.refs)
	clear(scratch.waifs)
	scratch.waifs = scratch.waifs[:0]
	return reusable
}

func releasePendingFinalizationScratch(scratch *pendingFinalizationScratch) {
	if scratch.reset() {
		pendingFinalizationScratchPool.Put(scratch)
	}
}

// collectPendingFinalizationRoots reuses the VM's identity index so scratch
// holds only new WAIF roots. The deferred WAIF queue drains independently, so
// it sees every candidate even when the finalization ledger already has it.
func (vm *VM) collectPendingFinalizationRoots(value types.Value, scratch **pendingFinalizationScratch) {
	const both = waifPendingRelease | waifPendingFinalization
	// Check membership in storage order so only new candidates need sorting.
	// A drain clears the index, forcing a complete walk on the next release.
	value.VisitPendingFinalizableRefs(func(ref types.Value) bool {
		return ref.Type() == types.TYPE_WAIF && vm.pendingWaifIDs[ref.WaifIdentity()] == both
	}, func(ref types.Value) {
		if ref.IsAnonymous() {
			id := ref.ID()
			if _, seen := vm.pendingFinalizationAnonIDs[id]; !seen {
				ensurePendingFinalizationScratch(scratch).refs[id] = struct{}{}
			}
			return
		}
		if vm.pendingWaifIDs == nil {
			vm.indexPendingWaifs()
		}
		id := ref.WaifIdentity()
		seen := vm.pendingWaifIDs[id]
		if seen == both {
			return
		}
		vm.pendingWaifIDs[id] = both
		if seen&waifPendingRelease == 0 {
			vm.PendingWaifs = append(vm.PendingWaifs, ref)
		}
		if seen&waifPendingFinalization == 0 {
			collection := ensurePendingFinalizationScratch(scratch)
			collection.waifs = append(collection.waifs, ref)
		}
	})
	switch value.Type() {
	case types.TYPE_LIST, types.TYPE_MAP:
		copy(vm.recentFinalizationCandidates[1:], vm.recentFinalizationCandidates[:3])
		vm.recentFinalizationCandidates[0] = value
	}
}

func (vm *VM) hasRecentFinalizationCandidate(value types.Value) bool {
	switch value.Type() {
	case types.TYPE_LIST, types.TYPE_MAP:
		for _, previous := range vm.recentFinalizationCandidates {
			if value == previous {
				return true
			}
		}
	}
	return false
}

func ensurePendingFinalizationScratch(scratch **pendingFinalizationScratch) *pendingFinalizationScratch {
	if *scratch == nil {
		*scratch = pendingFinalizationScratchPool.Get().(*pendingFinalizationScratch)
	}
	return *scratch
}

// collectPendingFinalizationsFromFrame records, for a frame about to be
// popped, the waifs leaving scope (vm.PendingWaifs) and the direct
// finalization roots it held (vm.PendingFinalizations) in one pass. Frames
// with complete proofs and no candidate or auxiliary roots need no walk.
func (vm *VM) collectPendingFinalizationsFromFrame(frame *StackFrame) {
	if frame != nil && frame.tracksFinalizationLocals && frame.localFinalizationCandidates == 0 &&
		frame.noNonLocalFinalizationRoots && frame.CallerValue == nil &&
		len(frame.PendingReasons) == 0 && len(frame.LoopStack) == 0 &&
		frame.MoveContinuation == nil && frame.RecycleContinuation == nil {
		return
	}
	var scratch *pendingFinalizationScratch
	frame.visitFinalizableCandidates(func(value types.Value) {
		// Adjacent aliases often cross a callee/caller boundary. Both queues
		// already contain their roots until one of the consumers drains them.
		if vm.hasRecentFinalizationCandidate(value) {
			return
		}
		vm.collectPendingFinalizationRoots(value, &scratch)
	})
	if scratch != nil {
		vm.appendPendingFinalizationRoots(scratch.refs, scratch.waifs)
		releasePendingFinalizationScratch(scratch)
	}
}

// collectPendingFinalizationsFromValue records both pending lists from one walk.
func (vm *VM) collectPendingFinalizationsFromValue(value types.Value) {
	if vm.hasRecentFinalizationCandidate(value) || !value.MayHoldFinalizable() {
		return
	}
	var scratch *pendingFinalizationScratch
	vm.collectPendingFinalizationRoots(value, &scratch)
	if scratch != nil {
		vm.appendPendingFinalizationRoots(scratch.refs, scratch.waifs)
		releasePendingFinalizationScratch(scratch)
	}
}

func (vm *VM) appendPendingFinalizationRoots(refs map[types.ObjID]struct{}, waifs []types.Value) {
	if len(refs) > 0 && vm.pendingFinalizationAnonIDs == nil {
		vm.pendingFinalizationAnonIDs = make(map[types.ObjID]struct{})
		for _, value := range vm.PendingFinalizations {
			if value.Type() == types.TYPE_ANON {
				vm.pendingFinalizationAnonIDs[value.ID()] = struct{}{}
			}
		}
	}
	for id := range refs {
		value := types.NewAnon(id)
		if _, exists := vm.pendingFinalizationAnonIDs[id]; !exists {
			vm.pendingFinalizationAnonIDs[id] = struct{}{}
			vm.PendingFinalizations = append(vm.PendingFinalizations, value)
		}
	}
	// The collector already indexed these new WAIF roots. Put them after
	// anonymous roots from this same collection.
	vm.PendingFinalizations = append(vm.PendingFinalizations, waifs...)
}

// AnonymousGCFloor includes released references from earlier tasks, which can
// precede the current slice's creation floor. Reachability is checked at sweep.
func (vm *VM) AnonymousGCFloor(floor types.ObjID, needed bool) (types.ObjID, bool) {
	for _, value := range vm.PendingFinalizations {
		if value.IsAnonymous() {
			needed = true
			if value.ID() < floor {
				floor = value.ID()
			}
		}
	}
	return floor, needed
}

// TakePendingFinalizationValues returns the canonical roots retained across
// frame-pop boundaries together with values still live in the VM.
func (vm *VM) TakePendingFinalizationValues() []types.Value {
	if vm == nil {
		return nil
	}
	values := CollectPendingFinalizationValues(vm.Store, vm)
	vm.PendingFinalizations = nil
	vm.pendingWaifIDs = nil
	vm.pendingFinalizationAnonIDs = nil
	clear(vm.recentFinalizationCandidates[:])
	return values
}

// PruneSuspendedPendingFinalizations drops the ledger entries a suspend no
// longer needs: every WAIF, since each was also recorded in PendingWaifs and
// handed to the deferred finalizer, and every anonymous object already
// recycled. Only call it when that hand-off was not a shutdown one. The new
// slice leaves the retry checkpoint's backing array untouched.
func (vm *VM) PruneSuspendedPendingFinalizations() {
	var kept []types.Value
	for _, value := range vm.PendingFinalizations {
		if value.Type() != types.TYPE_ANON {
			continue
		}
		if view, ok := vm.Store.Get(value.ID()); ok && view.Anonymous {
			kept = append(kept, value)
		}
	}
	vm.PendingFinalizations = kept
	vm.pendingWaifIDs = nil
	vm.pendingFinalizationAnonIDs = nil
	clear(vm.recentFinalizationCandidates[:])
}

// AutoRecycleOrphanAnonymousWith recycles anonymous objects that are not reachable
// from any persistent non-anonymous object's properties.
func AutoRecycleOrphanAnonymousWith(store *dbstore.Store, session *builtins.Session, ctx *task.Context) {
	AutoRecycleOrphanAnonymousSince(store, session, session.NewExecution(ctx, nil), 0, nil)
}

// AnonGCRequest is one deferred orphan-anonymous collection request: recycle
// anonymous objects with ids >= MinID that are unreachable, using Ctx for the
// recycle() calls. OwnRefs holds the anonymous ids the requesting task's own VM
// referenced, snapshotted at defer time by the goroutine that owned that VM. A
// completed task's VM is released before the flush runs, so its locals cannot be
// walked then; capturing the ids up front keeps them as roots without retaining
// the *VM (which a concurrent flush must never touch).
type AnonGCRequest struct {
	Ctx       *task.Context
	Task      *task.State
	MinID     types.ObjID
	OwnRefs   map[types.ObjID]struct{}
	TaskOwned bool
}

// RecycleOrphanAnonymousBatch settles several deferred collection requests
// with a single persistent-reachability build. Per-task collection pays a
// full-database property sweep per finished task, which is prohibitive on
// large databases; batching preserves the liveness check (reachability plus
// every live task's VM references at flush time) and only delays when an orphan
// is recycled.
//
// siblingRefs holds the anonymous ids snapshotted from every live task's VM under
// the engine lock. Together with each request's OwnRefs it covers the same root
// set the inline per-task sweep saw, without walking a *VM here — so a task running
// concurrently on another goroutine is never read.
//
// release is given each property value of a recycled orphan that may hold a
// WAIF or an anonymous object.
func RecycleOrphanAnonymousBatch(store *dbstore.Store, session *builtins.Session, requests []AnonGCRequest, siblingRefs map[types.ObjID]struct{}, release func(*task.Context, types.Value)) {
	if store == nil || session == nil || len(requests) == 0 {
		return
	}

	minFloor := requests[0].MinID
	for _, req := range requests[1:] {
		if req.MinID < minFloor {
			minFloor = req.MinID
		}
	}
	if !store.HasAnonymousAtOrAbove(minFloor) {
		return
	}

	reachable := buildPersistentAnonymousReachability(store)
	liveRefs := make(map[types.ObjID]struct{}, len(siblingRefs))
	for id := range siblingRefs {
		liveRefs[id] = struct{}{}
	}
	for _, req := range requests {
		for id := range req.OwnRefs {
			liveRefs[id] = struct{}{}
		}
	}
	expandAnonymousReachability(store, store.DirectTxn(), reachable, liveRefs)

	recycleFn, ok := session.Registry().Get("recycle")
	if !ok {
		return
	}

	// Freeze one candidate snapshot at the lowest request floor before invoking
	// any recycle callback. A callback may create and persist a new anonymous
	// object; recomputing candidates for a later request against stale reachability
	// would incorrectly recycle that newly-live object. Filtering this one slice
	// per request preserves request/context order with O(candidate count) memory.
	frozenCandidates := store.AnonymousRecycleCandidates(reachable, minFloor)

	recycleFrozenAnonymousCandidates(requests, frozenCandidates, func(request AnonGCRequest, id types.ObjID) {
		// Best-effort cleanup: recycle() handles missing/already-invalid objects.
		execution := session.NewExecution(request.Ctx, request.Task)
		if release != nil {
			execution.ReleaseFinalizable = func(held types.Value) { release(request.Ctx, held) }
		}
		_ = execution.RecycleOrphanAnonymous(recycleFn, types.NewAnon(id))
	})
}

// recycleFrozenAnonymousCandidates routes one immutable candidate snapshot
// through request contexts in request order. Filtering by each floor and global
// de-duplication reproduce the old per-request behavior without retaining one
// candidate slice per request.
func recycleFrozenAnonymousCandidates(requests []AnonGCRequest, frozenCandidates []types.ObjID, recycle func(AnonGCRequest, types.ObjID)) {
	recycled := make(map[types.ObjID]struct{}, len(frozenCandidates))
	for _, req := range requests {
		// Later requests cannot route another callback once the frozen list is
		// exhausted. Avoid rescanning every handled ID for each pending request.
		if len(recycled) == len(frozenCandidates) {
			return
		}
		if req.Ctx == nil {
			continue
		}
		for _, id := range frozenCandidates {
			if id < req.MinID {
				continue
			}
			if _, done := recycled[id]; done {
				continue
			}
			recycled[id] = struct{}{}
			recycle(req, id)
		}
	}
}

// AutoRecycleOrphanAnonymousSince performs orphan-anonymous collection but only
// recycles anonymous objects with IDs >= minID. This lets task/eval callers
// collect objects created during the current execution without sweeping
// pre-existing database state.
// siblingRefs holds anonymous IDs already collected from other tasks' VMs (under the
// engine lock, so they were snapshotted without racing those tasks). localVMs are
// VMs owned by the calling goroutine (this task's own VM), safe to walk here.
func AutoRecycleOrphanAnonymousSince(store *dbstore.Store, session *builtins.Session, execution *builtins.Execution, minID types.ObjID, siblingRefs map[types.ObjID]struct{}, localVMs ...*VM) {
	if execution == nil || execution.Context == nil || store == nil || session == nil {
		return
	}
	ctx := execution.Context

	// Fast path: recycle candidates are restricted to anonymous objects with
	// ids >= minID, so when the finished task created none the reachability
	// sweep below is a guaranteed no-op. Skipping it matters: the sweep walks
	// every persistent object's property tree, which is prohibitive to pay
	// after every task on a large database.
	if !store.HasAnonymousAtOrAbove(minID) {
		return
	}

	reachable := buildPersistentAnonymousReachability(store)
	liveRefs := make(map[types.ObjID]struct{}, len(siblingRefs))
	for id := range siblingRefs {
		liveRefs[id] = struct{}{}
	}
	if execution.CollectAnonymousRefs != nil {
		execution.CollectAnonymousRefs(liveRefs)
	}
	for _, exec := range localVMs {
		collectAnonymousRefsFromVM(exec, liveRefs)
	}
	expandAnonymousReachability(store, ctx.StoreTxn, reachable, liveRefs)

	candidates := store.AnonymousRecycleCandidates(reachable, minID)
	if len(candidates) == 0 {
		return
	}

	recycleFn, ok := session.Registry().Get("recycle")
	if !ok {
		return
	}

	for _, id := range candidates {
		// Best-effort cleanup: recycle() handles missing/already-invalid objects.
		_ = recycleFn(execution, []types.Value{types.NewAnon(id)})
	}
}
