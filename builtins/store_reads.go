package builtins

import (
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func readTxn(ctx *Execution) *dbstore.StoreTxn {
	ctx.ensureStoreTxn()
	return ctx.StoreTxn
}

// markLiveStoreMutated records that this builtin mutated the live Store directly,
// outside the task's transaction. It flags both the context (so the engine will
// not retry the task — a retry would re-apply the un-rollback-able mutation) and the
// transaction (so commit uses the coarse path). Each mutating builtin separately
// adopts only the object facets changed by its own mutation.
func markLiveStoreMutated(ctx *Execution) {
	if ctx == nil {
		return
	}
	ctx.LiveStoreMutated = true
	readTxn(ctx).MarkLiveMutated()
}

// markIrreversible records an effect outside the store that a re-run would repeat.
func markIrreversible(ctx *Execution) {
	if ctx != nil && ctx.Context != nil {
		ctx.IrreversibleSideEffect = true
	}
}

// beginIrreversible must precede a builtin's first effect outside the store
// that a whole-task re-run could not undo. It crosses the boundary as the
// builtin's descriptor declares (Descriptor.Boundary), marks the attempt and
// reports whether the act may proceed. False means the runtime is abandoning
// this attempt (see task.Context.BeforeIrreversibleEffect) and the builtin
// returns abortedAttempt() having done nothing. builtin names the builtin
// crossing the boundary, for that lookup and the commit gate accounting.
func beginIrreversible(ctx *Execution, builtin string) bool {
	if !crossBoundary(ctx, builtin) {
		return false
	}
	markIrreversible(ctx)
	return true
}

// enterGate takes the commit gate for a builtin that acts on the store only but
// cannot stage its work. It reports whether the act may proceed, as
// beginIrreversible does.
func enterGate(ctx *Execution, builtin string) bool { return crossBoundary(ctx, builtin) }

func crossBoundary(ctx *Execution, builtin string) bool {
	if ctx == nil || ctx.Context == nil {
		return true
	}
	tc := ctx.Context
	// Counted per calling site for the conflict census; nothing without tracking.
	tc.StoreTxn.NoteBuiltinCall(builtin)
	if tc.ConflictRetryRequested {
		return false
	}
	if tc.IrreversibleSideEffect || tc.LiveStoreMutated || tc.BeforeIrreversibleEffect == nil {
		return true // the boundary is behind us, or this context has no retry to protect
	}
	if ctx.ExternalIO != nil && ctx.CanSuspend && ctx.Registry.splitsSlice(builtin) {
		ctx.SplitIO = ctx.ExternalIO.BeginExternalIO(builtin)
		return ctx.SplitIO
	}
	return !tc.BeforeIrreversibleEffect(builtin)
}

// abortedAttempt is the result a builtin returns when beginIrreversible
// refused; the VM unwinds on it and the runtime re-runs the task.
func abortedAttempt() types.Result {
	return types.Result{Flow: types.FlowAbortAttempt}
}

// beforeCoarse is the prologue of every coarse builtin: cross the
// irreversible-effect boundary, then flush staged topology to live. When ok is
// false the builtin returns res as is. builtin names the calling builtin.
func beforeCoarse(ctx *Execution, builtin string) (res types.Result, ok bool) {
	if !enterGate(ctx, builtin) {
		return abortedAttempt(), false
	}
	// Standalone hooks and tasks that cannot retry keep their transaction
	// when validation under the gate fails. Its preflight reads cannot
	// authorize a live mutation or a flush after that failure.
	if readTxn(ctx).ValidationFailed() {
		return types.Err(types.E_INVARG), false
	}
	if errCode := flushStagedBeforeCoarse(ctx); errCode != types.E_NONE {
		return types.Err(errCode), false
	}
	return types.Result{}, true
}

// flushStagedBeforeCoarse ensures the live store reflects this task's staged
// decentralized writes (a prior create/move/recycle) before a COARSE builtin
// (renumber/chparent/add_verb/...) reads or mutates the live store mid-task, so the
// coarse builtin never observes stale live state. After it the task is treated as
// having mutated the live store directly (non-retryable, coarse commit). A flush
// failure is returned without marking the task live-mutated. Read-set validation
// conflicts remain retryable with staged writes intact; terminal operation-preflight
// failures retain the private view but make the transaction non-recommittable. No-op
// when nothing is staged.
func flushStagedBeforeCoarse(ctx *Execution) types.ErrorCode {
	tx := readTxn(ctx)
	// Before the live store moves under this task, convert its memoized verb
	// resolutions into ordinary scan marks (see StoreTxn.PrepareLiveMutation).
	tx.PrepareLiveMutation()
	if !tx.HasStagedTopology() {
		return types.E_NONE
	}
	if tx.HasStagedVerbDeletes() {
		next, published, errCode := tx.CommitAndRenew()
		if errCode != types.E_NONE {
			return errCode
		}
		ctx.StoreTxn = next
		if published {
			markLiveStoreMutated(ctx)
		}
		return types.E_NONE
	}
	if errCode := tx.FlushStagedToLive(); errCode != types.E_NONE {
		return errCode
	}
	markLiveStoreMutated(ctx)
	return types.E_NONE
}

func objectExistsForRead(ctx *Execution, objID types.ObjID) types.ErrorCode {
	return readTxn(ctx).ObjectExists(objID)
}

func validForRead(ctx *Execution, objID types.ObjID) bool {
	return readTxn(ctx).Valid(objID)
}

func objectOwnerForRead(ctx *Execution, objID types.ObjID) (types.ObjID, types.ErrorCode) {
	return readTxn(ctx).ObjectOwner(objID)
}

func objectIsAnonymousForRead(ctx *Execution, objID types.ObjID) (bool, types.ErrorCode) {
	return readTxn(ctx).ObjectIsAnonymous(objID)
}

func hasObjectFlagForRead(ctx *Execution, objID types.ObjID, flag dbstore.ObjectFlags) (bool, types.ErrorCode) {
	return readTxn(ctx).HasObjectFlag(objID, flag)
}

func objectAllowsForRead(ctx *Execution, objID types.ObjID, flag dbstore.ObjectFlags) (bool, types.ErrorCode) {
	if ctx.IsWizard() {
		return dbstore.ObjectAllows(types.ObjNothing, 0, ctx.Programmer, true, flag), types.E_NONE
	}
	owner, errCode := objectOwnerForRead(ctx, objID)
	if errCode != types.E_NONE {
		return false, errCode
	}
	if dbstore.ObjectAllows(owner, 0, ctx.Programmer, false, flag) {
		return true, types.E_NONE
	}
	flags, errCode := readTxn(ctx).ObjectFlags(objID)
	if errCode != types.E_NONE {
		return false, errCode
	}
	return dbstore.ObjectAllows(owner, flags, ctx.Programmer, false, flag), types.E_NONE
}

func parentForRead(ctx *Execution, objID types.ObjID) (types.ObjID, types.ErrorCode) {
	return readTxn(ctx).Parent(objID)
}

func locationForRead(ctx *Execution, objID types.ObjID) (types.ObjID, types.ErrorCode) {
	return readTxn(ctx).Location(objID)
}

func definedPropertyNamesForRead(ctx *Execution, objID types.ObjID) ([]string, types.ErrorCode) {
	return readTxn(ctx).DefinedPropertyNames(objID)
}

func findPropertyForRead(ctx *Execution, objID types.ObjID, name string) (dbstore.PropertyView, types.ErrorCode) {
	return readTxn(ctx).FindProperty(objID, name)
}

// serverIntOption reads $server_options.<name> at call time, as Toast's
// server_int_option does (server.cc:1420-1428): the value when it is an
// integer, truncated to a C int, otherwise defallt. An execution without a
// store has no $server_options.
func serverIntOption(ctx *Execution, name string, defallt int32) int32 {
	if ctx == nil {
		return defallt
	}
	return serverIntOptionIn(readTxn(ctx), name, defallt)
}

// serverIntOptionIn is serverIntOption read through txn; a nil txn has no
// $server_options.
func serverIntOptionIn(txn *dbstore.StoreTxn, name string, defallt int32) int32 {
	return int32(serverInt64OptionIn(txn, name, int64(defallt)))
}

func serverInt64OptionIn(txn *dbstore.StoreTxn, name string, defallt int64) int64 {
	if txn == nil {
		return defallt
	}
	value := txn.TaskOption(name)
	if value.Type() != types.TYPE_INT {
		return defallt
	}
	return value.Int()
}

func localPropertyForRead(ctx *Execution, objID types.ObjID, name string) (dbstore.PropertyView, bool, types.ErrorCode) {
	return readTxn(ctx).LocalProperty(objID, name)
}

func findVerbForRead(ctx *Execution, objID types.ObjID, name string) (dbstore.VerbView, types.ObjID, error) {
	return readTxn(ctx).FindVerb(objID, name)
}

// findCallableVerbForRead resolves the verb that would actually answer
// obj:verb() — a same-named verb without execute permission does not shadow an
// executable one defined further up the ancestry chain. It mirrors
// findVerbForRead but uses the call-dispatch walk, reading through the task's
// snapshot transaction when one is present.
func findCallableVerbForRead(ctx *Execution, objID types.ObjID, name string) (dbstore.VerbView, types.ObjID, error) {
	return readTxn(ctx).FindCallableVerb(objID, name)
}

func findVerbOnObjectForRead(ctx *Execution, objID types.ObjID, name string) (dbstore.VerbView, error) {
	return readTxn(ctx).FindVerbOnObject(objID, name)
}

func verbByIndexForRead(ctx *Execution, objID types.ObjID, index int) (dbstore.VerbView, types.ErrorCode) {
	return readTxn(ctx).VerbByIndex(objID, index)
}

func resolveVerbByIndexForRead(ctx *Execution, objID types.ObjID, index int) (dbstore.ResolvedVerb, types.ErrorCode) {
	return readTxn(ctx).ResolveVerbByIndex(objID, index)
}
