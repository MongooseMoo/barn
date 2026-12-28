package vm

import (
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

func operandAt(frame *StackFrame, op slotop.Operand) (types.Value, bool) {
	if op.Slot == 0 {
		return op.Value, true
	}
	if op.Slot > len(frame.Locals) {
		return types.None, false
	}
	v := frame.Locals[op.Slot-1]
	return v, !v.IsUnbound()
}

// The program still executes its original instructions, including the actual
// builtin. Reject a projection whenever the builtin could be redirected.
func (vm *VM) projectedRead(pc int, name string) (bool, error) {
	f := vm.CurrentFrame()
	p := f.Program.PropertyUses[pc]
	if p == nil || vm.Store == nil || vm.Builtins == nil || vm.Context == nil || vm.Peek(0).Type() != types.TYPE_OBJ && vm.Peek(0).Type() != types.TYPE_WAIF {
		return false, nil
	}
	if p.Builtin > 0 && vm.Builtins.MayRedirectByID(p.Builtin-1, vm.builtinExecution()) {
		return false, nil
	}
	if p.Kind == slotop.Lookup {
		return vm.projectedLookup(name, p)
	}
	a, ok := operandAt(f, p.Arg)
	if !ok {
		return false, nil
	}
	b, ok := operandAt(f, p.Second)
	if !ok {
		return false, nil
	}
	switch p.Kind {
	case slotop.Member:
		if vm.promoting() {
			return false, nil
		}
		// The needle precedes the receiver on the stack. Evaluating the
		// receiver may already have changed the local it came from.
		a = vm.Peek(1)
	case slotop.AliasRead, slotop.AliasSet, slotop.Presence:
		if !orderedLookupKey(a) {
			return false, nil
		}
	case slotop.NestedRead, slotop.NestedSet:
		if !orderedLookupKey(a) || !orderedLookupKey(b) {
			return false, nil
		}
	case slotop.Delete:
		if a.Type() == types.TYPE_LIST {
			for _, k := range a.Elements() {
				if !orderedLookupKey(k) {
					return false, nil
				}
			}
		} else if !orderedLookupKey(a) {
			return false, nil
		}
	}
	if vm.Peek(0).Type() == types.TYPE_WAIF {
		return true, vm.waifProjectedRead(vm.Pop(), name, p, a, b, false)
	}
	view, ok := vm.Context.StoreTxn.ProjectProperty(vm.Peek(0).ID(), name, p, a, b)
	if !ok || !vm.projectOtherKeys(vm.Peek(0), name, p) {
		return false, nil
	}
	vm.Pop()
	if err := vm.checkPropertyReadPerm(view); err != nil {
		return true, err
	}
	vm.Push(view.Value)
	return true, nil
}

var entryPlan = &slotop.Plan{Kind: slotop.AliasRead}

// lookupReceiver names the slot whose map was last handed to an EntryLookup.
type lookupReceiver struct {
	set  bool
	id   types.ObjID
	name string
}

// projectedLookup reads the receiver of x.p:get(key, default) as the entry at
// key, when the verb the call is about to run returns that entry or the default
// and shows the map to nothing else. The lookups here are the ones the call
// makes, so they add no dependency of their own. It reports false when any part
// is unproven, and the ordinary read then depends on the whole map.
func (vm *VM) projectedLookup(name string, p *slotop.Plan) (bool, error) {
	obj := vm.Peek(0)
	// The verb runs with the map as this. From #0 a protected builtin is not
	// redirected, so there the check in projectedRead says nothing about it.
	if obj.Type() != types.TYPE_OBJ || vm.Context.ThisObj == 0 || vm.Builtins.MayRedirectByID(p.Typeof-1, vm.builtinExecution()) {
		return false, nil
	}
	key, ok := operandAt(vm.CurrentFrame(), p.Arg)
	if !ok || !orderedLookupKey(key) {
		return false, nil
	}
	txn := vm.Context.StoreTxn
	view, ok := txn.ProjectProperty(obj.ID(), name, entryPlan, key, types.None)
	if !ok {
		return false, nil
	}
	if err := vm.checkPropertyReadPerm(view); err != nil {
		vm.Pop()
		return true, err
	}
	proto := getVerbPrototypeFromStore(txn, view.Value)
	if proto == types.ObjNothing {
		return false, nil
	}
	// Resolving through the call's own site leaves the record it will use.
	site := callSiteAt(vm.CurrentFrame().Program, p.Call)
	if site == nil {
		return false, nil
	}
	verb, _, err := txn.FindCallableVerbAt(site.lookup, proto, "get")
	if err != nil {
		return false, nil
	}
	program, diagnostics := site.compile(vm.Builtins.Registry().Compiler(), verb.Code, verb.CodeKey)
	if len(diagnostics) > 0 || !program.EntryLookup {
		return false, nil
	}
	vm.lookup = lookupReceiver{true, obj.ID(), name}
	vm.Pop()
	vm.Push(view.Value)
	return true, nil
}

func (vm *VM) projectOtherKeys(obj types.Value, name string, p *slotop.Plan) bool {
	for _, operand := range p.OtherKeys {
		k, ok := operandAt(vm.CurrentFrame(), operand)
		if !ok || !orderedLookupKey(k) {
			return false
		}
		if obj.Type() == types.TYPE_WAIF {
			_, ok = vm.Context.StoreTxn.ProjectWaif(obj, name, p, k, types.None, false)
		} else {
			_, ok = vm.Context.StoreTxn.ProjectProperty(obj.ID(), name, p, k, types.None)
		}
		if !ok {
			return false
		}
	}
	return true
}

func (vm *VM) waifProjectedRead(w types.Value, name string, p *slotop.Plan, a, b types.Value, base bool) error {
	key := dbstore.PropertyNameKey(name)
	switch key {
	case "owner", "class", "wizard", "programmer":
		return vm.getWaifProp(w, name)
	}
	if vm.Store == nil || vm.Context.StoreTxn.IsDirect() {
		return vm.getWaifProp(w, name)
	}
	desc, err := vm.waifPropertyDescriptor(w, key, name, false)
	if err != nil {
		return err
	}
	if err = vm.checkPropertyReadPerm(desc); err != nil {
		return err
	}
	if v, ok := vm.Context.StoreTxn.ProjectWaif(w, key, p, a, b, base); ok && (p == nil || vm.projectOtherKeys(w, key, p)) {
		vm.Push(v)
		return nil
	}
	return vm.getWaifProp(w, name)
}

func (vm *VM) setterPlan() *slotop.Plan {
	if f := vm.CurrentFrame(); f != nil && f.Program != nil {
		if p := f.Program.PropertyUses[f.IP-1]; p != nil && p.Kind.Writes() {
			return p
		}
	}
	return nil
}

func (vm *VM) projectionLimit(value types.Value) int {
	if vm.Builtins == nil {
		return 0
	}
	switch value.Type() {
	case types.TYPE_LIST:
		return vm.Builtins.ListValueLimitForTask(vm.Context)
	case types.TYPE_MAP:
		return vm.Builtins.MapValueLimitForTask(vm.Context)
	}
	return 0
}
