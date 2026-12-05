package vm

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Property operations

func (vm *VM) executeGetProp() error {
	propNameIdx := vm.FetchByte()
	if propNameIdx == 0xFF {
		return vm.executeGetPropDynamic()
	}
	return vm.executeGetPropStatic(int(propNameIdx))
}

func (vm *VM) executeGetPropWide() error {
	return vm.executeGetPropStatic(int(vm.ReadShort()))
}

func (vm *VM) executeGetPropStatic(index int) error {
	propName, builtin, err := vm.staticPropertyName(index)
	if err != nil {
		return err
	}
	return vm.executeGetPropAccess(propName, builtin, propWhole)
}

func (vm *VM) executeGetPropDynamic() error {
	propName, err := vm.popDynamicName("property")
	if err != nil {
		vm.Pop()
		return err
	}
	return vm.executeGetPropAccess(propName, bytecode.IsBuiltinPropertyName(propName), propWhole)
}

// propAccess says how a GET_PROP-family instruction reaches a defined property.
type propAccess uint8

const (
	propWhole   propAccess = iota // the value is the dependency
	propKeyRead                   // obj.prop[key]: the entry is (OP_GET_PROP_KEYED)
	propKeyBase                   // base of obj.prop[key] = v (OP_GET_PROP_KEYBASE)
)

// executeGetPropKeyed is obj.prop of obj.prop[key]. It leaves the object under
// the value so OP_INDEX_KEYED can report the entry it reads.
func (vm *VM) executeGetPropKeyed() error {
	propName, builtin, err := vm.staticPropertyName(int(vm.ReadShort()))
	if err != nil {
		return err
	}
	objVal := vm.Peek(0)
	if err := vm.executeGetPropAccess(propName, builtin, propKeyRead); err != nil {
		// executeGetPropAccess popped the object. Put it back so a non-debug
		// frame, which pushes the error as the value, keeps [obj, value] for
		// OP_INDEX_KEYED instead of popping into the caller's stack.
		vm.Push(objVal)
		return err
	}
	value := vm.Pop()
	vm.Push(objVal)
	vm.Push(value)
	return nil
}

// executeGetPropKeyBase fetches the base of obj.prop[key] = v.
func (vm *VM) executeGetPropKeyBase() error {
	propName, builtin, err := vm.staticPropertyName(int(vm.ReadShort()))
	if err != nil {
		return err
	}
	return vm.executeGetPropAccess(propName, builtin, propKeyBase)
}

// executeIndexKeyed is [key] of obj.prop[key]: OP_INDEX, after telling the
// store which entry of obj.prop the result depends on.
func (vm *VM) executeIndexKeyed() error {
	propName, err := vm.staticNameFromConstant(int(vm.ReadShort()), "property")
	if err != nil {
		return err
	}
	index := vm.Pop()
	coll := vm.Pop()
	objVal := vm.Pop()
	if coll.Type() == types.TYPE_MAP && isObjLike(objVal) && types.IsValidMapKey(index) && vm.Context != nil {
		vm.Context.StoreTxn.ObserveMapKey(objVal.ID(), propName, coll, index)
	}
	vm.Push(coll)
	vm.Push(index)
	return vm.executeIndex()
}

// executeMaphaskeyKeyed runs between the arguments of maphaskey(obj.prop, key)
// and the call: it tells the store the call tests the entry at key of the map
// OP_GET_PROP_KEYED fetched, then leaves the arguments for OP_CALL_BUILTIN,
// which computes the result as for any maphaskey call. A call that may go to
// #0:bf_maphaskey hands that wrapper the whole map, and a key orderedLookupKey
// rejects makes the answer depend on other keys, so either reads the slot whole.
func (vm *VM) executeMaphaskeyKeyed() error {
	propName, err := vm.staticNameFromConstant(int(vm.ReadShort()), "property")
	if err != nil {
		return err
	}
	funcID := int(vm.ReadShort())
	key := vm.Pop()
	coll := vm.Pop()
	objVal := vm.Pop()
	if coll.Type() == types.TYPE_MAP && isObjLike(objVal) && vm.Context != nil {
		txn := vm.Context.StoreTxn
		if orderedLookupKey(key) && !vm.Builtins.MayRedirectByID(funcID, vm.builtinExecution()) {
			txn.ObserveMapKey(objVal.ID(), propName, coll, key)
		} else {
			txn.ReadMapKeyedSlotWhole(objVal.ID(), propName)
		}
	}
	vm.Push(coll)
	vm.Push(key)
	return nil
}

// orderedLookupKey reports whether maphaskey finds key exactly when MapGet
// does, whatever else the map holds. maphaskey walks the map's Toast-ordered
// tree (types.Value.GetWithCase); its comparator orders integers, objects,
// errors, strings, booleans, WAIFs and non-NaN floats totally (booleans and
// WAIFs since Toast 2.8), but NaN against any float is unordered, so for that
// key the walk's answer depends on the other keys. Anonymous-object keys are
// E_TYPE here and keep the conservative whole-slot read.
func orderedLookupKey(key types.Value) bool {
	switch key.Type() {
	case types.TYPE_INT, types.TYPE_OBJ, types.TYPE_ERR, types.TYPE_STR, types.TYPE_BOOL, types.TYPE_WAIF:
		return true
	case types.TYPE_FLOAT:
		return !math.IsNaN(key.Float())
	}
	return false
}

// executeSetPropKeyed is the writeback of obj.prop[key] = v. When the base it
// fetched was keyed and is still the task's view of the slot, it stages only
// the entry; otherwise it is OP_SET_PROP.
func (vm *VM) executeSetPropKeyed() error {
	propName, builtin, err := vm.staticPropertyName(int(vm.ReadShort()))
	if err != nil {
		return err
	}
	objVal := vm.Pop()
	key := vm.Pop()
	value := vm.Pop()
	if isObjLike(objVal) && vm.Store != nil && vm.Builtins != nil && !builtin {
		txn := vm.Context.StoreTxn
		objID := objVal.ID()
		if errCode := objectExistsForRead(txn, objID); errCode != types.E_NONE {
			return newMooErrorf(types.E_INVIND, "invalid object #%d", objID)
		}
		if view, ok := txn.KeyedWritebackView(objID, propName); ok {
			if err := vm.checkPropertyWritePerm(view); err != nil {
				return err
			}
			// OP_INDEX_SET checked value against the task's map limit (more
			// bytes than it is E_QUOTA); the store holds the map it builds at
			// commit to the same limit, stated as the first size refused.
			limit := vm.Builtins.MapValueLimitForTask(vm.Context)
			if limit > 0 {
				limit++
			}
			if errCode := txn.SetPropertyMapKey(objID, propName, key, value, limit); errCode != types.E_NONE {
				return fmt.Errorf("%s: property not set: %s", errCode, propName)
			}
			if previous, exists := view.Value.MapGet(key); exists {
				vm.releaseLocal(previous)
			}
			return nil
		}
	}
	vm.Push(value)
	vm.Push(objVal)
	return vm.executeSetPropNamed(propName, builtin)
}

// executeGetPropAccess reads propName from the object on the stack. builtin is
// bytecode.IsBuiltinPropertyName(propName), which the caller has: classified at
// compile time for a static name, at run time for a dynamic one.
func (vm *VM) executeGetPropAccess(propName string, builtin bool, access propAccess) error {
	// Pop the object
	objVal := vm.Pop()

	// Check if it's a waif (must check before ObjValue since waifs are a different type)
	if objVal.Type() == types.TYPE_WAIF {
		return vm.getWaifProp(objVal, propName)
	}

	// Check if it's an object reference
	if !isObjLike(objVal) {
		return newMooError(types.E_TYPE, "property access requires an object")
	}

	objID := objVal.ID()

	// Need a store to look up properties
	if vm.Store == nil {
		return newMooError(types.E_INVIND, "no object store available")
	}

	// The object is checked first: an invalid or recycled object is E_INVIND
	// whatever the name. A whole read of a defined property checks it in the
	// same store call that looks the property up, so the object is fetched
	// once; built-in names and keyed reads check it here.
	txn := vm.Context.StoreTxn
	var prop dbstore.PropertyView
	var errCode types.ErrorCode
	if builtin || access != propWhole {
		if errCode := objectExistsForRead(txn, objID); errCode != types.E_NONE {
			return newMooErrorf(types.E_INVIND, "invalid object #%d", objID)
		}
		// Built-in property names (.name/.owner/.location/...) name the
		// built-in property even when a loaded database defines a property
		// with that name (Toast db_find_property checks them first), so serve
		// them from the built-in path directly, skipping the inheritance walk.
		if builtin {
			if val, ok := getBuiltinProperty(txn, objID, propName); ok {
				vm.Push(val)
				return nil
			}
			return propertyNotFound(objVal, propName)
		}
		prop, _, errCode = txn.MapPropertyForKey(objID, propName, access == propKeyBase)
	} else {
		// Look up the defined property (with inheritance via breadth-first
		// search).
		if vm.Resumable {
			// Only the root VM may be handed a renewed transaction: nothing
			// above it on the Go stack holds the one it replaces.
			prop, errCode, vm.Context.StoreTxn = txn.FindLivePropertyRenewing(objID, propName)
		} else {
			prop, errCode = txn.FindLiveProperty(objID, propName)
		}
		if errCode != types.E_NONE && errCode != types.E_PROPNF {
			return newMooErrorf(types.E_INVIND, "invalid object #%d", objID)
		}
	}
	if errCode == types.E_NONE {
		// Check read permission
		if err := vm.checkPropertyReadPerm(prop); err != nil {
			return err
		}
		vm.Push(prop.Value)
		return nil
	}

	// Property not found
	return propertyNotFound(objVal, propName)
}

// propertyNotFound is E_PROPNF for a property an object lacks, raised as Toast
// PUSH_X_NOT_FOUND does: the message names the object and the property, and
// the value is {object, name}.
// The message is built from the value only when something reads it: a handler
// such as `x.(name) ! E_PROPNF => 0' never does.
func propertyNotFound(objVal types.Value, propName string) MooError {
	return MooError{
		Code:            types.E_PROPNF,
		detailFromValue: propertyNotFoundDetail,
		publicDetail:    true,
		value:           types.NewList([]types.Value{objVal, types.NewStr(propName)}),
	}
}

func propertyNotFoundDetail(value types.Value) string {
	objVal, propName := value.Get(1), value.Get(2)
	object := "*anonymous*"
	if objVal.Type() == types.TYPE_OBJ {
		object = "#" + strconv.FormatInt(int64(objVal.ID()), 10)
	}
	return "Property not found: " + object + "." + propName.Str()
}

// getWaifProp handles property read on a waif value.
// Reads a waif property, falling back to the waif's class object.
func (vm *VM) getWaifProp(waif types.Value, propName string) error {
	// Special waif properties
	switch strings.ToLower(propName) {
	case "owner":
		vm.Push(types.NewObj(waif.Owner()))
		return nil
	case "class":
		classID := waif.Class()
		// Check if class object still exists — through the txn (read-your-writes) so a
		// class this task created decentrally (still staged, not yet in live) is seen. A
		// direct store lookup would miss it and wrongly report the class recycled (#-1).
		if vm.Store != nil {
			if errCode := objectExistsForRead(vm.Context.StoreTxn, classID); errCode != types.E_NONE {
				// Class has been recycled - return #-1
				vm.Push(types.NewObj(types.ObjNothing))
				return nil
			}
		}
		vm.Push(types.NewObj(classID))
		return nil
	case "wizard", "programmer":
		vm.Push(types.NewInt(0))
		return nil
	}

	// Check waif's own properties first
	val, ok, ec := vm.Context.StoreTxn.WaifProperty(waif, dbstore.PropertyNameKey(propName))
	if ec != types.E_NONE {
		return fmt.Errorf("%s: WAIF property read", ec)
	}
	if ok {
		vm.Push(val)
		return nil
	}

	// Fall back to waif instance properties defined on the class with a colon prefix.
	if vm.Store == nil {
		return newMooErrorf(types.E_PROPNF, "property not found: %s", propName)
	}

	// Toast waif_get_prop prefixes every name, one already starting with a
	// colon included: w.(":foo") and w.:foo read the class property "::foo".
	prop, errCode := vm.Context.StoreTxn.FindLiveProperty(waif.Class(), vm.waifClassPropertyKey(propName))
	if errCode != types.E_NONE {
		return newMooErrorf(types.E_PROPNF, "property not found: %s", propName)
	}

	vm.Push(prop.Value)
	return nil
}

func (vm *VM) waifClassPropertyKey(name string) string {
	if cached := vm.lastWaifClassPropertyKey; cached != "" && cached[1:] == name {
		return cached
	}
	key := ":" + name
	// Cache one short spelling, never an object, a property value, or a
	// dependency. The VM reset clears it before reuse.
	if len(key) <= 128 {
		vm.lastWaifClassPropertyKey = key
	}
	return key
}

func (vm *VM) executeSetProp() error {
	propNameIdx := vm.FetchByte()
	if propNameIdx == 0xFF {
		return vm.executeSetPropDynamic()
	}
	return vm.executeSetPropStatic(int(propNameIdx))
}

func (vm *VM) executeSetPropWide() error {
	return vm.executeSetPropStatic(int(vm.ReadShort()))
}

func (vm *VM) executeSetPropStatic(index int) error {
	propName, builtin, err := vm.staticPropertyName(index)
	if err != nil {
		return err
	}
	return vm.executeSetPropNamed(propName, builtin)
}

func (vm *VM) executeSetPropDynamic() error {
	propName, err := vm.popDynamicName("property")
	if err != nil {
		return err
	}
	return vm.executeSetPropNamed(propName, bytecode.IsBuiltinPropertyName(propName))
}

// executeSetPropNamed assigns to propName on the object on the stack. builtin
// is bytecode.IsBuiltinPropertyName(propName), which the caller has: classified
// at compile time for a static name, at run time for a dynamic one.
func (vm *VM) executeSetPropNamed(propName string, builtin bool) error {
	// Pop the object
	objVal := vm.Pop()

	// Pop the value to assign
	value := vm.Pop()

	// Check if it's a waif (must check before ObjValue since waifs are a different type)
	if objVal.Type() == types.TYPE_WAIF {
		return vm.setWaifProp(objVal, propName, value)
	}

	// Check if it's an object reference
	if !isObjLike(objVal) {
		return newMooError(types.E_TYPE, "property assignment requires an object")
	}

	objID := objVal.ID()

	// Need a store to set properties
	if vm.Store == nil {
		return newMooError(types.E_INVIND, "no object store available")
	}

	txn := vm.Context.StoreTxn
	if builtin {
		if errCode := objectExistsForRead(txn, objID); errCode != types.E_NONE {
			return newMooErrorf(types.E_INVIND, "invalid object #%d", objID)
		}
		// Check for built-in property assignment first
		if isBuiltin, errCode := setBuiltinProperty(vm.Builtins, txn, objID, propName, value, vm.Context); isBuiltin {
			if errCode != types.E_NONE {
				return fmt.Errorf("%s: cannot set built-in property %s", errCode, propName)
			}
			return nil
		}
	}
	previous, outcome, errCode, err := txn.WriteLocalProperty(objID, propName, value, vm.checkPropertyWritePerm)
	switch outcome {
	case dbstore.LocalWriteDone:
		vm.releaseLocal(previous)
		return nil
	case dbstore.LocalWriteNoObject:
		return newMooErrorf(types.E_INVIND, "invalid object #%d", objID)
	case dbstore.LocalWriteLookupFailed:
		return fmt.Errorf("%s: invalid object #%d", errCode, objID)
	case dbstore.LocalWriteRefused:
		return err
	case dbstore.LocalWriteFailed:
		return fmt.Errorf("%s: property not set: %s", errCode, propName)
	}
	// LocalWriteNotLocal: resolve the inherited definition below.

	// Property not on this object - check if inherited
	inheritedProp, errCode := findPropertyForRead(txn, objID, propName)
	if errCode != types.E_NONE {
		return propertyNotFound(objVal, propName)
	}

	// Check write permission on the inherited property
	if err := vm.checkPropertyWritePerm(inheritedProp); err != nil {
		return err
	}

	errCode = txn.SetPropertyValue(objID, propName, value)
	if errCode != types.E_NONE {
		return fmt.Errorf("%s: property not set: %s", errCode, propName)
	}
	vm.releaseLocal(inheritedProp.Value)
	return nil
}

// setWaifProp handles property assignment on a waif value.
// Assigns a waif property and returns the copied waif value.
func (vm *VM) setWaifProp(waif types.Value, propName string, value types.Value) error {
	// These properties cannot be set on waifs
	switch strings.ToLower(propName) {
	case "owner", "class", "wizard", "programmer":
		return newMooErrorf(types.E_PERM, "cannot set .%s on a waif", propName)
	}

	// Check for self-reference (circular reference)
	txn := vm.Context.StoreTxn
	contains, ec := containsWaif(txn, value, waif)
	if ec != types.E_NONE {
		return fmt.Errorf("%s: WAIF containment read", ec)
	}

	// A WAIF holds values only for the ":" properties its class defines, so a
	// name it holds needs no class lookup. A name it lacks is looked up on the
	// class (Toast waif_put_prop, waif.cc:737-830) before the containment
	// error; the lookup is a read, so a rename or delete of the definition
	// committed meanwhile conflicts with it.
	key := dbstore.PropertyNameKey(propName)
	previous, held, ec := txn.WaifProperty(waif, key)
	if ec != types.E_NONE {
		return fmt.Errorf("%s: WAIF property read", ec)
	}
	if !contains && (held || txn.IsDirect()) {
		replaced, ec := txn.ReplaceWaifProperty(waif, key, value)
		if ec != types.E_NONE {
			return fmt.Errorf("%s: WAIF property write", ec)
		}
		if replaced {
			vm.releaseLocal(previous)
			return nil
		}
	}
	if txn.IsDirect() {
		// The live image can change between operations. Retain its recheck
		// after trying to replace a held value.
		_, held, ec = txn.WaifProperty(waif, key)
		if ec != types.E_NONE {
			return fmt.Errorf("%s: WAIF property read", ec)
		}
	}
	if !held {
		classID := waif.Class()
		if errCode := objectExistsForRead(txn, classID); errCode != types.E_NONE {
			return newMooErrorf(types.E_INVIND, "invalid waif class #%d", classID)
		}
		if _, errCode := findPropertyForRead(txn, classID, vm.waifClassPropertyKey(propName)); errCode != types.E_NONE {
			return newMooErrorf(types.E_PROPNF, "property not found: %s", propName)
		}
	}
	if contains {
		return newMooError(types.E_RECMOVE, "value contains the waif itself")
	}

	if ec := txn.SetWaifProperty(waif, key, value); ec != types.E_NONE {
		return fmt.Errorf("%s: WAIF property write", ec)
	}

	return nil
}

// checkPropertyReadPerm checks if the current programmer has read permission on a property.
// Wizards and property owners always have access.
func (vm *VM) checkPropertyReadPerm(prop dbstore.PropertyView) error {
	if vm.Context == nil {
		return nil // No context = no permission check
	}
	if vm.Context.IsWizard {
		return nil
	}
	if vm.Context.Programmer == prop.Owner {
		return nil
	}
	if !prop.Perms.Has(dbstore.PropRead) {
		return newMooError(types.E_PERM, "property not readable")
	}
	return nil
}

// checkPropertyWritePerm checks if the current programmer has write permission on a property.
// Wizards and property owners always have access.
func (vm *VM) checkPropertyWritePerm(prop dbstore.PropertyView) error {
	if vm.Context == nil {
		return nil // No context = no permission check
	}
	if vm.Context.IsWizard {
		return nil
	}
	if vm.Context.Programmer == prop.Owner {
		return nil
	}
	if !prop.Perms.Has(dbstore.PropWrite) {
		return newMooError(types.E_PERM, "property not writable")
	}
	return nil
}

func objectExistsForRead(txn *dbstore.StoreTxn, objID types.ObjID) types.ErrorCode {
	return txn.ObjectExists(objID)
}

func findPropertyForRead(txn *dbstore.StoreTxn, objID types.ObjID, name string) (dbstore.PropertyView, types.ErrorCode) {
	return txn.FindProperty(objID, name)
}

// getBuiltinProperty returns server-maintained object properties.
func getBuiltinProperty(txn *dbstore.StoreTxn, objID types.ObjID, name string) (types.Value, bool) {
	key, _ := bytecode.BuiltinPropertyKey(name)
	switch key {
	case "name":
		// Shared box built when the name was written — no strRep per read.
		nameVal, errCode := txn.ObjectNameValue(objID)
		if errCode != types.E_NONE {
			return types.None, false
		}
		return nameVal, true
	case "owner":
		var (
			ownerID types.ObjID
			errCode types.ErrorCode
		)
		ownerID, errCode = txn.ObjectOwner(objID)
		if errCode != types.E_NONE {
			return types.None, false
		}
		return types.NewObj(ownerID), true
	case "location":
		var (
			locationID types.ObjID
			errCode    types.ErrorCode
		)
		locationID, errCode = txn.Location(objID)
		if errCode != types.E_NONE {
			return types.None, false
		}
		return types.NewObj(locationID), true
	case "contents":
		var (
			contentsIDs []types.ObjID
			errCode     types.ErrorCode
		)
		contentsIDs, errCode = txn.Contents(objID)
		if errCode != types.E_NONE {
			return types.None, false
		}
		return types.NewList(objIDsToValues(contentsIDs)), true
	case "last_move":
		var (
			lastMove types.Value
			errCode  types.ErrorCode
		)
		lastMove, errCode = txn.LastMove(objID)
		if errCode != types.E_NONE {
			return types.None, false
		}
		return lastMove, true
	case "programmer":
		return boolPropertyValue(txn, objID, dbstore.FlagProgrammer)
	case "wizard":
		return boolPropertyValue(txn, objID, dbstore.FlagWizard)
	case "r":
		return boolPropertyValue(txn, objID, dbstore.FlagRead)
	case "w":
		return boolPropertyValue(txn, objID, dbstore.FlagWrite)
	case "f":
		return boolPropertyValue(txn, objID, dbstore.FlagFertile)
	case "a":
		var (
			hasFlag     bool
			isAnonymous bool
			flagErr     types.ErrorCode
			anonErr     types.ErrorCode
		)
		hasFlag, flagErr = txn.HasObjectFlag(objID, dbstore.FlagAnonymous)
		isAnonymous, anonErr = txn.ObjectIsAnonymous(objID)
		if flagErr != types.E_NONE || anonErr != types.E_NONE {
			return types.None, false
		}
		if hasFlag || isAnonymous {
			return types.NewInt(1), true
		}
		return types.NewInt(0), true
	default:
		return types.None, false
	}
}

func boolPropertyValue(txn *dbstore.StoreTxn, objID types.ObjID, flag dbstore.ObjectFlags) (types.Value, bool) {
	var (
		hasFlag bool
		errCode types.ErrorCode
	)
	hasFlag, errCode = txn.HasObjectFlag(objID, flag)
	if errCode != types.E_NONE {
		return types.None, false
	}
	if hasFlag {
		return types.NewInt(1), true
	}
	return types.NewInt(0), true
}

func objIDsToValues(ids []types.ObjID) []types.Value {
	values := make([]types.Value, len(ids))
	for i, id := range ids {
		values[i] = types.NewObj(id)
	}
	return values
}

// setBuiltinProperty sets mutable server-maintained object properties.
func setBuiltinProperty(session *builtins.Session, txn *dbstore.StoreTxn, objID types.ObjID, name string, value types.Value, ctx *task.Context) (bool, types.ErrorCode) {
	key, _ := bytecode.BuiltinPropertyKey(name)
	switch key {
	case "name":
		if value.Type() != types.TYPE_STR {
			return true, types.E_TYPE
		}
		if errCode := checkBuiltinPropertyOwner(session, txn, objID, "name", ctx, true); errCode != types.E_NONE {
			return true, errCode
		}
		return true, txn.SetObjectName(objID, value.Str())
	case "owner":
		if !isObjLike(value) {
			return true, types.E_TYPE
		}
		if ctx != nil && !ctx.IsWizard {
			return true, types.E_PERM
		}
		return true, txn.SetObjectOwner(objID, value.ID())
	case "location", "contents", "last_move":
		return true, types.E_PERM
	case "programmer", "wizard":
		if ctx != nil && !ctx.IsWizard {
			return true, types.E_PERM
		}
		isAnonymous, errCode := objectIsAnonymousForRead(txn, objID)
		if errCode != types.E_NONE {
			return true, errCode
		}
		if isAnonymous {
			return true, types.E_INVARG
		}
		flag := dbstore.FlagProgrammer
		if key == "wizard" {
			flag = dbstore.FlagWizard
		}
		return true, txn.SetObjectFlag(objID, flag, value.Truthy())
	case "r", "w", "f", "a":
		if errCode := checkBuiltinPropertyOwner(session, txn, objID, key, ctx, false); errCode != types.E_NONE {
			return true, errCode
		}
		var flag dbstore.ObjectFlags
		switch key {
		case "r":
			flag = dbstore.FlagRead
		case "w":
			flag = dbstore.FlagWrite
		case "f":
			flag = dbstore.FlagFertile
		default:
			flag = dbstore.FlagAnonymous
		}
		return true, txn.SetObjectFlag(objID, flag, value.Truthy())
	default:
		return false, types.E_NONE
	}
}

func checkBuiltinPropertyOwner(session *builtins.Session, txn *dbstore.StoreTxn, objID types.ObjID, name string, ctx *task.Context, rejectUser bool) types.ErrorCode {
	if ctx == nil || ctx.IsWizard {
		return types.E_NONE
	}
	if session.IsProtectedBuiltin(name) {
		return types.E_PERM
	}
	owner, errCode := txn.ObjectOwner(objID)
	if errCode != types.E_NONE {
		return errCode
	}
	if owner != ctx.Programmer {
		return types.E_PERM
	}
	if rejectUser {
		isUser, errCode := txn.HasObjectFlag(objID, dbstore.FlagUser)
		if errCode != types.E_NONE {
			return errCode
		}
		if isUser {
			return types.E_PERM
		}
	}
	return types.E_NONE
}

func objectIsAnonymousForRead(txn *dbstore.StoreTxn, objID types.ObjID) (bool, types.ErrorCode) {
	return txn.ObjectIsAnonymous(objID)
}
