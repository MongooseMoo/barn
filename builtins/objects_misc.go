package builtins

import (
	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/types"
)

// builtinRenumber implements renumber(obj) - wizard only
// Reassigns object to lowest available object ID
// Returns the new object ID
func builtinRenumber(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store

	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}

	// Get object to renumber
	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	oldID := objVal.ID()

	// Check object is valid
	if !validForRead(ctx, oldID) {
		return types.Err(types.E_INVARG)
	}
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	// The checks above read only the task's view, so a failing call never
	// takes the commit gate (#1298). What follows reads the live store.
	if res, ok := beforeCoarse(ctx, "renumber"); !ok {
		return res
	}

	// Find lowest available ID
	newID := store.NextRecycledID(0, ctx.RuntimeOptions.ProtectWaifSlots)

	// If lowest free ID is same or higher, nothing to do
	if newID == types.ObjNothing || newID >= oldID {
		return types.Ok(types.NewObj(oldID))
	}

	var oldParents []types.ObjID
	var oldChildren []types.ObjID
	var oldAnonymousChildren []types.ObjID
	var oldContents []types.ObjID
	var oldLocation types.ObjID
	tx := readTxn(ctx)
	var errCode types.ErrorCode
	oldParents, errCode = tx.Parents(oldID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	oldChildren, errCode = tx.Children(oldID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	oldAnonymousChildren, errCode = tx.AnonymousChildren(oldID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	oldContents, errCode = tx.Contents(oldID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	oldLocation, errCode = tx.Location(oldID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}

	// Renumber the object
	err := tx.RenumberLiveObject(oldID, newID)
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	markLiveStoreMutated(ctx)
	tx.MoveStagedObjectWrites(oldID, newID)
	tx.ForgetObject(oldID)
	if errCode := tx.AdoptLiveObject(newID); errCode != types.E_NONE {
		return types.Err(errCode)
	}
	tx.ApplyStagedObjectWrites(newID)
	adoptIDs := append([]types.ObjID{newID}, oldParents...)
	adoptIDs = append(adoptIDs, oldChildren...)
	adoptIDs = append(adoptIDs, oldAnonymousChildren...)
	adoptIDs = append(adoptIDs, oldContents...)
	if oldLocation != types.ObjNothing {
		adoptIDs = append(adoptIDs, oldLocation)
	}
	if errCode := tx.AdoptLiveRelationships(adoptIDs...); errCode != types.E_NONE {
		return types.Err(errCode)
	}
	// The connection keeps the old number, which is no longer valid.
	closeRecycledConnection(ctx, oldID)

	return types.Ok(types.NewObj(newID))
}

// builtinNewWaif implements new_waif() - creates a new waif instance
// The waif's class is the caller (the object whose verb called new_waif)
// The waif's owner is the programmer (task permissions)
func builtinNewWaif(ctx *Execution, args []types.Value) types.Result {
	callerID := ctx.ThisObj
	receiver := ctx.ThisValue
	if !receiver.IsNone() {
		switch receiver.Type() {
		case types.TYPE_OBJ, types.TYPE_ANON:
			callerID = receiver.ID()
		default:
			return types.Err(types.E_INVIND)
		}
	}

	// Caller must be a valid object (not $nothing or invalid)
	if callerID < 0 {
		return types.Err(types.E_INVIND)
	}

	isAnonymous, errCode := objectIsAnonymousForRead(ctx, callerID)
	if errCode != types.E_NONE {
		return types.Err(types.E_INVIND)
	}
	if isAnonymous || receiver.IsAnonymous() {
		return types.Err(types.E_INVARG)
	}

	// Owner is the programmer (task permissions)
	owner := ctx.Programmer

	// Create the waif
	waif := types.NewWaif(callerID, owner)
	readTxn(ctx).RegisterWaif(waif)
	stampFinalizerCreator(ctx, waif)
	// Most ways to discard a value record nothing, so each new WAIF is a
	// candidate from the start: the boundary decision finds whether it is held.
	ctx.releaseFinalizable(waif)
	return types.Ok(waif)
}

// builtinObjectBytes implements object_bytes(object)
// Returns the size Toast reports for the object, in bytes
// Requires wizard permissions
func builtinObjectBytes(ctx *Execution, args []types.Value) types.Result {
	// Check argument type
	objID, ok := objectArg(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}

	// Check if object is valid (not recycled)
	if objID == types.ObjNothing {
		return types.Err(types.E_INVIND)
	}
	if !validForRead(ctx, objID) {
		return types.Err(types.E_INVIND)
	}

	// Check wizard permissions
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	bytes, errCode := readTxn(ctx).ObjectBytes(objID, nativeProgramBytes)
	if errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewInt(int64(bytes)))
}

// nativeProgramBytes is the size of the program Toast compiles from a verb's
// source. Source that does not compile has no program to count; only a loaded
// database can hold any, and Toast refuses to load it.
func nativeProgramBytes(source []string, loadedVersion int) int {
	if loadedVersion == 0 {
		loadedVersion = compiler.CurrentLanguageVersion
	}
	size, err := compiler.NativeProgramBytes(source, loadedVersion)
	if err != nil {
		return 0
	}
	return size
}

func objectsMiscDescriptors() []Descriptor {
	return []Descriptor{
		function("renumber", Ambient, builtinRenumber, 1, 1, 1).gated(),
		function("new_waif", Ambient, builtinNewWaif, 0, 0),
		function("object_bytes", Ambient, builtinObjectBytes, 1, 1, -1).repeatable(),
	}
}
