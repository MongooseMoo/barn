package builtins

import (
	"strings"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// builtinProperties implements properties(object)
// Returns list of property names defined on object (not inherited)
func builtinProperties(ctx *Execution, args []types.Value) types.Result {
	if args[0].Type() == types.TYPE_WAIF {
		return types.Err(types.E_INVARG)
	}

	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	objID := objVal.ID()
	if errCode := objectExistsForRead(ctx, objID); errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}
	allowed, errCode := objectAllowsForRead(ctx, objID, dbstore.FlagRead)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if !allowed {
		return types.Err(types.E_PERM)
	}

	names, err := definedPropertyNamesForRead(ctx, objID)
	if err != types.E_NONE {
		return types.Err(err)
	}

	values := make([]types.Value, 0, len(names))
	for _, name := range names {
		values = append(values, types.NewStr(name))
	}

	return types.Ok(types.NewList(values))
}

// builtinPropertyInfo implements property_info(object, name)
// Returns {owner, perms} where perms is a string like "rw"
func builtinPropertyInfo(ctx *Execution, args []types.Value) types.Result {
	if args[0].Type() == types.TYPE_WAIF {
		return types.Err(types.E_INVARG)
	}

	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	nameVal := args[1]
	if nameVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	// Toast bf_prop_info (src/property.cc) reports E_INVARG for any object that
	// is not valid, including #-1 and other negative or never-created numbers.
	objID := objVal.ID()
	if errCode := objectExistsForRead(ctx, objID); errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	// Toast db_find_property (src/db_properties.cc) finds a built-in property
	// first, and bf_prop_info (src/property.cc) reports E_PROPNF for it, even
	// when a loaded database also defines a property with that name.
	if bytecode.IsBuiltinPropertyName(nameVal.Str()) {
		return types.Err(types.E_PROPNF)
	}

	// Find property (with inheritance)
	prop, err := findPropertyForRead(ctx, objID, nameVal.Str())
	if err != types.E_NONE {
		return types.Err(err)
	}

	// Check read permission (unless wizard or owner)
	hasWizard, errCode := hasObjectFlagForRead(ctx, ctx.Programmer, dbstore.FlagWizard)
	isWizard := errCode == types.E_NONE && hasWizard
	isOwner := ctx.Programmer == prop.Owner
	if !isWizard && !isOwner && !prop.Perms.Has(dbstore.PropRead) {
		return types.Err(types.E_PERM)
	}

	// Build permissions string
	perms := prop.Perms.String()

	// Return {owner, perms}
	result := []types.Value{
		types.NewObj(prop.Owner),
		types.NewStr(perms),
	}

	return types.Ok(types.NewList(result))
}

// builtinSetPropertyInfo implements set_property_info(object, name, info)
// where info is {owner, perms [, new-name]}.
func builtinSetPropertyInfo(ctx *Execution, args []types.Value) types.Result {
	// Toast set_prop_info (src/property.cc:149-188) checks the object (E_TYPE
	// unless a numbered object, E_INVARG unless valid), then the whole info list,
	// then looks the property up (E_PROPNF), then checks permission (E_PERM).
	objVal := args[0]
	if objVal.Type() != types.TYPE_OBJ {
		return types.Err(types.E_TYPE)
	}

	nameVal := args[1]
	if nameVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	objID := objVal.ID()
	if errCode := objectExistsForRead(ctx, objID); errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	owner, perms, renamed, errCode := validatePropInfo(ctx, args[2])
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}

	// A built-in property name is E_PROPNF (src/property.cc set_prop_info), even
	// when a loaded database also defines a property with that name.
	propName := nameVal.Str()
	if bytecode.IsBuiltinPropertyName(propName) {
		return types.Err(types.E_PROPNF)
	}
	prop, ok, err := localPropertyForRead(ctx, objID, propName)
	if err != types.E_NONE {
		return types.Err(err)
	}
	if !ok {
		return types.Err(types.E_PROPNF)
	}

	// Toast db_property_allows(h, progr, PF_WRITE) (src/db_properties.cc:747-752):
	// the property's w flag, its owner or a wizard. Only a wizard may change the
	// owner (src/property.cc:174-176).
	if (!prop.Perms.Has(dbstore.PropWrite) && !ctx.IsWizard && ctx.Programmer != prop.Owner) ||
		(!ctx.IsWizard && owner != prop.Owner) {
		return types.Err(types.E_PERM)
	}

	// Toast renames the property here (src/property.cc:178-183). db_rename_propdef
	// (src/db_properties.cc:251-280) renames only a property the object defines,
	// and unless the name changes only its case, not to a built-in property name
	// or one defined on the object, an ancestor or a descendant. A refused rename
	// is E_INVARG and changes nothing.
	if renamed {
		newName := args[2].Get(3).Str()
		if !prop.Defined {
			return types.Err(types.E_INVARG)
		}
		if !strings.EqualFold(newName, propName) {
			if bytecode.IsBuiltinPropertyName(newName) {
				return types.Err(types.E_INVARG)
			}
			_, exists, err := localPropertyForRead(ctx, objID, newName)
			if err != types.E_NONE {
				return types.Err(err)
			}
			if _, ancestorErr := findPropertyForRead(ctx, objID, newName); exists || ancestorErr == types.E_NONE ||
				readTxn(ctx).HasDefinedPropertyInDescendants(objID, newName) {
				return types.Err(types.E_INVARG)
			}
		}
		if errCode := readTxn(ctx).RenameProperty(objID, propName, newName); errCode != types.E_NONE {
			return types.Err(errCode)
		}
		propName = newName
	}

	errCode = readTxn(ctx).SetPropertyInfo(objID, propName, &owner, &perms)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}

	return types.Ok(types.NewInt(0))
}

// validatePropInfo mirrors Toast validate_prop_info (src/property.cc:109-146):
// a list of a numbered-object owner, a perms string and an optional new-name
// string (else E_TYPE); a valid owner and rwc perms (else E_INVARG). renamed
// reports whether the new-name element is present.
func validatePropInfo(ctx *Execution, info types.Value) (types.ObjID, dbstore.PropertyPerms, bool, types.ErrorCode) {
	n := 0
	if info.Type() == types.TYPE_LIST {
		n = info.Len()
	}
	if n != 2 && n != 3 {
		return 0, 0, false, types.E_TYPE
	}
	owner, perms := info.Get(1), info.Get(2)
	if owner.Type() != types.TYPE_OBJ || perms.Type() != types.TYPE_STR ||
		(n == 3 && info.Get(3).Type() != types.TYPE_STR) {
		return 0, 0, false, types.E_TYPE
	}
	if !validForRead(ctx, owner.ID()) {
		return 0, 0, false, types.E_INVARG
	}
	parsed, errCode := parsePerms(perms.Str())
	if errCode != types.E_NONE {
		return 0, 0, false, errCode
	}
	return owner.ID(), parsed, n == 3, types.E_NONE
}

// builtinAddProperty implements add_property(object, name, value, info)
// Adds a new property to object
func builtinAddProperty(ctx *Execution, args []types.Value) types.Result {
	nameVal := args[1]
	if nameVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	// Toast bf_add_prop (src/property.cc:206-237) validates the info list first;
	// then a new-name element or anything but a numbered object is E_TYPE, an
	// invalid object E_INVARG, and a programmer who may not write the object or
	// name another owner E_PERM. Only then does db_add_propdef refuse a name in
	// use (E_INVARG).
	owner, perms, renamed, errCode := validatePropInfo(ctx, args[3])
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	objVal := args[0]
	if renamed || objVal.Type() != types.TYPE_OBJ {
		return types.Err(types.E_TYPE)
	}

	value := args[2]

	objID := objVal.ID()
	if errCode := objectExistsForRead(ctx, objID); errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	// Anonymous objects are instances, not classes: their property structure
	// cannot be modified. ToastStunt raises E_TYPE for add_property on an
	// anonymous object.
	isAnonymous, errCode := objectIsAnonymousForRead(ctx, objID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if isAnonymous {
		return types.Err(types.E_TYPE)
	}

	// Check permissions: only wizard can set owner to someone else
	hasWizard, errCode := hasObjectFlagForRead(ctx, ctx.Programmer, dbstore.FlagWizard)
	isWizard := errCode == types.E_NONE && hasWizard
	if !isWizard && owner != ctx.Programmer {
		return types.Err(types.E_PERM)
	}
	allowed, errCode := objectAllowsForRead(ctx, objID, dbstore.FlagWrite)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if !allowed {
		return types.Err(types.E_PERM)
	}

	propName := nameVal.Str()

	// Check if property name is built-in
	if bytecode.IsBuiltinPropertyName(propName) {
		return types.Err(types.E_INVARG)
	}

	// Check if property already exists on this object
	_, exists, err := localPropertyForRead(ctx, objID, propName)
	if err != types.E_NONE {
		return types.Err(err)
	}
	if exists {
		return types.Err(types.E_INVARG)
	}

	// Check if property exists in ancestor chain
	_, ancestorErr := findPropertyForRead(ctx, objID, propName)
	if ancestorErr == types.E_NONE {
		// Property exists in ancestor
		return types.Err(types.E_INVARG)
	}

	// Check if property exists in any descendant
	if readTxn(ctx).HasDefinedPropertyInDescendants(objID, propName) {
		return types.Err(types.E_INVARG)
	}

	prop := dbstore.NewProperty(value, owner, perms, false, true)
	defineErr := readTxn(ctx).DefineProperty(objID, propName, prop)
	if defineErr != types.E_NONE {
		return types.Err(defineErr)
	}

	// Note: ToastStunt does NOT invalidate anonymous descendants when a parent's
	// property schema changes; they remain valid.

	return types.Ok(types.NewInt(0))
}

// builtinDeleteProperty implements delete_property(object, name)
// Removes property from object
func builtinDeleteProperty(ctx *Execution, args []types.Value) types.Result {
	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	nameVal := args[1]
	if nameVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	objID := objVal.ID()
	if errCode := objectExistsForRead(ctx, objID); errCode != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	propName := nameVal.Str()

	// Toast bf_delete_prop checks object write permission before the lookup.
	allowed, errCode := objectAllowsForRead(ctx, objID, dbstore.FlagWrite)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	if !allowed {
		return types.Err(types.E_PERM)
	}
	prop, ok, err := localPropertyForRead(ctx, objID, propName)
	if err != types.E_NONE {
		return types.Err(err)
	}
	if !ok || !prop.Defined {
		return types.Err(types.E_PROPNF)
	}

	deleteErr := readTxn(ctx).DeleteDefinedProperty(objID, propName)
	if deleteErr != types.E_NONE {
		return types.Err(deleteErr)
	}

	// Note: ToastStunt does NOT invalidate anonymous descendants when a parent's
	// property schema changes; they remain valid.

	return types.Ok(types.NewInt(0))
}

// builtinClearProperty implements clear_property(object, name)
// Clears property to inherit from parent
func builtinClearProperty(ctx *Execution, args []types.Value) types.Result {
	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_TYPE)
	}

	nameVal := args[1]
	if nameVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	objID := objVal.ID()
	// Toast bf_clear_prop raises E_INVARG for every invalid object, never
	// E_INVIND: #-1 and never-created numbers as well as recycled ones.
	if objectExistsForRead(ctx, objID) != types.E_NONE {
		return types.Err(types.E_INVARG)
	}

	propName := nameVal.Str()

	// Check if it's a built-in property - return E_PERM
	if bytecode.IsBuiltinPropertyName(propName) {
		return types.Err(types.E_PERM)
	}

	// Find property in chain; Toast bf_clear_prop reports a missing property
	// before any permission check.
	foundProp, err := findPropertyForRead(ctx, objID, propName)
	if err != types.E_NONE {
		return types.Err(err)
	}

	// Check write permission (unless wizard or owner)
	hasWizard, errCode := hasObjectFlagForRead(ctx, ctx.Programmer, dbstore.FlagWizard)
	isWizard := errCode == types.E_NONE && hasWizard
	isOwner := ctx.Programmer == foundProp.Owner
	if !isWizard && !isOwner && !foundProp.Perms.Has(dbstore.PropWrite) {
		return types.Err(types.E_PERM)
	}

	// Check if property is defined on this object - E_INVARG if so
	prop, defined, defErr := localPropertyForRead(ctx, objID, propName)
	if defErr != types.E_NONE {
		return types.Err(defErr)
	}
	if defined && prop.Defined {
		return types.Err(types.E_INVARG)
	}

	clearErr := readTxn(ctx).ClearPropertyOverride(objID, propName)
	if clearErr != types.E_NONE {
		return types.Err(clearErr)
	}

	return types.Ok(types.NewInt(0))
}

// builtinIsClearProperty implements is_clear_property(object, name)
// Tests if property is cleared (inheriting)
// Returns 1 if property is clear or only inherited, 0 if has local value
func builtinIsClearProperty(ctx *Execution, args []types.Value) types.Result {
	if args[0].Type() == types.TYPE_WAIF {
		return types.Err(types.E_INVARG)
	}

	objVal := args[0]
	if !isObjectRef(objVal) {
		return types.Err(types.E_INVARG)
	}

	nameVal := args[1]
	if nameVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	objID := objVal.ID()
	propName := nameVal.Str()
	txn := readTxn(ctx)
	if bytecode.IsBuiltinPropertyName(propName) {
		if err := txn.ObjectExists(objID); err != types.E_NONE {
			return types.Err(types.E_INVARG)
		}
		return types.Ok(types.NewInt(0))
	}

	definingProp, err := txn.FindLiveProperty(objID, propName)
	if err == types.E_INVIND {
		return types.Err(types.E_INVARG)
	}
	if err != types.E_NONE {
		return types.Err(err)
	}

	isClear, clearErr := txn.PropertyClearState(objID, propName)
	if clearErr != types.E_NONE {
		return types.Err(clearErr)
	}

	// NOW check read permission (unless wizard or owner)
	hasWizard, errCode := txn.HasObjectFlag(ctx.Programmer, dbstore.FlagWizard)
	isWizard := errCode == types.E_NONE && hasWizard
	isOwner := ctx.Programmer == definingProp.Owner
	hasReadPerm := definingProp.Perms.Has(dbstore.PropRead)
	if !isWizard && !isOwner && !hasReadPerm {
		return types.Err(types.E_PERM)
	}

	// Return clear state
	if isClear {
		return types.Ok(types.NewInt(1))
	}
	return types.Ok(types.NewInt(0))
}

// Helper functions

// parsePerms converts a permission string like "rw" to PropertyPerms flags
// Returns error code if invalid characters found
func parsePerms(s string) (dbstore.PropertyPerms, types.ErrorCode) {
	var perms dbstore.PropertyPerms
	for _, c := range s {
		switch c {
		case 'r', 'R':
			perms |= dbstore.PropRead
		case 'w', 'W':
			perms |= dbstore.PropWrite
		case 'c', 'C':
			perms |= dbstore.PropChown
		default:
			return 0, types.E_INVARG
		}
	}
	return perms, types.E_NONE
}

func propertiesDescriptors() []Descriptor {
	return []Descriptor{
		function("properties", Ambient, builtinProperties, 1, 1, -1),
		function("property_info", Ambient, builtinPropertyInfo, 2, 2, -1, 2),
		function("set_property_info", Ambient, builtinSetPropertyInfo, 3, 3, -1, 2, 4),
		function("add_property", Ambient, builtinAddProperty, 4, 4, -1, 2, -1, 4),
		function("delete_property", Ambient, builtinDeleteProperty, 2, 2, -1, 2),
		function("clear_property", Ambient, builtinClearProperty, 2, 2, -1, 2),
		function("is_clear_property", Ambient, builtinIsClearProperty, 2, 2, -1, 2),
	}
}
