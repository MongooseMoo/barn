package vm

import (
	"fmt"
	"log/slog"
	"math"
	"strings"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Property operations

func terminalGetter(p *bytecode.Program) bool {
	c := p.Code
	return len(c) >= 5 && c[0] == byte(bytecode.OP_GET_VAR) && int(c[1])+1 == p.BuiltinSlots.This &&
		c[2] == byte(bytecode.OP_GET_PROP) && c[3] != 255 && int(c[3]) < len(p.Constants) &&
		p.Constants[c[3]].Type() == types.TYPE_STR && c[4] == byte(bytecode.OP_RETURN)
}

// Both ordinary and WAIF reads test the verb owner's permissions.
// A whole-value read can renew the transaction, just like readPropertySite.
func (vm *VM) readGetter(p *bytecode.Program, receiver types.Value, owner types.ObjID) error {
	idx := int(p.Code[3])
	name := p.Constants[idx].Str()
	saved := vm.Context.Programmer
	vm.Context.Programmer = owner
	var err error
	if receiver.Type() == types.TYPE_WAIF {
		err = vm.readWaifField(p, idx, receiver, name)
	} else {
		vm.Push(receiver)
		err = vm.executeGetPropAccessKey(name, p.BuiltinPropertyConstantKey(idx), propWhole)
	}
	vm.Context.Programmer = saved
	return err
}

func (vm *VM) readWaifField(p *bytecode.Program, index int, object types.Value, propName string) error {
	if classKey := p.WaifPropertyKeys[index]; classKey != "" && len(classKey) <= 128 {
		vm.lastWaifClassPropertyKey = classKey
		return vm.getWaifPropKey(object, propName, classKey[1:])
	}
	return vm.getWaifProp(object, propName)
}

func (vm *VM) executeGetProp() error {
	return vm.readPropertySite(nil, false)
}

func (vm *VM) executeGetPropWide() error {
	return vm.readPropertySite(nil, true)
}

// stagedRead performs one whole-slot read after a write, when the ordinary
// read site was invalidated. Only lists can skip the keyed map machinery.
func (vm *VM) stagedRead(f *StackFrame, pc int, op bytecode.OpCode) int {
	if vm.SP == 0 || vm.Peek(0).Type() != types.TYPE_OBJ || vm.Store == nil || vm.Context == nil ||
		!vm.Context.StoreTxn.CanReusePropertyRead() {
		return 0
	}
	p := f.Program
	index, end := int(p.Code[pc+1]), pc+2
	if op != bytecode.OP_GET_PROP {
		index = index<<8 | int(p.Code[pc+2])
		end++
	} else if index == 255 {
		return 0
	}
	if index >= len(p.Constants) || p.Constants[index].Type() != types.TYPE_STR || p.IsBuiltinPropertyConstant(index) || !vm.fastTick() {
		return 0
	}
	v, ok := vm.Context.StoreTxn.CachedProperty(vm.Peek(0).ID(), p.Constants[index].Str(), vm.Context.Programmer)
	if !ok || (op == bytecode.OP_GET_PROP_KEYED || p.PropertyUses[pc] != nil) && v.Type() != types.TYPE_LIST {
		vm.Ticks--
		return 0
	}
	if op == bytecode.OP_GET_PROP_KEYED {
		vm.Push(v)
	} else {
		vm.Stack[vm.SP-1] = v
	}
	return end
}

func (vm *VM) readPropertySite(site *propertyReadSite, wide bool) error {
	frame := vm.CurrentFrame()
	pc := frame.IP - 1
	var index int
	if wide {
		index = int(vm.ReadShort())
	} else {
		index = int(vm.FetchByte())
		if index == 0xff {
			return vm.executeGetPropDynamic()
		}
	}
	propName, err := vm.staticNameFromConstant(index, "property")
	if err != nil {
		return err
	}
	key := frame.Program.BuiltinPropertyConstantKey(index)
	object := vm.Peek(0)
	if frame.Program.PropertyUses != nil && key == "" {
		if handled, err := vm.projectedRead(pc, propName); handled {
			return err
		}
	}
	if object.Type() == types.TYPE_WAIF {
		// WAIF overrides are part of the same transaction image. A setter,
		// callback or transaction change ends the interval as for objects.
		key = "" // WAIF fields are never protected built-in object slots.
		vm.Pop()
		err = vm.readWaifField(frame.Program, index, object, propName)
	} else {
		err = vm.executeGetPropAccessKey(propName, key, propWhole)
	}
	if err != nil {
		return err
	}
	if site != nil && (object.Type() == types.TYPE_OBJ || object.Type() == types.TYPE_WAIF) && vm.Context.StoreTxn.CanReusePropertyRead() {
		*site = propertyReadSite{frame.Program, vm.Context.StoreTxn, pc, object, vm.Peek(0), key}
	}
	return nil
}

func (vm *VM) executeGetPropDynamic() error {
	frame := vm.CurrentFrame()
	pc := frame.IP - 1
	propName, err := vm.popDynamicPropertyName()
	if err != nil {
		vm.Pop()
		return err
	}
	builtin := bytecode.IsBuiltinPropertyName(propName)
	if !builtin && frame.Program.PropertyUses != nil {
		if handled, err := vm.projectedRead(pc, propName); handled {
			return err
		}
	}
	return vm.executeGetPropAccess(propName, builtin, propWhole)
}

// Toast chooses the expected type from the rejected operand's type, even
// when the rejected value is the receiver and the property name is valid.
func propertyTypeMismatch(got types.TypeCode) MooError {
	if got == types.TYPE_STR {
		return typeMismatchError(got, types.TYPE_OBJ)
	}
	return typeMismatchError(got, types.TYPE_STR)
}

// propAccess says how a GET_PROP-family instruction reaches a defined property.
type propAccess uint8

const (
	propWhole   propAccess = iota // the value is the dependency
	propKeyRead                   // obj.prop[key]: the entry is (OP_GET_PROP_KEYED)
	propKeyBase                   // base of obj.prop[key] = v (OP_GET_PROP_KEYBASE)
)

// readKeyedConstantSite executes GET_PROP_KEYED, PUSH constant, INDEX_KEYED.
// The caller checked both tick boundaries. A failure must leave the stack
// and IP exactly at the end of the failing instruction for non-debug verbs.
func (vm *VM) readKeyedConstantSite(frame *StackFrame, pc int, site *propertyReadSite) error {
	site.program = nil
	object := vm.Peek(0)
	frame.IP = pc + 1
	vm.Ticks++
	vm.syncContextTicks()
	if err := vm.executeGetPropKeyed(); err != nil {
		return err
	}
	if vm.Peek(0).Type() != types.TYPE_MAP {
		// A WAIF index can push a user verb. Leave the key and index
		// instructions for normal dispatch on every non-map path.
		return nil
	}
	program := frame.Program
	vm.Push(program.Constants[program.Code[pc+4]])
	frame.IP = pc + 6
	vm.Ticks++
	vm.syncContextTicks()
	if err := vm.executeIndexKeyed(); err != nil {
		return err
	}
	if object.Type() == types.TYPE_OBJ && vm.Context.StoreTxn.CanReusePropertyRead() {
		index := int(program.Code[pc+1])<<8 | int(program.Code[pc+2])
		if !program.IsBuiltinPropertyConstant(index) {
			*site = propertyReadSite{program, vm.Context.StoreTxn, pc, object, vm.Peek(0), ""}
		}
	}
	return nil
}

// executeGetPropKeyed is obj.prop of obj.prop[key]. It leaves the object under
// the value so OP_INDEX_KEYED can report the entry it reads.
func (vm *VM) executeGetPropKeyed() error {
	frame := vm.CurrentFrame()
	pc := frame.IP - 1
	index := int(vm.ReadShort())
	propName, err := vm.staticNameFromConstant(index, "property")
	if err != nil {
		return err
	}
	objVal := vm.Peek(0)
	key := frame.Program.BuiltinPropertyConstantKey(index)
	access := propKeyRead
	handled := false
	if key == "" && frame.Program.PropertyUses[pc] != nil {
		access = propWhole
		handled, err = vm.projectedRead(pc, propName)
	}
	if !handled {
		err = vm.executeGetPropAccessKey(propName, key, access)
	}
	if err != nil {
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
	index := int(vm.ReadShort())
	propName, err := vm.staticNameFromConstant(index, "property")
	if err != nil {
		return err
	}
	return vm.executeGetPropAccessKey(propName, vm.CurrentFrame().Program.BuiltinPropertyConstantKey(index), propKeyBase)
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
	f := vm.CurrentFrame()
	if f.Program.PropertyUses[f.IP-3] == nil && coll.Type() == types.TYPE_MAP && isObjLike(objVal) && types.IsValidMapKey(index) && vm.Context != nil {
		vm.Context.StoreTxn.ObserveMapKey(objVal.ID(), propName, coll, index)
	} else if f.Program.PropertyUses[f.IP-3] == nil && objVal.Type() == types.TYPE_WAIF && coll.Type() == types.TYPE_MAP && orderedLookupKey(index) && vm.Context != nil {
		vm.Context.StoreTxn.ObserveWaifKey(objVal, dbstore.PropertyNameKey(propName), coll, index, false)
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
			txn.ObserveMapPresence(objVal.ID(), propName, coll, key)
		} else {
			txn.ReadMapKeyedSlotWhole(objVal.ID(), propName)
		}
	} else if objVal.Type() == types.TYPE_WAIF && coll.Type() == types.TYPE_MAP && vm.Context != nil && orderedLookupKey(key) && !vm.Builtins.MayRedirectByID(funcID, vm.builtinExecution()) {
		vm.Context.StoreTxn.ObserveWaifKey(objVal, dbstore.PropertyNameKey(propName), coll, key, true)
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
	if objVal.Type() == types.TYPE_WAIF {
		return vm.writeWaifProp(objVal, propName, value, key)
	}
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
				return newMooErrorf(errCode, "property not set: %s", propName)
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
	var key string
	if builtin {
		key, _ = bytecode.BuiltinPropertyKey(propName)
	}
	return vm.executeGetPropAccessKey(propName, key, access)
}

func (vm *VM) executeGetPropAccessKey(propName, key string, access propAccess) error {
	builtin := key != ""
	// Pop the object
	objVal := vm.Pop()

	// Check if it's a waif (must check before ObjValue since waifs are a different type)
	if objVal.Type() == types.TYPE_WAIF {
		if access != propWhole {
			return vm.waifProjectedRead(objVal, propName, nil, types.None, types.None, access == propKeyBase)
		}
		return vm.getWaifProp(objVal, propName)
	}

	// Check if it's an object reference
	if !isObjLike(objVal) {
		return propertyTypeMismatch(objVal.Type())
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
	// A successful name read already validates existence and marks the
	// scalar in a snapshot. Keep the standard path for absent objects
	// and any read that may need a protection check.
	if key == "name" && txn != nil && !txn.IsDirect() &&
		(!vm.Builtins.IsProtectedBuiltinForTask(vm.Context, key) || vm.Context.IsWizard()) {
		if name, ec := txn.ObjectNameValue(objID); ec == types.E_NONE {
			vm.Push(name)
			return nil
		}
	}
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
			if vm.Builtins.IsProtectedBuiltinForTask(vm.Context, key) && !vm.Context.IsWizard() {
				return newMooError(types.E_PERM, "property not readable")
			}
			if val, ok := getBuiltinProperty(txn, objID, key); ok {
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

// A site lives only across fast, nonmutating instructions and static reads
// in a single frame. Checkpoints, setters, keyed reads, generic calls and permission
// changes all invalidate the sites before execution. The store sees the
// initial read, including any hot renewal. A repeat adds no new dependency.
type propertyReadSite struct {
	program       *bytecode.Program
	txn           *dbstore.StoreTxn
	pc            int
	object, value types.Value
	key           string
}

func (site *propertyReadSite) hit(vm *VM, frame *StackFrame, pc int) bool {
	if site.program != frame.Program || site.pc != pc || vm.Context.StoreTxn != site.txn ||
		vm.SP == 0 || vm.Peek(0) != site.object {
		return false
	}
	if site.key != "" && vm.Builtins.IsProtectedBuiltinForTask(vm.Context, site.key) && !vm.Context.IsWizard() {
		return false
	}
	if !vm.fastTick() {
		return false
	}
	vm.Stack[vm.SP-1] = site.value
	return true
}

// propertyNotFound is E_PROPNF for a property an object lacks, raised as Toast
// PUSH_X_NOT_FOUND does: the message names the object and the property, and
// the value is {object, name}.
// The value and message are built only when something reads them: a handler
// such as `x.(name) ! E_PROPNF => 0' never does.
func propertyNotFound(objVal types.Value, propName string) MooError {
	return MooError{Code: types.E_PROPNF, notFound: true, notFoundObj: objVal, notFoundName: propName, publicDetail: true}
}

func propertyNotFoundDetail(objVal types.Value, propName string) string {
	return "Property not found: " + builtins.PublicLiteral(objVal) + "." + propName
}

// getWaifProp handles property read on a waif value.
// Reads a waif property, falling back to the waif's class object.
func (vm *VM) getWaifProp(waif types.Value, propName string) error {
	return vm.getWaifPropKey(waif, propName, dbstore.PropertyNameKey(propName))
}

func (vm *VM) getWaifPropKey(waif types.Value, propName, key string) error {
	// Special waif properties
	switch key {
	case "owner", "class", "wizard", "programmer":
		classID := waif.Class()
		if vm.Store != nil {
			var ec types.ErrorCode
			classID, ec = vm.Context.StoreTxn.SyncWaifProperties(waif)
			if ec != types.E_NONE {
				return newMooError(ec, "WAIF class read")
			}
		}
		switch key {
		case "owner":
			vm.Push(types.NewObj(waif.Owner()))
		case "class":
			vm.Push(types.NewObj(classID))
		default:
			vm.Push(types.NewInt(0))
		}
		return nil
	}
	if vm.Store == nil {
		return propertyNotFound(waif, propName)
	}
	prop, err := vm.waifPropertyDescriptor(waif, key, propName, true)
	if err != nil {
		return err
	}
	if err := vm.checkPropertyReadPerm(prop); err != nil {
		return err
	}
	// Direct reads keep the live instance lookup after the permission check.
	// A task already obtained its value from the reconciled private image.
	if txn := vm.Context.StoreTxn; txn.IsDirect() {
		val, held, ec := txn.WaifProperty(waif, key)
		if ec != types.E_NONE {
			return newMooError(ec, "WAIF property read")
		}
		if held {
			prop.Value = val
		}
	}
	vm.Push(prop.Value)
	return nil
}

// waifPropertyDescriptor supplies the current class default and its access
// metadata. An instance override supplies a value only. When the class slot
// is chown, the effective property owner is the owner of the WAIF instance.
func (vm *VM) waifPropertyDescriptor(waif types.Value, key, propName string, readOverride bool) (dbstore.PropertyView, error) {
	// Toast prefixes every name, including one already starting with a colon.
	classID, prop, syncErr, ec := vm.Context.StoreTxn.FindWaifClassProperty(waif, vm.waifClassPropertyKey(key), readOverride)
	if syncErr != types.E_NONE {
		return dbstore.PropertyView{}, newMooError(syncErr, "WAIF class read")
	}
	if classID == types.ObjNothing {
		return dbstore.PropertyView{}, newMooError(types.E_INVIND, "invalid waif class")
	}
	switch ec {
	case types.E_NONE:
		if prop.Perms.Has(dbstore.PropChown) {
			prop.Owner = waif.Owner()
		}
		return prop, nil
	case types.E_PROPNF:
		return dbstore.PropertyView{}, propertyNotFound(waif, propName)
	default:
		return dbstore.PropertyView{}, newMooErrorf(types.E_INVIND, "invalid waif class #%d", classID)
	}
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
	propName, err := vm.popDynamicPropertyName()
	if err != nil {
		vm.Pop() // receiver
		vm.Pop() // assignment value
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
		return propertyTypeMismatch(objVal.Type())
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
		wizardBit := strings.EqualFold(propName, "wizard")
		wasWizard := false
		if wizardBit {
			wasWizard, _ = txn.HasObjectFlag(objID, dbstore.FlagWizard)
		}
		// Check for built-in property assignment first
		if isBuiltin, errCode := setBuiltinProperty(vm.Builtins, txn, objID, propName, value, vm.Context); isBuiltin {
			if errCode != types.E_NONE {
				return newMooErrorf(errCode, "cannot set built-in property %s", propName)
			}
			if wizardBit && value.Truthy() != wasWizard {
				vm.logWizardBit(objID, !wasWizard)
			}
			return nil
		}
	}
	if !builtin {
		if p := vm.setterPlan(); p != nil {
			limit := vm.projectionLimit(value)
			if previous, ok, err := txn.WriteProjected(objID, propName, p, value, limit, vm.checkPropertyWritePerm); ok {
				if err == nil {
					vm.releaseLocal(previous)
				}
				return err
			}
		}
		if objVal.Type() == types.TYPE_OBJ && txn.CanReusePropertyRead() && txn.WriteCachedProperty(objID, propName, vm.Context.Programmer, value) {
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
		return newMooErrorf(errCode, "invalid object #%d", objID)
	case dbstore.LocalWriteRefused:
		return err
	case dbstore.LocalWriteFailed:
		return newMooErrorf(errCode, "property not set: %s", propName)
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
		return newMooErrorf(errCode, "property not set: %s", propName)
	}
	vm.releaseLocal(inheritedProp.Value)
	return nil
}

// setWaifProp handles property assignment on a waif value.
func (vm *VM) setWaifProp(waif types.Value, propName string, value types.Value) error {
	return vm.writeWaifProp(waif, propName, value, types.None)
}

func (vm *VM) writeWaifProp(waif types.Value, propName string, value, index types.Value) error {
	key := dbstore.PropertyNameKey(propName)
	txn := vm.Context.StoreTxn
	// These properties cannot be set on waifs
	switch key {
	case "owner", "class", "wizard", "programmer":
		if _, ec := txn.SyncWaifProperties(waif); ec != types.E_NONE {
			return newMooError(ec, "WAIF class read")
		}
		return newMooErrorf(types.E_PERM, "cannot set .%s on a waif", propName)
	}
	prop, err := vm.waifPropertyDescriptor(waif, key, propName, false)
	if err != nil {
		return err
	}
	if err := vm.checkPropertyWritePerm(prop); err != nil {
		return err
	}

	// Check for self-reference (circular reference)
	contains, ec := containsWaif(txn, value, waif)
	if ec != types.E_NONE {
		return newMooError(ec, "WAIF containment read")
	}
	if contains {
		return newMooError(types.E_RECMOVE, "value contains the waif itself")
	}
	if p := vm.setterPlan(); p != nil || !index.IsUnbound() {
		if previous, ok := txn.WriteProjectedWaif(waif, key, p, index, value, vm.projectionLimit(value)); ok {
			vm.releaseLocal(previous)
			return nil
		}
	}
	previous, held, ec := txn.SwapWaifProperty(waif, key, value)
	if ec != types.E_NONE {
		return newMooError(ec, "WAIF property write")
	}
	if held {
		vm.releaseLocal(previous)
	}

	return nil
}

// checkPropertyReadPerm checks if the current programmer has read permission on a property.
// Wizards and property owners always have access. The wizard flag is read
// last, only when ownership and the property's bits do not already decide.
func (vm *VM) checkPropertyReadPerm(prop dbstore.PropertyView) error {
	if dbstore.PropertyAllows(prop.Owner, prop.Perms, vm.Context.Programmer, dbstore.PropRead) {
		return nil
	}
	return vm.propertyReadWizard()
}

// propertyReadWizard and propertyWriteWizard are the slow halves of the
// property permission checks, kept out of line so the ownership and
// permission-bit checks stay inlinable.
//
//go:noinline
func (vm *VM) propertyReadWizard() error {
	if vm.Context.IsWizard() {
		return nil
	}
	return newMooError(types.E_PERM, "property not readable")
}

//go:noinline
func (vm *VM) propertyWriteWizard() error {
	if vm.Context.IsWizard() {
		return nil
	}
	return newMooError(types.E_PERM, "property not writable")
}

// checkPropertyWritePerm checks if the current programmer has write permission on a property.
// Wizards and property owners always have access. The wizard flag is read
// last, only when ownership and the property's bits do not already decide.
func (vm *VM) checkPropertyWritePerm(prop dbstore.PropertyView) error {
	if dbstore.PropertyAllows(prop.Owner, prop.Perms, vm.Context.Programmer, dbstore.PropWrite) {
		return nil
	}
	return vm.propertyWriteWizard()
}

func objectExistsForRead(txn *dbstore.StoreTxn, objID types.ObjID) types.ErrorCode {
	return txn.ObjectExists(objID)
}

func findPropertyForRead(txn *dbstore.StoreTxn, objID types.ObjID, name string) (dbstore.PropertyView, types.ErrorCode) {
	return txn.FindProperty(objID, name)
}

// getBuiltinProperty returns server-maintained object properties by canonical key.
func getBuiltinProperty(txn *dbstore.StoreTxn, objID types.ObjID, key string) (types.Value, bool) {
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
		contents, errCode := txn.ContentsValue(objID)
		return contents, errCode == types.E_NONE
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
		return boolPropertyValue(txn, objID, dbstore.FlagAnonymous)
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

// logWizardBit logs who changed an object's wizard bit and where, as Toast does
// (execute.cc run, OP_PUT_PROP).
func (vm *VM) logWizardBit(objID types.ObjID, set bool) {
	what, event := "WIZARDED", "Wizard bit set."
	if !set {
		what, event = "DEWIZARDED", "Wizard bit unset."
	}
	traceback := task.FormatTraceback(vm.snapshotActivationFrames(vm.CurrentLine()), event)
	result := builtins.LogOnCommit(vm.builtinExecution(), "wizard bit", slog.LevelWarn,
		fmt.Sprintf("%s: #%d by programmer #%d", what, objID, vm.Context.Programmer),
		slog.String("traceback", strings.Join(traceback, "\n")))
	if result.Flow == types.FlowAbortAttempt {
		vm.abortAttempt()
	}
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
		if value.Type() != types.TYPE_OBJ {
			return true, types.E_TYPE
		}
		if ctx != nil && !ctx.IsWizard() {
			return true, types.E_PERM
		}
		return true, txn.SetObjectOwner(objID, value.ID())
	case "location", "contents", "last_move":
		return true, types.E_PERM
	case "programmer", "wizard":
		if ctx != nil && !ctx.IsWizard() {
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
	if ctx == nil || ctx.IsWizard() {
		return types.E_NONE
	}
	if session.IsProtectedBuiltinForTask(ctx, name) {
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
