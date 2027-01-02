package vm

import (
	"slices"
	"strings"
	"sync/atomic"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/compiler"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

type verbCallMode uint8

const (
	callbackCall verbCallMode = iota // direct receiver, always push a frame
	steppedCall                      // opcode dispatch must stop at the callee's first instruction
	runningCall                      // executeLoop can complete a pure return in place
)

// executeCallVerb handles the original OP_CALL_VERB encoding. A 0xFF name
// operand remains the legacy dynamic form so persisted suspended tasks resume
// correctly; newly compiled programs use OP_CALL_VERB_DYNAMIC.
//
// Bytecode format: OP_CALL_VERB <verb_name_idx:byte> <argc:byte>
// verb_name_idx = 0xFF means dynamic (verb name string is on top of stack, above args).
//
// Stack layout (top to bottom):
//
//	[verb_name_str] (only if dynamic, i.e. verb_name_idx == 0xFF)
//	arg_N
//	...
//	arg_1
//	obj
//
// Only the running interpreter may finish a call without pushing a frame.
func (vm *VM) executeCallVerb(op bytecode.OpCode, mode verbCallMode) error {
	switch op {
	case bytecode.OP_CALL_VERB_WIDE:
		return vm.executeCallVerbStatic(int(vm.ReadShort()), mode)
	case bytecode.OP_CALL_VERB_DYNAMIC:
		return vm.executeCallVerbDynamic(mode)
	}
	verbNameIdx := vm.FetchByte()
	if verbNameIdx == 0xFF {
		return vm.executeCallVerbDynamic(mode)
	}
	return vm.executeCallVerbStatic(int(verbNameIdx), mode)
}

// executeCallVerbStatic reads the argc operand before it can fail: a frame
// without the 'd' flag pushes the error and continues at the current ip, which
// must be the next instruction, not this one's operand.
func (vm *VM) executeCallVerbStatic(nameIdx int, mode verbCallMode) error {
	argc := int(vm.FetchByte())
	if _, err := vm.staticNameFromConstant(nameIdx, "verb"); err != nil {
		return err
	}
	program := vm.CurrentFrame().Program
	return vm.executeCallVerbNamed(program.Constants[nameIdx], argc, callSiteAt(program, vm.CurrentFrame().IP-1), mode)
}

func (vm *VM) executeCallVerbDynamic(mode verbCallMode) error {
	argc := int(vm.FetchByte())
	name := vm.Pop()
	if name.Type() != types.TYPE_STR {
		if argc == 0xFF {
			argc = 1
		}
		for range argc + 1 {
			vm.Pop()
		}
		return newMooError(types.E_TYPE, "dynamic verb name must be a string")
	}
	frame := vm.CurrentFrame()
	return vm.executeCallVerbNamed(name, argc, callSiteAt(frame.Program, frame.IP-1), mode)
}

// executeCallVerbNamed takes the verb name as the string value the program
// already holds, which becomes the callee's `verb` without a copy. site is the
// instruction's call site, or nil. The runtime name is part of the lookup key.
func (vm *VM) executeCallVerbNamed(name types.Value, argc int, site *verbCallSite, mode verbCallMode) error {
	// Pop arguments
	var args []types.Value
	argsList := types.None
	borrowedArgs := argc >= 1 && argc <= 4
	if argc == 0xFF {
		// Splice mode: args list is on top of stack
		listVal := vm.Pop()
		if listVal.Type() != types.TYPE_LIST {
			vm.Pop()
			return newMooError(types.E_TYPE, "expected list for spliced verb args")
		}
		args, argsList = splicedArgs(listVal), listVal
	} else if borrowedArgs {
		args = vm.borrowCallArgs(argc)
	} else if argc > 0 {
		args = vm.PopN(argc)
	}

	// Pop the object
	objVal := vm.Pop()
	if argc != 0xFF && argc >= 2 {
		if err := vm.checkArgList(args); err != nil {
			return err
		}
	}
	if mode == runningCall && site != nil && site.leaf.Load() && objVal.Type() == types.TYPE_OBJ &&
		vm.tryMarkedLeaf(site, objVal, name.Str(), args) {
		return nil
	}
	return vm.startVerbCallResolved(objVal, name.Str(), name, args, argsList, borrowedArgs, nil, site, mode)
}

// verbNotFound is the E_VERBNF a verb call on target raises when no callable
// verb is named name (a waif call's name carries its ':' prefix).
func verbNotFound(target types.Value, name string, omitReceiver bool) MooError {
	var err MooError
	if omitReceiver {
		err = newMooError(types.E_VERBNF, "Verb not found: "+name)
	} else {
		err = newMooErrorf(types.E_VERBNF, "Verb not found: %s:%s()", builtins.PublicLiteral(target), name)
	}
	return err.withMessage().withValue(types.NewList([]types.Value{target, types.NewStr(name)}))
}

func (vm *VM) startVerbCall(objVal types.Value, verbName string, args []types.Value) error {
	return vm.startVerbCallResolved(objVal, verbName, types.None, args, types.None, false, nil, nil, callbackCall)
}

// resolvedVerb is a call target the caller has already looked up, through the
// task's transaction, for the object and name it passes to
// startVerbCallResolved.
type resolvedVerb struct {
	verb    dbstore.VerbView
	definer types.ObjID
}

// startVerbCallResolved is startVerbCall with the verb lookup optionally done
// by the caller: a nil resolved looks the verb up here. nameValue is verbName
// as a string value when the caller has one, and None otherwise. argsList is
// args as a list value when the caller has one (a spliced call), which becomes
// the callee's `args` without a copy, and None otherwise. borrowedArgs means
// the dispatcher owns the input slice, so the frame must take its own copy.
// site, when not nil,
// is the static call site making the call. Resolution keys use the actual
// lookup target, independently of thisValue. MOO's verb-call opcodes use
// obj_proto when needed. Runtime callbacks address numbered receivers directly.
func (vm *VM) startVerbCallResolved(objVal types.Value, verbName string, nameValue types.Value, args []types.Value, argsList types.Value, borrowedArgs bool, resolved *resolvedVerb, site *verbCallSite, mode verbCallMode) error {
	// Resolve the object ID from the target value.
	// Handles ObjValue (including anonymous), WaifValue, and primitive prototypes.
	var objID types.ObjID
	thisValue := types.None // Non-None for waif, primitive, and anonymous targets
	isWaif := false

	switch objVal.Type() {
	case types.TYPE_OBJ, types.TYPE_ANON:
		objID = objVal.ID()
		if objVal.IsAnonymous() {
			thisValue = objVal // "this" = the anonymous ObjValue itself
		}
	case types.TYPE_WAIF:
		thisValue = objVal // "this" = the waif itself
		isWaif = true
	default:
		// Check for primitive prototype dispatch (str, int, float, list, map, err)
		if vm.Store != nil {
			protoID := getVerbPrototypeFromStore(vm.Context.StoreTxn, objVal)
			if protoID != types.ObjNothing {
				objID = protoID
				thisValue = objVal // "this" = the primitive value itself
			} else {
				return newMooError(types.E_TYPE, "verb call requires an object")
			}
		} else {
			return newMooError(types.E_TYPE, "verb call requires an object")
		}
	}

	if vm.Store == nil {
		return newMooError(types.E_INVIND, "no object store available")
	}

	txn := vm.Context.StoreTxn
	if isWaif {
		var ec types.ErrorCode
		objID, ec = txn.WaifClass(objVal)
		if ec != types.E_NONE {
			return newMooError(ec, "WAIF class read")
		}
	}

	lookupVerbName := verbName
	if isWaif {
		lookupVerbName = site.waifName(verbName)
		nameValue = types.None
	}
	var target dbstore.CallTarget
	var code types.ErrorCode
	if resolved != nil {
		target.Verb, target.Definer = resolved.verb, resolved.definer
		if !txn.Valid(objID) {
			code = types.E_INVIND
		}
	} else {
		var lookup *dbstore.VerbCallSite
		if site != nil {
			lookup = site.lookup
		}
		code = txn.ResolveCallAt(lookup, objID, lookupVerbName, &target)
	}

	// Only invalid numbered receivers can fall back to obj_proto. Keep the
	// validity observation and do not cache the prototype at their call site.
	if code == types.E_INVIND {
		prototype := types.ObjNothing
		if mode != callbackCall && objVal.Type() == types.TYPE_OBJ {
			prototype = getVerbPrototypeFromStore(txn, objVal)
		}
		if prototype == types.ObjNothing {
			vm.Store.NoteVerbCacheMiss()
			return newMooErrorf(types.E_INVIND, "invalid object #%d", objID)
		}
		objID, thisValue, site = prototype, objVal, nil
		var err error
		target.Verb, target.Definer, err = findCallableVerbForRead(txn, objID, lookupVerbName)
		code = types.E_NONE
		if err != nil {
			code = types.E_VERBNF
		}
	}
	// A verb without the execute flag does not shadow a same-named, executable
	// verb defined further up the ancestry chain — ToastStunt's call dispatch
	// (obj:verb() syntax) skips past it and keeps searching. Only when no
	// ancestor defines an executable match does dispatch fail, as E_VERBNF.
	if code == types.E_VERBNF {
		vm.Store.NoteVerbCacheMiss()
		// Toast's direct-call error sees both #-1 and integer -1 as
		// NOTHING in its receiver union.
		omitReceiver := (objVal.Type() == types.TYPE_OBJ && objVal.ID() == types.ObjNothing) ||
			(objVal.Type() == types.TYPE_INT && objVal.Int() == int64(types.ObjNothing))
		return verbNotFound(objVal, lookupVerbName, omitReceiver)
	}
	verb, defObjID := &target.Verb, target.Definer

	// Try to compile verb to bytecode. The store carries the verb's content key,
	// so the cache lookup on this hot path does not rehash the source.
	var prog *bytecode.Program
	var diagnostics []compiler.Diagnostic
	if site != nil {
		prog, diagnostics = site.compile(vm.Builtins.Registry().Compiler(), verb.Code, verb.CodeKey)
	} else {
		prog, diagnostics = vm.Builtins.Registry().Compiler().CompileMOOWithKey(verb.Code, verb.CodeKey)
	}
	if len(diagnostics) > 0 {
		return newMooErrorf(types.E_VERBNF, "compile error in %s: %s", verbName, diagnostics[0].Error())
	}

	// Enforce the frame limit before touching the task context, locals, or
	// activation stack: like Toast's call_verb2, a call refused with E_MAXREC
	// leaves the caller running with its own this, permissions, and thread mode.
	if err := vm.checkFrameLimit(); err != nil {
		return err
	}
	// --- Native frame push ---

	// Get current frame's context for caller/player
	currentFrame := vm.CurrentFrame()
	callerObj := currentFrame.This
	player := vm.playerForVerbCall(currentFrame)

	// Trace nested verb calls when tracing is enabled.
	trace.VerbCall(objID, lookupVerbName, len(args), player, callerObj)
	// A terminal property read is committed, never speculative. On error
	// install the full debug activation immediately after GET_PROP so the
	// ordinary unwinder sees its exact state without repeating the read.
	var getterErr error
	if mode == runningCall && currentFrame.commandSource != nil && len(args) == 0 &&
		!vm.Context.ThisValue.CouldHoldFinalizable() && !currentFrame.ThisValue.CouldHoldFinalizable() &&
		(isWaif || thisValue.IsNone()) && verb.Perms.Has(dbstore.VerbDebug) && terminalGetter(prog) && vm.fastTick() {
		getterErr = vm.readGetter(prog, objVal, verb.Owner)
		if getterErr == nil {
			if isWaif {
				vm.collectPendingFinalizationsFromValue(objVal)
			}
			trace.VerbReturn(objID, lookupVerbName, vm.Peek(0).Type())
			return nil
		}
	}
	// A borrowed command environment has no finalization roots. Other
	// environments and receivers with roots need the normal pop scan.
	if getterErr == nil && mode == runningCall && currentFrame.commandSource != nil && !vm.Context.ThisValue.CouldHoldFinalizable() &&
		!objVal.CouldHoldFinalizable() && !currentFrame.ThisValue.CouldHoldFinalizable() {
		if value, ok := vm.leafReturn(prog, objVal, args, defObjID, lookupVerbName); ok {
			if site != nil && !site.leaf.Load() {
				site.leaf.Store(true)
			}
			trace.VerbReturn(objID, lookupVerbName, value.Type())
			vm.Push(value)
			return nil
		}
	}

	// Save current context fields for restore on return/unwind
	var savedThisObj types.ObjID
	savedThisValue := types.None
	var savedVerb string
	var savedProgrammer types.ObjID
	savedThreadMode := true
	if vm.Context != nil {
		savedThisObj = vm.Context.ThisObj
		savedThisValue = vm.Context.ThisValue
		savedVerb = vm.Context.Verb
		savedProgrammer = vm.Context.Programmer
		savedThreadMode = vm.Context.ThreadMode
	}

	// Push new stack frame, filled in place: takeFrame's fields are zero
	// except the loop and handler stacks. copyCommandLocals below sets every
	// command variable, so the frame skips their defaults.
	frame := vm.takeFrame()
	frame.Program = prog
	if borrowedArgs {
		// Protected builtins borrow arguments too. Their wrappers execute
		// in this same VM, so the direct args[i] read has the same lifetime.
		if mode != steppedCall && indexedArguments(prog, args) {
			args = vm.keepArguments(frame, args)
		} else {
			args, argsList = vm.ownCallArgs(frame, args)
		}
	}
	frame.BasePointer = vm.SP
	frame.Locals = vm.allocLocals(prog.NumLocals)
	frame.localsOnStack = true
	frame.This = objID
	frame.ThisValue = thisValue
	frame.Player = player
	frame.Verb = lookupVerbName
	frame.StoredVerbNames = verb.Names
	frame.CodeInstall = verb.Install
	frame.Caller = callerObj
	frame.VerbLoc = defObjID
	frame.Args = args
	frame.IsVerbCall = true
	frame.VerbDebug = verb.Perms.Has(dbstore.VerbDebug)
	frame.SavedThisObj = savedThisObj
	frame.SavedThisValue = savedThisValue
	frame.SavedVerb = savedVerb
	frame.SavedProgrammer = savedProgrammer
	frame.SavedThreadMode = savedThreadMode
	bindings := prog.FrameBindings
	if bindings == 0 || bindings&bytecode.BindTypes != 0 {
		bindTypeConstants(frame)
	}
	frame.trackVerbFinalization()

	// Pre-populate built-in variables using their compiler-resolved slots.
	// For waif/primitive/anonymous targets, "this" is the actual value, not NewObj(objID).
	if bindings == 0 || bindings&bytecode.BindReceiver != 0 {
		if !thisValue.IsNone() {
			SetLocalBySlot(frame, prog.BuiltinSlots.This, thisValue)
		} else {
			SetLocalBySlot(frame, prog.BuiltinSlots.This, types.NewObj(objID))
		}
	}
	if bindings == 0 || bindings&bytecode.BindCallLocals != 0 {
		// Toast drops a leading ':' for any receiver (execute.cc call_verb2).
		if prog.BuiltinSlots.Verb != 0 && (nameValue.IsNone() || strings.HasPrefix(lookupVerbName, ":")) {
			nameValue = types.NewStr(strings.TrimPrefix(lookupVerbName, ":"))
		}
		callerValue := currentFrame.ThisValue
		if callerValue.IsNone() {
			callerValue = types.NewObj(callerObj)
		}
		SetLocalBySlot(frame, prog.BuiltinSlots.Verb, nameValue)
		SetLocalBySlot(frame, prog.BuiltinSlots.Caller, callerValue)
		if !frame.argsOnStack {
			setArgsLocal(frame, args, argsList)
		}
		SetLocalBySlot(frame, prog.BuiltinSlots.Player, types.NewObj(player))
	}

	copyCommandLocals(frame, currentFrame)

	// Update shared context for builtins
	if vm.Context != nil {
		vm.Context.ThisObj = objID
		vm.Context.ThisValue = thisValue // waif/primitive/anonymous value, or nil for normal
		vm.Context.Verb = lookupVerbName
		vm.Context.Programmer = verb.Owner
		// Every verb activation, pass() included, starts with Toast's
		// default thread mode (call_verb2 with DEFAULT_THREAD_MODE).
		vm.Context.ThreadMode = true
	}

	vm.pushVerbFrame(frame, verb.Owner)
	if getterErr != nil {
		frame.IP = 4
		return getterErr
	}

	// Return nil — Run() loop continues executing the new frame's bytecode
	return nil
}

func (vm *VM) markBuiltinCaller(name string, pc int) {
	frame := vm.CurrentFrame()
	frame.BuiltinCaller, frame.BuiltinPC = name, pc
	if vm.Task != nil {
		vm.Task.SetTopFrameBuiltinCaller(name, pc)
	}
}

// nameBuiltinCaller names the callback a builtin just pushed by name, keeping
// its pc. Toast's OP_BI_FUNC_CALL records the id of the builtin the bytecode
// called on the new activation, call_function's when the callback's builtin
// was reached through call_function("move", ...), and unwind_stack records
// that same id on each later callback of the continuation (execute.cc
// OP_BI_FUNC_CALL BI_CALL, unwind_stack BI_CALL); callers(), task_stack() and
// tracebacks name the frame by it.
func (vm *VM) nameBuiltinCaller(name string) {
	frame := vm.CurrentFrame()
	if name == "" || frame == nil || frame.BuiltinCaller == "" || frame.BuiltinCaller == name {
		return
	}
	vm.markBuiltinCaller(name, frame.BuiltinPC)
}

func (vm *VM) pushInitialize(created types.Value, args []types.Value, builtin string) types.Result {
	// The builtin returns the created object after the callback, regardless of
	// the callback's normal result. The ordinary stack preserves it on suspend.
	vm.Push(created)
	// Most objects have no initialize verb. Resolve it here, as
	// startVerbCallResolved would, so that case returns without building the
	// E_VERBNF error it would raise and this would discard.
	var resolved *resolvedVerb
	if vm.Store != nil && (created.Type() == types.TYPE_OBJ || created.Type() == types.TYPE_ANON) {
		var target dbstore.CallTarget
		switch vm.Context.StoreTxn.ResolveCallAt(nil, created.ID(), "initialize", &target) {
		case types.E_VERBNF:
			vm.Store.NoteVerbCacheMiss()
			vm.Pop()
			return types.Ok(created)
		case types.E_NONE:
			resolved = &resolvedVerb{verb: target.Verb, definer: target.Definer}
		}
	}
	if err := vm.startVerbCallResolved(created, "initialize", types.None, args, types.None, false, resolved, nil, callbackCall); err != nil {
		vm.Pop()
		if errorCode(err) == types.E_VERBNF {
			return types.Ok(created)
		}
		return moveLifecycleErrorResult(err)
	}
	vm.CurrentFrame().DiscardReturn = true
	vm.markBuiltinCaller(builtin, 2)
	return types.Result{Flow: types.FlowBuiltinPush}
}

// pushProtectedVerb shares ordinary verb activation, return, unwind, and
// suspension with the calling VM. It resolves #0:name from the call site in
// slot, the protected builtin's own, so repeated calls reuse the site's lookup
// record and compiled program; found is false, with nothing pushed, when #0
// has no callable verb by that name. args belongs to the builtin dispatcher and
// is copied for the wrapper's frame. A short wrapper that only screens its
// arguments and forwards them gives its value at once, without a frame
// (framelessWrapper).
func (vm *VM) pushProtectedVerb(name types.Value, slot *atomic.Value, args []types.Value) (types.Result, bool) {
	site := protectedSiteIn(slot)
	verb, definer, err := vm.Context.StoreTxn.FindCallableVerbAt(site.call.lookup, types.ObjID(0), name.Str())
	if err != nil {
		return types.Result{}, false
	}
	if value, ok := vm.framelessWrapper(site, &verb, name.Str(), args); ok {
		return types.Ok(value), true
	}
	threadMode := vm.Context.ThreadMode
	resolved := resolvedVerb{verb: verb, definer: definer}
	if err := vm.startVerbCallResolved(types.NewObj(0), name.Str(), name, args, types.None, true, &resolved, &site.call, callbackCall); err != nil {
		result := types.Err(errorCode(err))
		result.Reason = exceptionReason(err)
		return result, true
	}
	// Toast runs a #0:bf_<name> wrapper in the calling activation's thread
	// mode rather than the default one (functions.cc call_bi_func).
	vm.Context.ThreadMode = threadMode
	return types.Result{Flow: types.FlowBuiltinPush}, true
}

// executePass handles OP_PASS. The unprotected path keeps a spliced argument
// list so the callee can reuse it. Protected calls use builtin dispatch.
func (vm *VM) executePass() error {
	registry := vm.Builtins.Registry()
	id, enabled := registry.GetID("pass")
	if enabled && vm.Context != nil && vm.Builtins.MayRedirectByID(id, vm.builtinExecution()) {
		return vm.executeCallBuiltin(id)
	}
	argc := int(vm.FetchByte())

	frame := vm.CurrentFrame()
	// Get pass-through args
	var passArgs []types.Value
	passList := types.None
	borrowedArgs := argc >= 1 && argc <= 4
	if argc == 0xFF {
		// Splice mode: args list is on top of stack
		listVal := vm.Pop()
		if listVal.Type() != types.TYPE_LIST {
			return newMooError(types.E_TYPE, "expected list for spliced pass() args")
		}
		passArgs, passList = splicedArgs(listVal), listVal
	} else if borrowedArgs {
		passArgs = vm.borrowCallArgs(argc)
	} else if argc > 0 {
		passArgs = vm.PopN(argc)
	}
	if argc != 0xFF && argc >= 2 {
		if err := vm.checkArgList(passArgs); err != nil {
			return err
		}
	}

	// Non-debug frames resume after errors, so consume operands and args first.
	// Legacy programs have no layout fingerprint, but still require pass enabled.
	if !enabled || !vm.acceptsBuiltinLayout(frame) {
		return VMException{Code: types.E_INVARG}
	}
	return vm.startPass(passArgs, passList, borrowedArgs)
}

// startPass looks up the inherited definition and pushes its activation on
// the current VM, keeping the original receiver.
func (vm *VM) startPass(passArgs []types.Value, passList types.Value, borrowedArgs bool) error {
	frame := vm.CurrentFrame()
	if frame == nil {
		return newMooError(types.E_INVIND, "no active frame for pass()")
	}
	verbName := frame.Verb
	if verbName == "" {
		return newMooError(types.E_INVIND, "pass() called outside of a verb")
	}

	verbLoc := frame.VerbLoc
	if verbLoc == types.ObjNothing {
		return newMooError(types.E_INVIND, "pass() has no defining object")
	}

	if vm.Store == nil {
		return newMooError(types.E_INVIND, "no object store available")
	}

	txn := vm.Context.StoreTxn
	parents, parentsErr := txn.ParentsView(verbLoc)
	if parentsErr != types.E_NONE || len(parents) == 0 {
		return newMooError(types.E_INVIND, "pass() has no parent object")
	}

	// FindParentVerb walks ancestors the same way obj:verb() dispatch does
	// (FindCallableVerb): a non-executable same-named verb on an intermediate
	// ancestor is skipped, not treated as a match, so it never shadows an
	// executable verb defined further up the chain.
	site := callSiteAt(frame.Program, frame.IP-1)
	var lookup *dbstore.VerbCallSite
	if site != nil {
		lookup = site.lookup
	}
	verb, defObjID, err := txn.FindParentVerbAt(lookup, verbLoc, verbName)
	if err != nil {
		// Distinguish two cases the way ToastStunt does: if the defining object
		// has no parent at all, pass() indirects through #-1 (an invalid object)
		// and raises E_INVIND; if a real parent simply doesn't define the verb,
		// it's E_VERBNF.
		if parent, _ := txn.Parent(verbLoc); parent == types.ObjNothing {
			return newMooError(types.E_INVIND, "pass() has no parent object")
		}
		// Toast's pass() formats the numeric activation receiver, not its
		// language-visible this value. Anonymous activations receive as #-1.
		receiver := frame.This
		if frame.ThisValue.Type() == types.TYPE_ANON {
			receiver = types.ObjNothing
		}
		return verbNotFound(types.NewObj(receiver), verbName, false)
	}

	// Compile the parent verb to bytecode, keyed by the store's content key.
	prog, diagnostics := site.compile(vm.Builtins.Registry().Compiler(), verb.Code, verb.CodeKey)
	if len(diagnostics) > 0 {
		return newMooErrorf(types.E_VERBNF, "compile error in pass() for %s: %s", verbName, diagnostics[0].Error())
	}

	// As in startVerbCall, a pass() refused with E_MAXREC must leave the
	// caller's context untouched, so check before any of it changes.
	if err := vm.checkFrameLimit(); err != nil {
		return err
	}
	// --- Native frame push ---

	// Save current context fields for restore on return/unwind
	var savedThisObj types.ObjID
	savedThisValue := types.None
	var savedVerb string
	var savedProgrammer types.ObjID
	savedThreadMode := true
	if vm.Context != nil {
		savedThisObj = vm.Context.ThisObj
		savedThisValue = vm.Context.ThisValue
		savedVerb = vm.Context.Verb
		savedProgrammer = vm.Context.Programmer
		savedThreadMode = vm.Context.ThreadMode
	}

	// Preserve the effective `this` value for primitive/waif/anonymous pass() calls.
	passThis := types.NewObj(frame.This)
	passThisValue := types.None
	if !frame.ThisValue.IsNone() {
		passThis = frame.ThisValue
		passThisValue = frame.ThisValue
	}
	player := vm.playerForVerbCall(frame)

	// Push new stack frame with parent verb's bytecode
	// this = current frame's this (preserve original target)
	// VerbLoc = defObjID (where the parent verb was found, for chained pass())
	// copyCommandLocals below sets every command variable, so the frame skips
	// their defaults.
	newFrame := vm.takeFrame()
	newFrame.Program = prog
	if borrowedArgs {
		passArgs, passList = vm.ownCallArgs(newFrame, passArgs)
	}
	newFrame.BasePointer = vm.SP
	newFrame.Locals = vm.allocLocals(prog.NumLocals)
	newFrame.localsOnStack = true
	newFrame.This = frame.This
	newFrame.ThisValue = passThisValue
	newFrame.Player = player
	newFrame.Verb = verbName
	newFrame.StoredVerbNames = verb.Names
	newFrame.CodeInstall = verb.Install
	newFrame.Caller = frame.This
	newFrame.VerbLoc = defObjID
	newFrame.Args = passArgs
	newFrame.IsVerbCall = true
	newFrame.VerbDebug = verb.Perms.Has(dbstore.VerbDebug)
	newFrame.SavedThisObj = savedThisObj
	newFrame.SavedThisValue = savedThisValue
	newFrame.SavedVerb = savedVerb
	newFrame.SavedProgrammer = savedProgrammer
	newFrame.SavedThreadMode = savedThreadMode
	bindTypeConstants(newFrame)
	newFrame.trackVerbFinalization()

	// Pre-populate built-in variables
	SetLocalBySlot(newFrame, prog.BuiltinSlots.This, passThis)
	if prog.BuiltinSlots.Verb != 0 {
		SetLocalBySlot(newFrame, prog.BuiltinSlots.Verb, types.NewStr(strings.TrimPrefix(verbName, ":")))
	}
	SetLocalBySlot(newFrame, prog.BuiltinSlots.Caller, passThis)
	setArgsLocal(newFrame, passArgs, passList)
	SetLocalBySlot(newFrame, prog.BuiltinSlots.Player, types.NewObj(player))

	copyCommandLocals(newFrame, frame)

	// Update shared context for builtins
	if vm.Context != nil {
		vm.Context.ThisObj = frame.This
		vm.Context.ThisValue = passThisValue
		vm.Context.Verb = verbName
		vm.Context.Programmer = verb.Owner
		// Every verb activation, pass() included, starts with Toast's
		// default thread mode (call_verb2 with DEFAULT_THREAD_MODE).
		vm.Context.ThreadMode = true
	}

	// Trace pass() target call.
	trace.VerbCall(frame.This, verbName, len(passArgs), player, frame.This)

	vm.pushVerbFrame(newFrame, verb.Owner)

	// Return nil — Run() loop continues executing the new frame's bytecode
	return nil
}

func (vm *VM) pushVerbFrame(frame *StackFrame, owner types.ObjID) {
	if vm.Task != nil {
		frame.initialProgrammer = owner
		vm.Task.LinkActivation(&frame.activation, frame)
	}
	vm.pushFrame(frame)
}

// MaterializeActivation reads only immutable fields. Changes to the task
// programmer or builtin caller materialize the stack before updating it.
func (frame *StackFrame) MaterializeActivation() types.ActivationFrame {
	return types.ActivationFrame{
		This: frame.This, ThisValue: frame.ThisValue, Player: frame.Player,
		Programmer: frame.initialProgrammer, Caller: frame.Caller, Verb: frame.Verb,
		VerbLoc: frame.VerbLoc, Args: frame.retainedArgs(), StoredVerbNames: frame.StoredVerbNames,
	}
}

func (frame *StackFrame) retainedArgs() []types.Value {
	if frame.argsOnStack {
		return slices.Clone(frame.Args)
	}
	return frame.Args
}

func (vm *VM) playerForVerbCall(frame *StackFrame) types.ObjID {
	// A wizard's reassigned player variable names the callee's player. The
	// flag is read only when the variable differs from the frame's player.
	if vm.Context == nil {
		return frame.Player
	}
	if slot := frame.Program.BuiltinSlots.Player; slot != 0 {
		if local := frame.Locals[slot-1]; local.Type() == types.TYPE_OBJ && local.Obj() != frame.Player && vm.Context.IsWizard() {
			return local.Obj()
		}
	} else if frame.PlayerVariable != nil && vm.Context.IsWizard() {
		return *frame.PlayerVariable
	}
	return frame.Player
}

func validForRead(txn *dbstore.StoreTxn, objID types.ObjID) bool {
	return txn.Valid(objID)
}

func hasObjectFlagForRead(txn *dbstore.StoreTxn, objID types.ObjID, flag dbstore.ObjectFlags) (bool, types.ErrorCode) {
	return txn.HasObjectFlag(objID, flag)
}

// findCallableVerbForRead resolves a verb for call dispatch (obj:verb()): a
// same-named verb without execute permission does not shadow an executable one
// defined further up the ancestry chain. It reads through the task's snapshot
// transaction when present, mirroring findVerbForRead's MVCC behavior.
func findCallableVerbForRead(txn *dbstore.StoreTxn, objID types.ObjID, verbName string) (dbstore.VerbView, types.ObjID, error) {
	return txn.FindCallableVerb(objID, verbName)
}

// borrowCallArgs retains the popped operands until the callee can take
// ownership. The caller must copy them before anything pushes on the stack.
func (vm *VM) borrowCallArgs(argc int) []types.Value {
	if vm.SP < argc {
		panic("stack underflow")
	}
	start := vm.SP - argc
	args := vm.Stack[start:vm.SP:vm.SP]
	vm.SP = start
	return args
}

// indexedArguments only defers a scalar argument list the program never needs
// (bytecode.DirectArgs) or first uses in a direct indexed read. A whole-list use or an observer builds the ordinary
// immutable list. Values in the local stack must never escape by alias.
func indexedArguments(p *bytecode.Program, args []types.Value) bool {
	c := p.Code
	if p.FrameBindings&bytecode.DirectArgs == 0 && (len(c) < 4 || c[0] != byte(bytecode.OP_GET_VAR) || int(c[1])+1 != p.BuiltinSlots.Args ||
		!bytecode.IsImmediateInt(bytecode.OpCode(c[2])) || c[3] != byte(bytecode.OP_INDEX)) {
		return false
	}
	for _, v := range args {
		if v.CouldHoldFinalizable() {
			return false
		}
	}
	return true
}

func (vm *VM) keepArguments(frame *StackFrame, args []types.Value) []types.Value {
	frame.argsOnStack = true
	slots := vm.allocLocals(len(args))
	copy(slots, args)
	return slots
}

// materializeArgs builds a deferred argument list before op, unless op cannot
// read it: a DirectArgs program names args only in GET_VAR, bare or behind a
// tick prefix.
func (frame *StackFrame) materializeArgs(op bytecode.OpCode) {
	if frame.argsOnStack && (op == bytecode.OP_GET_VAR || op == bytecode.OP_TICKS || frame.Program.FrameBindings&bytecode.DirectArgs == 0) {
		frame.publishArgs()
	}
}

// publishArgs builds a deferred argument list for any reader of Locals.
func (frame *StackFrame) publishArgs() {
	if frame.argsOnStack {
		if s := frame.Program.BuiltinSlots.Args; s != 0 && frame.Locals[s-1].IsUnbound() {
			frame.setLocal(s-1, argumentList(frame.Args))
		}
	}
}

func (frame *StackFrame) copyLocals() []types.Value {
	locals := slices.Clone(frame.Locals)
	if frame.argsOnStack {
		if s := frame.Program.BuiltinSlots.Args; s != 0 && locals[s-1].IsUnbound() {
			locals[s-1] = argumentList(frame.Args)
		}
	}
	return locals
}

// ownCallArgs takes custody of borrowed VM operands or a protected builtin's
// raw arguments. Protected dispatch runs before native arity validation.
func (vm *VM) ownCallArgs(frame *StackFrame, args []types.Value) ([]types.Value, types.Value) {
	if frame.Program.BuiltinSlots.Args == 0 {
		return vm.keepArguments(frame, args), types.None
	}
	list := argumentList(args)
	return splicedArgs(list), list
}

func argumentList(args []types.Value) types.Value {
	var list types.Value
	switch len(args) {
	case 0:
		list = types.NewEmptyList()
	case 1:
		list = types.NewSingletonList(args[0])
	case 2:
		list = types.NewList2(args[0], args[1])
	case 3:
		list = types.NewList3(args[0], args[1], args[2])
	case 4:
		list = types.NewList4(args[0], args[1], args[2], args[3])
	default:
		list = types.NewList(append([]types.Value(nil), args...))
	}
	return list
}

func (frame *StackFrame) trackVerbFinalization() {
	frame.tracksFinalizationLocals = len(frame.Locals) <= 64
	frame.noNonLocalFinalizationRoots = true
	frame.noteFinalizationRoot(frame.ThisValue)
	frame.noteFinalizationRoot(frame.SavedThisValue)
	for _, argument := range frame.Args {
		frame.noteFinalizationRoot(argument)
	}
}

// setArgsLocal fills a new verb frame's `args` variable with args, as list
// when the caller already holds them as a list value (None otherwise). A
// program that never names `args` has no slot for it, and nothing reads the
// list then: the arguments stay on the frame (frame.Args) for pass(),
// suspension and callers, so no list is built.
func setArgsLocal(frame *StackFrame, args []types.Value, list types.Value) {
	slot := frame.Program.BuiltinSlots.Args
	if slot == 0 {
		return
	}
	if list.IsNone() {
		list = types.NewList(args)
	}
	SetLocalBySlot(frame, slot, list)
}

// commandSlots returns the program's one-based local slots for the command
// variables, in task.CommandVariableNames order; zero means not referenced.
func commandSlots(program *bytecode.Program) [6]int {
	s := &program.BuiltinSlots
	return [...]int{s.Argstr, s.Dobjstr, s.Iobjstr, s.Prepstr, s.Dobj, s.Iobj}
}

func usesCommandSlots(program *bytecode.Program) bool {
	if program.FrameBindings != 0 {
		return program.FrameBindings&bytecode.BindCommands != 0
	}
	return program.BuiltinSlots.HasCommandSlots()
}

func copyCommandLocals(dst, src *StackFrame) {
	if src.commandSource != nil && !usesCommandSlots(dst.Program) {
		dst.commandSource = src.commandSource
		return
	}
	copyExplicitCommandLocals(dst, src)
}

func copyExplicitCommandLocals(dst, src *StackFrame) {
	slots := commandSlots(dst.Program)
	dst.commandSource = nil
	for index, value := range src.commandEnvironment() {
		if slot := slots[index]; slot != 0 {
			SetLocalBySlot(dst, slot, value)
		} else {
			dst.CommandEnvironment[index] = value
			dst.noteFinalizationRoot(value)
		}
	}
	// This frame has gathered the caller's explicit locals into a complete
	// environment. Descendants can borrow it again if it has no roots.
	if dst.noNonLocalFinalizationRoots && !usesCommandSlots(dst.Program) {
		dst.commandSource = &dst.CommandEnvironment
	}
}

func (frame *StackFrame) storedCommands() [6]types.Value {
	if frame.commandSource != nil {
		return *frame.commandSource
	}
	return frame.CommandEnvironment
}

func (frame *StackFrame) commandEnvironment() [6]types.Value {
	values := frame.storedCommands()
	for index, slot := range commandSlots(frame.Program) {
		if slot != 0 {
			values[index] = frame.Locals[slot-1]
		}
	}
	return values
}

// callerValue is frame i's caller as its caller slot holds it: the calling
// activation's this, which is the value itself for a waif, anonymous object
// or primitive (Toast's call_verb2 and setup_activ_for_eval bind
// CALLER_ACTIV._this).
func (vm *VM) callerValue(i int) types.Value {
	frame := vm.Frames[i]
	if frame.CallerValue != nil {
		return *frame.CallerValue
	}
	if i > 0 && (frame.IsVerbCall || frame.IsEvalFrame) {
		if below := vm.Frames[i-1]; !below.ThisValue.IsNone() {
			return below.ThisValue
		}
	}
	return types.NewObj(frame.Caller)
}

// clearedVariables asks, when a variables map is built, which variables
// Toast holds unbound in frame at its current call: those its OP_PUSH_CLEAR
// has unbound (compiler.ClearedVariables). Barn keeps their values, which the
// program never reads again; only the map leaves them out. Nil when the VM has
// no compiler to ask.
func (vm *VM) clearedVariables(frame *StackFrame) func() []string {
	if vm.Builtins == nil || frame.Program == nil {
		return nil
	}
	compile, program, ip := vm.Builtins.Registry().Compiler(), frame.Program, frame.IP
	// Resolving a call recompiles the native vector, and a task that sleeps in
	// a loop, or many tasks in one verb, stop at the same call. The program
	// keeps the immutable names, never the activation's values.
	return func() []string {
		return program.ClearedAt(ip, func() []string {
			cleared, _ := compile.ClearedVariables(program, ip)
			return cleared
		})
	}
}

// nonObjectCaller is frame i's caller when it is not an object number, which
// a checkpoint must keep (Toast writes the caller slot's value), and nil
// otherwise.
func (vm *VM) nonObjectCaller(i int) *types.Value {
	if caller := vm.callerValue(i); caller.Type() != types.TYPE_OBJ {
		return &caller
	}
	return nil
}

// frameBuiltins is frame i's values for the built-in variables its program
// does not name: the values the frame setup gives those variables' slots.
func (vm *VM) frameBuiltins(i int) *types.FrameBuiltins {
	frame := vm.Frames[i]
	this := frame.ThisValue
	verb := frame.Verb
	if this.IsNone() {
		this = types.NewObj(frame.This)
	}
	if i > 0 || this.Type() == types.TYPE_WAIF {
		verb = strings.TrimPrefix(verb, ":")
	}
	player := frame.Player
	if frame.PlayerVariable != nil {
		player = *frame.PlayerVariable
	}
	return &types.FrameBuiltins{
		This:    this,
		Player:  types.NewObj(player),
		Caller:  vm.callerValue(i),
		Verb:    types.NewStr(verb),
		Args:    frame.retainedArgs(),
		Command: frame.commandEnvironment(),
	}
}
