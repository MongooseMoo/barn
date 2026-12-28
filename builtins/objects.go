package builtins

import (
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// builtinCreate implements create(parent [, owner] [, anonymous] [, args])
// Creates a new object with the given parent(s)
// - First arg: OBJ or list of OBJs
// - Optional args (in order):
//   - Object → owner (must come before anonymous flag)
//   - INT → anonymous flag (any nonzero value)
//   - LIST → init args for :initialize verb (must come last)
//
// - Float or Map is always E_TYPE
// - Owner values < -1 (like -2, -3, -4) are E_INVARG
func builtinCreate(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store
	session := ctx.Session
	if session == nil {
		return types.Err(types.E_INVARG)
	}

	if len(args) < 1 {
		return types.Err(types.E_ARGS)
	}

	var parents []types.ObjID
	parentsFromList := false
	// Parents are OBJ values only (Toast is_obj_or_list_of_objs, objects.cc
	// bf_create): an anonymous object is never a parent.
	switch args[0].Type() {
	case types.TYPE_OBJ:
		parents = []types.ObjID{args[0].ID()}
	case types.TYPE_LIST:
		// Multiple parents
		parentsFromList = true
		elements := args[0].Elements()
		parents = make([]types.ObjID, len(elements))
		for i, elem := range elements {
			if elem.Type() != types.TYPE_OBJ {
				return types.Err(types.E_TYPE)
			}
			parents[i] = elem.ID()
		}
	default:
		return types.Err(types.E_TYPE)
	}

	// Parse optional arguments
	// - Object → owner (must come before anonymous flag, only once)
	// - INT → anonymous flag (only once)
	// - LIST → init args (only once, must be last)
	// - Float or Map is always E_TYPE
	owner := ctx.Programmer
	ownerSpecified := false
	anonymous := false
	anonymousSeen := false
	var initArgs []types.Value

	initArgsSeen := false
	for i := 1; i < len(args); i++ {
		switch args[i].Type() {
		case types.TYPE_OBJ:
			// ObjNum is owner - only valid before anonymous flag and initArgs
			if anonymousSeen {
				return types.Err(types.E_TYPE)
			}
			if ownerSpecified {
				return types.Err(types.E_TYPE)
			}
			if initArgsSeen {
				return types.Err(types.E_TYPE)
			}
			owner = args[i].ID()
			ownerSpecified = true
		case types.TYPE_INT:
			// Toast treats an integer optional argument as the anonymous flag;
			// any non-zero value, including -1, requests an anonymous object.
			if anonymousSeen {
				return types.Err(types.E_TYPE)
			}
			anonymous = args[i].Int() != 0
			anonymousSeen = true
		case types.TYPE_LIST:
			// LIST is initialization arguments (only once)
			if initArgsSeen {
				return types.Err(types.E_TYPE)
			}
			initArgs = args[i].Elements()
			initArgsSeen = true
		case types.TYPE_FLOAT:
			// Float is always an error
			return types.Err(types.E_TYPE)
		case types.TYPE_MAP:
			// Map is always an error
			return types.Err(types.E_TYPE)
		default:
			return types.Err(types.E_TYPE)
		}
	}

	// Validate parents after optional argument types are checked. Toast reports
	// malformed optional argument shapes before invalid parent existence.
	// -1 ($nothing) is valid as a solo parent (means no parent)
	// -1 ($nothing) in a list is E_INVARG
	// Other negative IDs and non-existent objects are E_INVARG.
	for _, parentID := range parents {
		if parentID < -1 {
			return types.Err(types.E_INVARG)
		}
		if parentID == types.ObjNothing {
			if parentsFromList {
				// $nothing in a parent list is invalid
				return types.Err(types.E_INVARG)
			}
			// The only removable entry is a scalar $nothing.
			parents = nil
			break
		}
		if !validForRead(ctx, parentID) {
			return types.Err(types.E_INVARG)
		}
	}

	// Anonymous objects cannot have $nothing as owner.
	if anonymous && owner == types.ObjNothing {
		return types.Err(types.E_INVARG)
	}
	if ownerSpecified && owner != types.ObjNothing &&
		(owner < types.ObjNothing || !validForRead(ctx, owner)) {
		return types.Err(types.E_INVARG)
	}
	programmerIsWizard := ctx.IsWizard()
	if owner != ctx.Programmer && !programmerIsWizard {
		return types.Err(types.E_PERM)
	}

	// Check permissions for creating from each parent
	// - Wizards can create from any object
	// - For anonymous objects: non-wizards need to own parent OR parent has FlagAnonymous
	// - For regular objects: non-wizards need to own parent OR parent has FlagFertile
	if !programmerIsWizard {
		for _, parentID := range parents {
			parentOwner, errCode := objectOwnerForRead(ctx, parentID)
			if errCode != types.E_NONE {
				continue
			}
			isOwner := parentOwner == ctx.Programmer
			if anonymous {
				hasAnonFlag, errCode := hasObjectFlagForRead(ctx, parentID, dbstore.FlagAnonymous)
				if errCode != types.E_NONE {
					continue
				}
				if !isOwner && !hasAnonFlag {
					return types.Err(types.E_PERM)
				}
			} else {
				hasFertile, errCode := hasObjectFlagForRead(ctx, parentID, dbstore.FlagFertile)
				if errCode != types.E_NONE {
					continue
				}
				if !isOwner && !hasFertile {
					return types.Err(types.E_PERM)
				}
			}
		}
	}

	// Parent conflicts are reported only after owner and parent permissions.
	tx := readTxn(ctx)
	if len(parents) > 1 {
		seenParents := make(map[types.ObjID]bool, len(parents))
		for _, parentID := range parents {
			if seenParents[parentID] {
				return failedParentChange(ctx)
			}
			seenParents[parentID] = true
		}
	}
	duplicateProps, errCode := tx.HasDuplicatePropertyInAncestry(parents)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if duplicateProps {
		return failedParentChange(ctx)
	}

	// Number allocation is observable even if the staged object never
	// commits. Retry a mistaken read prediction before reserving any ID.
	if tx.RequireReadTracking() {
		ctx.ConflictRetryRequested = true
		return abortedAttempt()
	}
	var newID types.ObjID
	if !ctx.LiveStoreMutated && !anonymous {
		// Decentralized create: stage the new NUMBERED object so it commits on the fast
		// path. No live mutation, no adopt — the staged object is in the txn cache for
		// read-your-writes (and for :initialize below). A later coarse builtin flushes
		// staged writes to live first (flushStagedBeforeCoarse), so it never reads stale.
		var ec types.ErrorCode
		newID, ec = tx.CreateNumberedObject(parents, owner, ctx.RuntimeOptions.ProtectWaifSlots)
		if ec != types.E_NONE {
			return types.Err(types.E_QUOTA)
		}
	} else {
		// Coarse create: anonymous objects (out-of-band, no slot), a task that has
		// already live-mutated, or no transaction. store.CreateObject reads the parents
		// from LIVE (to copy their inherited properties), so any parent staged by an
		// earlier decentralized create in this same task must be flushed to live first —
		// otherwise an anonymous child of a just-created numbered object inherits from a
		// parent the coarse store cannot see yet (E_INVIND on later property access).
		if res, ok := beforeCoarse(ctx, "create"); !ok {
			return res
		}
		tx = readTxn(ctx) // the boundary may have renewed the transaction
		var ec types.ErrorCode
		if anonymous {
			newID, ec = tx.CreateObject(parents, owner, true)
			if ec == types.E_NONE {
				// Toast's anonymous create runs db_set_last_used_objid(last)
				// (db_make_anonymous), dropping a recycled top slot.
				tx.DropEmptyTopSlot()
			}
		} else {
			newID, ec = store.DirectTxn().CreateNumberedObject(parents, owner, ctx.RuntimeOptions.ProtectWaifSlots)
		}
		if ec != types.E_NONE {
			return types.Err(types.E_QUOTA)
		}
		markLiveStoreMutated(ctx)
		if ec := tx.AdoptLiveObject(newID); ec != types.E_NONE {
			return types.Err(ec)
		}
		adoptIDs := append([]types.ObjID{newID}, parents...)
		if ec := tx.AdoptLiveRelationships(adoptIDs...); ec != types.E_NONE {
			return types.Err(ec)
		}
	}

	// Call :initialize verb if it exists
	created := types.NewObj(newID)
	if anonymous {
		created = types.NewAnon(newID)
		stampFinalizerCreator(ctx, created)
		if ctx.Task != nil && ctx.Task.ID == ctx.TaskID {
			ctx.Task.NoteCreatedAnonymous(newID)
		}
	}
	if ctx.PushInitialize != nil {
		return ctx.PushInitialize(created, initArgs, "create")
	}
	// The :initialize verb receives the init args and can set up the new object
	// If verb not found (E_VERBNF), that's fine - just means no initialize
	// Other errors should be propagated
	result := session.CallVerb(newID, "initialize", initArgs, ctx)
	if result.Flow == types.FlowException {
		if result.Error != types.E_VERBNF {
			// Real error - propagate it
			return result
		}
		// E_VERBNF is fine - no initialize verb
	}

	// Return AnonValue for anonymous objects, ObjValue for regular
	if anonymous {
		return types.Ok(types.NewAnon(newID))
	}
	return types.Ok(types.NewObj(newID))
}

// failedParentChange is create()'s E_INVARG when its parents cannot be set
// (duplicate parents or a property defined on more than one). Toast finds that
// in db_change_parents after creating the object, then destroys it and runs
// db_set_last_used_objid(last) (objects.cc bf_create), which drops a recycled
// top slot.
func failedParentChange(ctx *Execution) types.Result {
	if readTxn(ctx).RequireReadTracking() {
		ctx.ConflictRetryRequested = true
		return abortedAttempt()
	}
	if res, ok := beforeCoarse(ctx, "create"); !ok {
		return res
	}
	if readTxn(ctx).DropEmptyTopSlot() {
		markLiveStoreMutated(ctx)
	}
	return types.Err(types.E_INVARG)
}

func (r *Session) startRecycle(id types.ObjID) bool {
	state := &r.runtime.recycle
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.ids[id] > 0 {
		return false
	}
	state.ids[id] = 1
	return true
}

// RestoreRecycleGuards atomically reserves anonymous objects whose recycle
// continuations were restored from persistent task state. Numbered objects do
// not have a recycle reservation.
func (r *Session) RestoreRecycleGuards(ids []types.ObjID) bool {
	state := &r.runtime.recycle
	state.mu.Lock()
	defer state.mu.Unlock()

	restored := make(map[types.ObjID]struct{}, len(ids))
	for _, id := range ids {
		if state.ids[id] > 0 {
			return false
		}
		if _, exists := restored[id]; exists {
			return false
		}
		restored[id] = struct{}{}
	}
	for id := range restored {
		state.ids[id] = 1
	}
	return true
}

// EndRecycle releases an anonymous reservation after completion or a callback
// error. Numbered objects permit overlapping recycle hooks and need no guard.
func (r *Session) EndRecycle(object types.Value) {
	if !object.IsAnonymous() {
		return
	}
	state := &r.runtime.recycle
	state.mu.Lock()
	defer state.mu.Unlock()
	delete(state.ids, object.ID())
}

// builtinRecycle implements recycle(object)
// Destroys an object and invokes :recycle lifecycle hooks.
type RecycleLifecycleRequest struct {
	Object      types.Value
	OldParents  []types.ObjID
	OldChildren []types.ObjID
	OldContents []types.ObjID
	OldLocation types.ObjID
}

// RecycleOrphanAnonymous invokes recycle for a candidate selected by runtime GC.
// The authority belongs to this invocation, separate from the releasing task
// and from the execution that runs the object's recycle verb.
func (ctx *Execution) RecycleOrphanAnonymous(recycle BuiltinFunc, object types.Value) types.Result {
	if !object.IsAnonymous() {
		return types.Err(types.E_TYPE)
	}
	collector := *ctx
	collector.collectingOrphan = true
	return recycle(&collector, []types.Value{object})
}

func builtinRecycle(ctx *Execution, args []types.Value) types.Result {
	session := ctx.Session
	if session == nil {
		return types.Err(types.E_INVARG)
	}

	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}

	objID, ok := objectArg(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}

	if !validForRead(ctx, objID) {
		// Object doesn't exist or was already recycled - both are E_INVARG.
		return types.Err(types.E_INVARG)
	}
	if ctx.collectingOrphan {
		if anonymous, ec := objectIsAnonymousForRead(ctx, objID); ec != types.E_NONE || !anonymous {
			return types.Err(types.E_INVARG)
		}
	} else {
		owner, ownerErr := objectOwnerForRead(ctx, objID)
		if ownerErr != types.E_NONE {
			return types.Err(ownerErr)
		}
		if owner != ctx.Programmer && !ctx.IsWizard() {
			return types.Err(types.E_PERM)
		}
	}

	var oldParents []types.ObjID
	var oldChildren []types.ObjID
	var oldContents []types.ObjID
	var oldLocation types.ObjID
	tx := readTxn(ctx)
	var errCode types.ErrorCode
	oldParents, errCode = tx.Parents(objID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	oldChildren, errCode = tx.Children(objID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	oldContents, errCode = tx.Contents(objID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	oldLocation, errCode = tx.Location(objID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}

	request := RecycleLifecycleRequest{
		Object: args[0], OldParents: oldParents, OldChildren: oldChildren,
		OldContents: oldContents, OldLocation: oldLocation,
	}
	// Only anonymous objects have a recycle guard (Toast objects.cc bf_recycle).
	// Its session-wide reservation is observable, so validate before acquiring it.
	// A numbered object's hook and cleanup can remain in the retryable transaction.
	if args[0].IsAnonymous() {
		if !beginIrreversible(ctx, "recycle") {
			return abortedAttempt()
		}
		ctx.IrreversibleSideEffect = true
		if !session.startRecycle(objID) {
			return types.Err(types.E_INVARG)
		}
	}
	if ctx.PushRecycleLifecycle != nil {
		return ctx.PushRecycleLifecycle(request)
	}
	hookResult := session.CallVerb(objID, "recycle", []types.Value{}, ctx)
	return FinishRecycleLifecycle(ctx, request, hookResult)
}

// FinishRecycleLifecycle applies topology cleanup after the object's recycle
// verb has completed on either the owning VM or a synchronous test host.
func FinishRecycleLifecycle(ctx *Execution, request RecycleLifecycleRequest, hookResult types.Result) types.Result {
	if request.Object.IsAnonymous() {
		// A failed resumed attempt must leave its committed anonymous reservation
		// held for the restored continuation, including the early error paths.
		if !beginIrreversible(ctx, "recycle") {
			return abortedAttempt()
		}
		ctx.IrreversibleSideEffect = true
		defer ctx.Session.EndRecycle(request.Object)
	}
	store := ctx.Store
	tx := readTxn(ctx)
	objID := request.Object.ID()
	oldParents := request.OldParents
	oldContents := request.OldContents
	oldLocation := request.OldLocation
	// Toast's unwind_stack frees the :exitfunc activations a raising recycle
	// hook leaves bf_recycle to push, so none of them runs.
	runExitfuncs := !hookResult.IsError() || hookResult.Error == types.E_VERBNF

	// Destroying the object releases the references its property values hold,
	// as Toast's db_destroy_object frees them. It does not recycle the anonymous
	// objects they point to: one that another property, a variable or a value
	// elsewhere still references stays valid. Hand the values to the release
	// ledger, the path a variable's old value takes, so the deferred collector
	// recycles each anonymous object only once nothing reaches it.
	if ctx.ReleaseFinalizable != nil {
		errCode := tx.VisitFinalizablePropertyValues(objID, ctx.ReleaseFinalizable)
		if errCode != types.E_NONE {
			return types.Err(types.E_INVARG)
		}
		// Its children lose their overrides of the properties it defines.
		for _, child := range request.OldChildren {
			store.VisitSubtreeFinalizableValues(child, ctx.ReleaseFinalizable)
		}
	}

	for _, contentID := range oldContents {
		content := moveObjectReferenceForRead(ctx, contentID)
		if ec := applyRecycleMove(ctx, contentID, objID); ec != types.E_NONE {
			return types.Err(ec)
		}
		if !runExitfuncs {
			continue
		}
		if _, _, err := findVerbForRead(ctx, objID, "exitfunc"); err == nil {
			result := ctx.Session.CallVerb(objID, "exitfunc", []types.Value{content}, ctx)
			if result.IsError() && result.Error != types.E_VERBNF {
				return result
			}
		}
	}
	if oldLocation != types.ObjNothing {
		if ec := applyRecycleMove(ctx, objID, oldLocation); ec != types.E_NONE {
			return types.Err(ec)
		}
		if runExitfuncs {
			if _, _, err := findVerbForRead(ctx, oldLocation, "exitfunc"); err == nil {
				result := ctx.Session.CallVerb(oldLocation, "exitfunc", []types.Value{request.Object}, ctx)
				if result.IsError() && result.Error != types.E_VERBNF {
					return result
				}
			}
		}
	}

	// Recycle: decentralized for a SIMPLE, non-player object in a not-yet-live-mutated
	// task (the common create;recycle build shape); otherwise the coarse store.Recycle,
	// which reparents children and boots player connections. The anon cascade above
	// sets liveMutated when it fires, so objects holding anon refs correctly go coarse.
	isPlayer, _ := hasObjectFlagForRead(ctx, objID, dbstore.FlagUser)
	isAnon, _ := objectIsAnonymousForRead(ctx, objID)
	decentralized := false
	tx = readTxn(ctx) // an exitfunc hook above may have crossed the boundary and renewed the transaction
	if !ctx.LiveStoreMutated && !isPlayer && !isAnon {
		// Anonymous objects live out-of-band with no numbered slot, so the decentralized
		// committer (which publishes into numbered slots) can't tombstone one — they stay
		// coarse. Players stay coarse too (the connection boot is an irreversible side
		// effect that must not run on a staged, retryable recycle).
		handled, ec := tx.RecycleObject(objID)
		if ec != types.E_NONE {
			return types.Err(ec)
		}
		decentralized = handled
	}
	if decentralized {
		// Staged tombstone; invalidate the verb cache. No player boot (non-player), no
		// ForgetObject — the reads RecycleObject recorded are the conflict guard against
		// a concurrent move-into/create-under the dying object.
		store.NoteVerbCacheClear()
	} else {
		// Coarse recycle reads/reparents through the LIVE store, so flush any topology this
		// task staged decentrally first (e.g. a just-created child of the object being
		// recycled) — otherwise store.Recycle cannot see it. Mirrors the coarse create path.
		if res, ok := beforeCoarse(ctx, "recycle"); !ok {
			return res
		}
		tx = readTxn(ctx)
		children, errCode := tx.Children(objID)
		if errCode != types.E_NONE {
			// The hook may already have recycled the target. Report the same
			// error as the live recycle below for an invalid object.
			return types.Err(types.E_INVARG)
		}
		anonymousChildren, errCode := tx.AnonymousChildren(objID)
		if errCode != types.E_NONE {
			return types.Err(types.E_INVARG)
		}
		children = append(children, anonymousChildren...)
		if tx.RecycleMayConflict(children) {
			// Toast gives the children their new parents one at a time and stops
			// at the first it cannot, leaving the object valid (bf_recycle,
			// objects.cc).
			for _, child := range children {
				parents := tx.ParentsAfterRecycle(child, objID)
				conflict, errCode := tx.HasDuplicatePropertyInAncestry(parents)
				if errCode == types.E_NONE && conflict {
					errCode = types.E_INVARG
				}
				if errCode == types.E_NONE {
					errCode = changeParentsLive(ctx, child, parents)
				}
				if errCode != types.E_NONE {
					return types.Err(errCode)
				}
			}
			children, anonymousChildren = nil, nil
		}
		if err := tx.RecycleLiveObject(objID); err != nil {
			return types.Err(types.E_INVARG)
		}
		markLiveStoreMutated(ctx)
		tx.ForgetObject(objID)
		adoptIDs := append([]types.ObjID{}, oldParents...)
		adoptIDs = append(adoptIDs, children...)
		adoptIDs = append(adoptIDs, oldContents...)
		if oldLocation != types.ObjNothing {
			adoptIDs = append(adoptIDs, oldLocation)
		}
		liveAdoptIDs := adoptIDs[:0]
		for _, id := range adoptIDs {
			if store.DirectTxn().Valid(id) {
				liveAdoptIDs = append(liveAdoptIDs, id)
			}
		}
		if errCode := tx.AdoptLiveRelationships(liveAdoptIDs...); errCode != types.E_NONE {
			return types.Err(errCode)
		}
		for _, child := range anonymousChildren {
			if store.DirectTxn().Valid(child) {
				if errCode := tx.AdoptLiveVerbs(child); errCode != types.E_NONE {
					return types.Err(errCode)
				}
			}
		}
		for _, child := range children {
			parents, errCode := tx.Parents(child)
			if errCode != types.E_NONE {
				continue // Live recycle skips invalid children.
			}
			// Recycle replaces the link to the recycled object with links to its
			// parents. All remaining ancestors were already present, so replay
			// staged writes to the inherited slots the live reseed kept.
			if errCode := tx.ReseedInheritedProperties(child, parents); errCode != types.E_NONE {
				return types.Err(errCode)
			}
		}
		if cm := hostOf(ctx).ConnManager; cm != nil {
			_ = cm.RecyclePlayer(objID)
		}
		store.NoteVerbCacheClear()
	}
	if result, ok := fixupRecycledOwner(ctx, objID); !ok {
		return result
	}
	if hookResult.IsError() && hookResult.Error != types.E_VERBNF {
		return hookResult
	}

	return types.Ok(types.NewInt(0))
}

// fixupRecycledOwner gives #-1 every object, verb and property slot the
// recycled object owned, as Toast's db_fixup_owners does before
// db_destroy_object (bf_recycle, objects.cc; SAFE_RECYCLE is on in
// options.h). Without it a recycled player's objects stay owned by an
// invalid id, so a later programmer with that id still controls them.
func fixupRecycledOwner(ctx *Execution, objID types.ObjID) (types.Result, bool) {
	tx := readTxn(ctx)
	objects, verbs, props := tx.OwnerReferences(objID)
	nothing := types.ObjNothing
	for _, id := range objects {
		if ec := tx.SetObjectOwner(id, nothing); ec != types.E_NONE {
			return types.Err(ec), false
		}
	}
	for _, ref := range props {
		if ec := tx.SetPropertyInfo(ref.Object, ref.Name, &nothing, nil); ec != types.E_NONE {
			return types.Err(ec), false
		}
	}
	if len(verbs) == 0 {
		return types.Result{}, true
	}
	// Verb metadata is written to the live store, as set_verb_info does.
	if res, ok := beforeCoarse(ctx, "recycle"); !ok {
		return res, false
	}
	tx = readTxn(ctx)
	for _, ref := range verbs {
		verb, ec := tx.VerbByIndex(ref.Object, ref.Index)
		if ec != types.E_NONE {
			return types.Err(ec), false
		}
		if ec := ctx.Store.SetVerbInfoByIndexWithNamesString(ref.Object, ref.Index, nothing, verb.Perms, verb.NamesString); ec != types.E_NONE {
			return types.Err(ec), false
		}
		markLiveStoreMutated(ctx)
		if ec := tx.AdoptLiveVerbs(ref.Object); ec != types.E_NONE {
			return types.Err(ec), false
		}
	}
	ctx.Store.NoteVerbCacheClear()
	return types.Result{}, true
}

// NextRecycleExit moves one current content, or the object itself, to nothing.
// The VM invokes exitfunc before requesting the next move.
func NextRecycleExit(ctx *Execution, object types.Value) (types.Value, types.Value, types.Result) {
	if object.IsAnonymous() {
		if result, ok := beforeCoarse(ctx, "recycle"); !ok {
			return types.None, types.None, result
		}
		ctx.IrreversibleSideEffect = true
	}
	tx := readTxn(ctx)
	if !tx.Valid(object.ID()) {
		return types.None, types.None, types.Err(types.E_INVARG)
	}
	contents, ec := tx.Contents(object.ID())
	if ec != types.E_NONE {
		return types.None, types.None, types.Err(ec)
	}
	what := object
	var where types.Value
	if len(contents) > 0 {
		what = moveObjectReferenceForRead(ctx, contents[0])
		where = object
	} else {
		location, ec := tx.Location(object.ID())
		if ec != types.E_NONE {
			return types.None, types.None, types.Err(ec)
		}
		if location == types.ObjNothing {
			return types.None, types.None, types.Ok(types.NewInt(0))
		}
		where = moveObjectReferenceForRead(ctx, location)
	}
	if ec := applyRecycleMove(ctx, what.ID(), where.ID()); ec != types.E_NONE {
		return types.None, types.None, types.Err(ec)
	}
	return where, what, types.Ok(types.NewInt(0))
}

func applyRecycleMove(ctx *Execution, object, oldLocation types.ObjID) types.ErrorCode {
	if !ctx.LiveStoreMutated {
		return readTxn(ctx).MoveObject(object, types.ObjNothing, 0)
	}
	// A prior coarse operation already holds the commit gate. Flush any later
	// staged topology before the direct move and adopt only the relationships it changes.
	if ec := flushStagedBeforeCoarse(ctx); ec != types.E_NONE {
		return ec
	}
	if errCode := ctx.Store.DirectTxn().MoveObject(object, types.ObjNothing, 0); errCode != types.E_NONE {
		return errCode
	}
	markLiveStoreMutated(ctx)
	return readTxn(ctx).AdoptLiveRelationships(object, oldLocation)
}

// builtinValid implements valid(object [, expected incarnation])
// Tests if an object exists and is not recycled
// Accepts both ObjValue and IntValue (integers are implicitly converted to object IDs)
// Waifs are never valid (always returns 0)
func builtinValid(ctx *Execution, args []types.Value) types.Result {
	// Waifs are never valid
	if args[0].Type() == types.TYPE_WAIF {
		return types.Ok(types.NewInt(0))
	}

	// Toast bf_valid (objects.cc) accepts only object-flavored values
	// (is_object(): OBJ/ANON/WAIF); anything else — including plain ints —
	// is E_TYPE. Mongoose room titles depend on valid(<int>) raising: the
	// debug-off title verb treats the E_TYPE value as false.
	var objID types.ObjID
	switch args[0].Type() {
	case types.TYPE_OBJ, types.TYPE_ANON:
		objID = args[0].ID()
	default:
		return types.Err(types.E_TYPE)
	}

	if !validForRead(ctx, objID) {
		return types.Ok(types.NewInt(0))
	}
	if len(args) == 1 {
		return types.Ok(types.NewInt(1))
	}

	// Only under VALID_INCARNATION does admission let a second argument
	// through (Signature.IncarnationArgs). Mongoose fork bf_valid (objects.cc):
	// valid(object, expected) also requires the object's incarnation_id
	// property, read with the ordinary read permission, to be a nonempty
	// string equal to expected. A missing property does not match; an
	// unreadable one raises E_PERM.
	prop, errCode := readTxn(ctx).FindProperty(objID, "incarnation_id")
	if errCode == types.E_PROPNF {
		return types.Ok(types.NewInt(0))
	}
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if !readTxn(ctx).AllowsProperty(ctx.Programmer, prop, dbstore.PropRead) {
		return types.Err(types.E_PERM)
	}
	if prop.Value.Type() == types.TYPE_STR && prop.Value.Str() != "" && prop.Value.Str() == args[1].Str() {
		return types.Ok(types.NewInt(1))
	}
	return types.Ok(types.NewInt(0))
}

// builtinMaxObject implements max_object()
// Returns the highest allocated object as an object value.
func builtinMaxObject(ctx *Execution, args []types.Value) types.Result {
	// Read through the transaction so a decentralized create() staged earlier in this
	// verb is visible to max_object() (read-your-writes).
	maxID := readTxn(ctx).MaxObject()
	return types.Ok(types.NewObj(types.ObjID(maxID)))
}

func objectsDescriptors() []Descriptor {
	return []Descriptor{
		function("create", Ambient, builtinCreate, 1, 4, -1, -1, -1, -1),
		function("recycle", Ambient, builtinRecycle, 1, 1, -1),
		// Stock Toast registers valid(ANY); the Mongoose fork registers
		// valid(ANY [, STR]) (objects.cc register_function("valid", 1, 2, ...)).
		function("valid", Ambient, builtinValid, 1, 1, -1).incarnationArgs(int64(types.TYPE_STR)).repeatable(),
		function("max_object", Snapshot, builtinMaxObject, 0, 0).repeatable(),
	}
}
