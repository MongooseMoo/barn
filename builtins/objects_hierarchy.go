package builtins

import (
	"sort"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// builtinParent implements parent(object)
// Returns the first parent of an object
func builtinParent(ctx *Execution, args []types.Value) types.Result {
	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	// Check for invalid object references (E_INVARG for $nothing, etc.)
	if objVal.ID() < 0 {
		return types.Err(types.E_INVARG)
	}

	parentID, errCode := parentForRead(ctx, objVal.ID())
	if errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	return types.Ok(types.NewObj(parentID))
}

// builtinParents implements parents(object)
// Returns list of all direct parents
// Waifs have no parents (E_INVARG)
func builtinParents(ctx *Execution, args []types.Value) types.Result {
	// Waifs have no parents
	if args[0].Type() == types.TYPE_WAIF {
		return types.Err(types.E_INVARG)
	}

	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	// Check for invalid object references
	if objVal.ID() < 0 {
		return types.Err(types.E_INVARG)
	}

	parentIDs, errCode := readTxn(ctx).ParentsView(objVal.ID())
	if errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	return types.Ok(types.NewList(objIDsToValues(parentIDs)))
}

// builtinChildren implements children(object)
// Returns list of direct children
// Waifs have no children (E_INVARG)
func builtinChildren(ctx *Execution, args []types.Value) types.Result {
	// Waifs have no children
	if args[0].Type() == types.TYPE_WAIF {
		return types.Err(types.E_INVARG)
	}

	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	// Check for invalid object references
	if objVal.ID() < 0 {
		return types.Err(types.E_INVARG)
	}

	childIDs, errCode := childrenForRead(ctx, objVal.ID())
	if errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	return types.Ok(types.NewList(objIDsToValues(childIDs)))
}

func objIDsToValues(ids []types.ObjID) []types.Value {
	values := make([]types.Value, len(ids))
	for i, id := range ids {
		values[i] = types.NewObj(id)
	}
	return values
}

// authorizeParentChange applies Toast's controls2/fertility rule against the
// task's transaction view. The effective programmer must control the object
// (own it, be a wizard, or have write access), and every proposed parent must
// be owned, fertile, or wizard-authorized. An empty parent set therefore still
// requires control of the object being changed.
func authorizeParentChange(ctx *Execution, objID types.ObjID, parentIDs []types.ObjID) types.ErrorCode {
	controlsObject, errCode := objectAllowsForRead(ctx, objID, dbstore.FlagWrite)
	if errCode != types.E_NONE {
		return errCode
	}
	if !controlsObject {
		return types.E_PERM
	}
	for _, parentID := range parentIDs {
		allowsChild, errCode := objectAllowsForRead(ctx, parentID, dbstore.FlagFertile)
		if errCode != types.E_NONE {
			return errCode
		}
		if !allowsChild {
			return types.E_PERM
		}
	}
	return types.E_NONE
}

// builtinChparent implements chparent(object, new_parent)
// Changes object's parent (single inheritance)
func builtinChparent(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store

	// ToastStunt's chparent takes exactly two arguments (function_info reports
	// {"chparent", 2, 2, ...}); a third argument is E_ARGS.
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}

	objVal := args[0]
	if objVal.Type() == types.TYPE_WAIF {
		objVal = types.NewObj(waifObjectArg)
	} else if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	newParentVal := args[1]
	if !isObjectRef(newParentVal) {
		return types.Err(types.E_TYPE)
	}

	// Check for invalid object references
	if objVal.ID() < 0 {
		return types.Err(types.E_INVARG)
	}

	if !validForRead(ctx, objVal.ID()) {
		return types.Err(types.E_INVARG)
	}

	// Check for invalid new parent
	// $nothing (-1) is valid and means no parent
	if newParentVal.ID() < -1 {
		return types.Err(types.E_INVARG)
	}

	newParents := []types.ObjID{}
	if newParentVal.ID() != types.ObjNothing {
		if !validForRead(ctx, newParentVal.ID()) {
			return types.Err(types.E_INVARG)
		}
		newParents = []types.ObjID{newParentVal.ID()}
	}
	if errCode := authorizeParentChange(ctx, objVal.ID(), newParents); errCode != types.E_NONE {
		return types.Err(errCode)
	}

	// The checks above read only the task's view, so a failing call never
	// takes the commit gate (#1298). The recursion check reads the live store.
	if res, ok := beforeCoarse(ctx, "chparent"); !ok {
		return res
	}

	// Like chparents, check for recursion after validity and permission.
	if newParentVal.ID() != types.ObjNothing &&
		(objVal.ID() == newParentVal.ID() || store.HasDescendant(objVal.ID(), newParentVal.ID())) {
		return types.Err(types.E_RECMOVE)
	}

	// Check for direct property conflicts between obj and new parent
	// If obj defines a property that new_parent or its ancestors also define, that's E_INVARG
	// (This is different from inherited properties, which can be shadowed)
	if newParentVal.ID() != types.ObjNothing {
		conflict, errCode := readTxn(ctx).HasDefinedPropertyConflictWithAncestry(objVal.ID(), []types.ObjID{newParentVal.ID()})
		if errCode != types.E_NONE {
			return types.Err(errCode)
		}
		if conflict {
			return types.Err(types.E_INVARG)
		}
	}

	// Check for property conflicts: only chparent-added descendants of obj
	// cannot define properties that are also defined on new_parent or its ancestors.
	if newParentVal.ID() != types.ObjNothing {
		newParentProps, errCode := readTxn(ctx).DefinedPropertyNamesInAncestry(newParentVal.ID())
		if errCode != types.E_NONE {
			return types.Err(errCode)
		}
		conflict, errCode := readTxn(ctx).HasChparentDescendantPropertyConflict(objVal.ID(), newParentProps)
		if errCode != types.E_NONE {
			return types.Err(errCode)
		}
		if conflict {
			return types.Err(types.E_INVARG)
		}
	}

	// Note: ToastStunt does NOT invalidate anonymous descendants when the parent
	// hierarchy changes; they remain valid.

	if errCode := changeParentsLive(ctx, objVal.ID(), newParents); errCode != types.E_NONE {
		return types.Err(errCode)
	}

	return types.Ok(types.NewInt(0))
}

// changeParentsLive reparents objID in the live store and brings the task's
// transaction up to the facets that change moved: the relationships of objID
// and of its old and new parents, objID's verb-scan version (a verb walk
// through objID depends on its parents, so the store moves it), and the
// inherited property slots of objID's subtree.
func changeParentsLive(ctx *Execution, objID types.ObjID, newParents []types.ObjID) types.ErrorCode {
	tx := readTxn(ctx)
	oldParents, errCode := tx.Parents(objID)
	if errCode != types.E_NONE {
		return errCode
	}
	if errCode := ctx.Store.ChangeParents(objID, newParents); errCode != types.E_NONE {
		return errCode
	}
	markLiveStoreMutated(ctx)
	adoptIDs := append([]types.ObjID{objID}, oldParents...)
	adoptIDs = append(adoptIDs, newParents...)
	if errCode := tx.AdoptLiveRelationships(adoptIDs...); errCode != types.E_NONE {
		return errCode
	}
	if errCode := tx.AdoptLiveVerbs(objID); errCode != types.E_NONE {
		return errCode
	}
	return tx.ReseedInheritedProperties(objID, oldParents)
}

// builtinChparents implements chparents(object, parents_list)
// Changes object's parents (multiple inheritance)
func builtinChparents(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store

	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}

	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	parentsList := args[1]
	if parentsList.Type() != types.TYPE_LIST {
		return types.Err(types.E_TYPE)
	}

	// Parents are OBJ values only. Toast checks the whole list
	// (is_obj_or_list_of_objs) before any validity or recursion check, so a
	// non-object anywhere in the list is E_TYPE even after a self-parent.
	elements := parentsList.Elements()
	for _, elem := range elements {
		if elem.Type() != types.TYPE_OBJ {
			return types.Err(types.E_TYPE)
		}
	}

	// Toast (objects.cc bf_chparent_chparents) checks in whole-list phases:
	// the object and every parent valid (E_INVARG), then permission (E_PERM),
	// then recursion over the whole list (E_RECMOVE), and only then, in
	// db_change_parents, duplicates and property conflicts (E_INVARG).
	objID := objVal.ID()
	if !validForRead(ctx, objID) {
		return types.Err(types.E_INVARG)
	}

	newParents := make([]types.ObjID, len(elements))
	for i, elem := range elements {
		if !validForRead(ctx, elem.ID()) {
			return types.Err(types.E_INVARG)
		}
		newParents[i] = elem.ID()
	}

	if errCode := authorizeParentChange(ctx, objID, newParents); errCode != types.E_NONE {
		return types.Err(errCode)
	}

	// The checks above read only the task's view, so a failing call never
	// takes the commit gate (#1298). The recursion check reads the live store.
	if res, ok := beforeCoarse(ctx, "chparents"); !ok {
		return res
	}

	for _, parentID := range newParents {
		if parentID == objID || store.HasDescendant(objID, parentID) {
			return types.Err(types.E_RECMOVE)
		}
	}

	seenParents := make(map[types.ObjID]bool, len(newParents))
	for _, parentID := range newParents {
		if seenParents[parentID] {
			return types.Err(types.E_INVARG)
		}
		seenParents[parentID] = true
	}

	tx := readTxn(ctx)
	duplicateProps, errCode := tx.HasDuplicateDefinedPropertyAmong(newParents)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if duplicateProps {
		return types.Err(types.E_INVARG)
	}

	// Check for direct property conflicts between obj and new parents
	// If obj defines a property that any new parent or their ancestors also define, that's E_INVARG
	allNewParentProps := make(map[string]bool)
	for _, parentID := range newParents {
		props, errCode := tx.DefinedPropertyNamesInAncestry(parentID)
		if errCode != types.E_NONE {
			return types.Err(errCode)
		}
		for name := range props {
			allNewParentProps[name] = true
		}
	}

	conflict, errCode := tx.HasDefinedPropertyConflictWithAncestry(objVal.ID(), newParents)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if conflict {
		return types.Err(types.E_INVARG)
	}

	// Check for property conflicts: only chparent-added descendants of obj
	// cannot define properties that are also defined on new parents or their ancestors.
	conflict, errCode = tx.HasChparentDescendantPropertyConflict(objVal.ID(), allNewParentProps)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if conflict {
		return types.Err(types.E_INVARG)
	}

	// Note: ToastStunt does NOT invalidate anonymous descendants when the parent
	// hierarchy changes; they remain valid.

	if errCode := changeParentsLive(ctx, objID, newParents); errCode != types.E_NONE {
		return types.Err(errCode)
	}

	return types.Ok(types.NewInt(0))
}

// builtinAncestors implements ancestors(object [, include_self])
// Returns list of all ancestors in inheritance order
func builtinAncestors(ctx *Execution, args []types.Value) types.Result {
	objID, ok := objectArg(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}

	includeSelf := false
	if len(args) == 2 {
		includeSelf = args[1].Truthy()
	}

	ancestorIDs, errCode := readTxn(ctx).Ancestors(objID, includeSelf)
	if errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	return types.Ok(types.NewObjectList(ancestorIDs))
}

// builtinDescendants implements descendants(object [, include_self])
// Returns list of all descendants in inheritance order
func builtinDescendants(ctx *Execution, args []types.Value) types.Result {
	objID, ok := objectArg(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}

	includeSelf := false
	if len(args) == 2 {
		includeSelf = args[1].Truthy()
	}

	descendantIDs, errCode := readTxn(ctx).Descendants(objID, includeSelf)
	if errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	return types.Ok(types.NewObjectList(descendantIDs))
}

// builtinIsa implements isa(object, ancestor[, return_object])
// Returns true if object inherits from ancestor, or the matching ancestor object
// when return_object is truthy.
func builtinIsa(ctx *Execution, args []types.Value) types.Result {
	objVal := args[0]
	if objVal.Type() == types.TYPE_WAIF {
		// Toast bf_isa (objects.cc) tests a waif by its class.
		objVal = types.NewObj(objVal.Class())
	} else if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	var ancestors []types.ObjID
	switch args[1].Type() {
	case types.TYPE_OBJ, types.TYPE_ANON:
		ancestors = append(ancestors, args[1].ID())
	case types.TYPE_LIST:
		for i := 1; i <= args[1].Len(); i++ {
			parentVal := args[1].Get(i)
			if !isObjectRef(parentVal) {
				return types.Err(types.E_TYPE)
			}
			ancestors = append(ancestors, parentVal.ID())
		}
	default:
		return types.Err(types.E_TYPE)
	}

	returnObject := len(args) == 3 && args[2].Truthy()
	noMatch := func() types.Result {
		if returnObject {
			return types.Ok(types.NewObj(types.NOTHING))
		}
		return types.Ok(types.NewInt(0))
	}

	if !validForRead(ctx, objVal.ID()) {
		return noMatch()
	}

	for _, ancestorID := range ancestors {
		if !validForRead(ctx, ancestorID) {
			continue
		}

		hasAncestor := readTxn(ctx).HasAncestor(objVal.ID(), ancestorID)
		if hasAncestor {
			if returnObject {
				return types.Ok(types.NewObj(ancestorID))
			}
			return types.Ok(types.NewInt(1))
		}
	}

	return noMatch()
}

func builtinLocateByName(ctx *Execution, args []types.Value) types.Result {
	if len(args) < 1 || len(args) > 2 {
		return types.Err(types.E_ARGS)
	}
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	// Toast objects.cc locate_by_name_callback matches the needle as given:
	// no trimming, and strindex finds an empty needle in every name, so ""
	// returns every valid object.
	needleStr := args[0].Str()

	caseSensitive := false
	if len(args) == 2 {
		var ok bool
		if caseSensitive, ok = flagArg(args[1]); !ok {
			return types.Err(types.E_TYPE)
		}
	}

	if res, ok := beforeCoarse(ctx, "locate_by_name"); !ok {
		return res
	}
	matchingIDs := readTxn(ctx).CoarseObjectIDsByNameSubstring(needleStr, caseSensitive)
	matches := make([]types.Value, 0, len(matchingIDs))
	for _, id := range matchingIDs {
		matches = append(matches, types.NewObj(id))
	}
	return types.Ok(types.NewList(matches))
}

func builtinLocations(ctx *Execution, args []types.Value) types.Result {
	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}
	if !validForRead(ctx, objVal.ID()) {
		return types.Err(types.E_INVIND)
	}

	var (
		baseID      types.ObjID
		hasBase     bool
		checkParent bool
	)
	if len(args) >= 2 {
		if !isObjectRef(args[1]) {
			return types.Err(types.E_TYPE)
		}
		baseID = args[1].ID()
		hasBase = true
	}
	if len(args) == 3 {
		var ok bool
		if checkParent, ok = flagArg(args[2]); !ok {
			return types.Err(types.E_TYPE)
		}
	}

	out := make([]types.Value, 0)
	currentID := objVal.ID()
	for {
		locID, errCode := locationForRead(ctx, currentID)
		if errCode != types.E_NONE || locID == types.ObjNothing {
			break
		}

		if hasBase {
			if !checkParent && locID == baseID {
				break
			}
			if checkParent {
				hasAncestor := readTxn(ctx).HasAncestor(locID, baseID)
				if locID == baseID || hasAncestor {
					break
				}
			}
		}

		out = append(out, types.NewObj(locID))
		currentID = locID
	}

	return types.Ok(types.NewList(out))
}

func builtinOwnedObjects(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store

	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	owner := args[0]
	if !isObjectRef(owner) {
		return types.Err(types.E_TYPE)
	}
	if !validForRead(ctx, owner.ID()) {
		return types.Err(types.E_INVIND)
	}
	// Scans committed live state; flush staged decentralized creates so an object this task
	// just created is attributed to its owner. Rare introspection builtin, not a hot path.
	if res, ok := beforeCoarse(ctx, "owned_objects"); !ok {
		return res
	}
	ownedIDs := store.ObjectsOwnedBy(owner.ID())
	out := make([]types.Value, 0, len(ownedIDs))
	for _, id := range ownedIDs {
		out = append(out, types.NewObj(id))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID() < out[j].ID()
	})
	return types.Ok(types.NewList(out))
}

func builtinRecycledObjects(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store

	if len(args) != 0 {
		return types.Err(types.E_ARGS)
	}
	// This scans committed live state; flush any staged decentralized recycle/create so a
	// recycle this task just performed is reflected. Rare introspection builtin — the flush
	// (which makes the task coarse) is not on any hot path.
	if res, ok := beforeCoarse(ctx, "recycled_objects"); !ok {
		return res
	}
	out := make([]types.Value, 0)
	upper := store.NextID()
	for id := types.ObjID(0); id < upper; id++ {
		if store.DirectTxn().IsRecycled(id) {
			out = append(out, types.NewObj(id))
		}
	}
	return types.Ok(types.NewList(out))
}

func builtinNextRecycledObject(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store

	if len(args) > 1 {
		return types.Err(types.E_ARGS)
	}

	start := types.ObjID(-1)
	if len(args) == 1 {
		switch args[0].Type() {
		case types.TYPE_OBJ, types.TYPE_ANON:
			start = args[0].ID()
		case types.TYPE_INT:
			start = types.ObjID(args[0].Int())
		default:
			return types.Err(types.E_TYPE)
		}
		// Toast rejects every negative start (objects.cc:1285), so the scan
		// below never walks up from a large negative id.
		if start < 0 {
			return types.Err(types.E_INVARG)
		}
	}

	// Scans committed live state; flush any staged decentralized recycle first. Rare.
	if res, ok := beforeCoarse(ctx, "next_recycled_object"); !ok {
		return res
	}
	// The bound is live too: an earlier create/recycle in this transaction may
	// have allocated the requested slot without publishing it yet.
	if len(args) == 1 && start > store.DirectTxn().MaxObject() {
		return types.Err(types.E_INVARG)
	}
	upper := store.NextID()
	scanStart := start + 1
	if len(args) == 1 {
		scanStart = start
	}
	for id := scanStart; id < upper; id++ {
		if store.DirectTxn().IsRecycled(id) {
			return types.Ok(types.NewObj(id))
		}
	}
	return types.Ok(types.NewInt(0))
}

func builtinRecreate(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store
	session := ctx.Session
	if session == nil {
		return types.Err(types.E_INVARG)
	}

	if len(args) < 1 || len(args) > 3 {
		return types.Err(types.E_ARGS)
	}
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	obj := args[0]
	if !isObjectRef(obj) {
		return types.Err(types.E_TYPE)
	}
	parent := types.ObjNothing
	owner := ctx.Programmer
	if len(args) >= 2 {
		if !isObjectRef(args[1]) {
			return types.Err(types.E_TYPE)
		}
		parent = args[1].ID()
	}
	if len(args) == 3 {
		if !isObjectRef(args[2]) {
			return types.Err(types.E_TYPE)
		}
		owner = args[2].ID()
	}
	// The checks above use only the arguments and the task, so a failing call
	// never takes the commit gate (#1298).
	if res, ok := beforeCoarse(ctx, "recreate"); !ok {
		return res
	}
	if err := store.Recreate(obj.ID(), parent, owner); err != nil {
		return types.Err(types.E_INVARG)
	}
	markLiveStoreMutated(ctx)
	tx := readTxn(ctx)
	if errCode := tx.AdoptLiveObject(obj.ID()); errCode != types.E_NONE {
		return types.Err(errCode)
	}
	adoptIDs := []types.ObjID{obj.ID()}
	if parent != types.ObjNothing {
		adoptIDs = append(adoptIDs, parent)
	}
	if errCode := tx.AdoptLiveRelationships(adoptIDs...); errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if errCode := tx.ReseedInheritedProperties(obj.ID(), nil); errCode != types.E_NONE {
		return types.Err(errCode)
	}

	result := types.Ok(types.NewObj(obj.ID()))
	if !validForRead(ctx, obj.ID()) {
		return result
	}

	if ctx.PushInitialize != nil {
		return ctx.PushInitialize(result.Val, nil, "recreate")
	}
	initResult := session.CallVerb(obj.ID(), "initialize", []types.Value{}, ctx)
	if initResult.Flow == types.FlowException && initResult.Error != types.E_VERBNF {
		return initResult
	}
	return result
}

func builtinWaifStats(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store

	if len(args) != 0 {
		return types.Err(types.E_ARGS)
	}
	byClass := store.WaifCountByClass()
	total := 0
	for _, count := range byClass {
		total += count
	}
	result := types.NewMap([][2]types.Value{
		{types.NewStr("total"), types.NewInt(int64(total))},
		// Barn has no deferred WAIF-recycling queue: unreachable WAIFs are
		// removed by a Go cleanup, so none remain pending after removal.
		{types.NewStr("pending_recycle"), types.NewInt(0)},
	})
	for classID, count := range byClass {
		result = result.MapSet(types.NewObj(classID), types.NewInt(int64(count)))
	}
	return types.Ok(result)
}

// builtinWaifOwnerCount implements the Mongoose fork's waif_owner_count(OBJ):
// the number of WAIFs owned by that object number. Anyone may ask about
// themselves; asking about another object number needs a wizard.
func builtinWaifOwnerCount(ctx *Execution, args []types.Value) types.Result {
	owner := args[0].ID()
	if owner != ctx.Programmer && !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	return types.Ok(types.NewInt(int64(ctx.Store.WaifCountByOwner(owner))))
}

func objectsHierarchyDescriptors() []Descriptor {
	return []Descriptor{
		function("parent", Snapshot, builtinParent, 1, 1, -1),
		function("parents", Snapshot, builtinParents, 1, 1, -1),
		function("children", Snapshot, builtinChildren, 1, 1, -1),
		function("ancestors", Snapshot, builtinAncestors, 1, 2, -1, -1),
		function("descendants", Snapshot, builtinDescendants, 1, 2, -1, -1),
		function("isa", Snapshot, builtinIsa, 2, 3, -1, -1, argFlag),
		function("chparent", Ambient, builtinChparent, 2, 2, -1, 1),
		function("chparents", Ambient, builtinChparents, 2, 2, -1, 4),
		function("locate_by_name", Ambient, builtinLocateByName, 1, 2, 2, argFlag),
		function("locations", Snapshot, builtinLocations, 1, 3, 1, 1, argFlag),
		function("owned_objects", Ambient, builtinOwnedObjects, 1, 1, 1),
		{Name: "next_recycled_object", Implementation: builtinNextRecycledObject, Signature: &Signature{MinArgs: 0, MaxArgs: 1, ArgTypes: []int64{1}, Alternatives: map[int][]int64{0: {0}}}, Visibility: Public, Effect: Transactional, Determinism: Ambient, Capability: config.Core},
		function("recycled_objects", Ambient, builtinRecycledObjects, 0, 0),
		function("recreate", Ambient, builtinRecreate, 2, 3, 1, 1, 1),
		function("waif_stats", Ambient, builtinWaifStats, 0, 0),
		function("waif_owner_count", Ambient, builtinWaifOwnerCount, 1, 1, 1).withCapability(config.BarnExtensions),
	}
}
