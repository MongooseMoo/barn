package vm

import (
	"strings"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// BuildVMRegistry creates a builtins registry suitable for the bytecode VM.
// It registers standard builtins and the VM-aware eval() and pass() builtins.
func BuildVMRegistry() *builtins.Registry {
	registry, err := builtins.NewRegistryFromDescriptors(config.DefaultCapabilities(), Descriptors())
	if err != nil {
		panic(err)
	}
	return registry
}

// Descriptors contributes complete VM-owned descriptors before construction.
// The builtins added after eval and pass follow them so older IDs never move.
func Descriptors() []builtins.Descriptor {
	return builtins.Descriptors(vmDescriptors()...)
}

func vmDescriptors() []builtins.Descriptor {
	return []builtins.Descriptor{
		builtins.Descriptor{Name: "eval", Signature: &builtins.Signature{MinArgs: 1, MaxArgs: -1, ArgTypes: []int64{2}}, Visibility: builtins.Public, Effect: builtins.Transactional, Determinism: builtins.Ambient, Capability: config.Core, Implementation: func(ctx *builtins.Execution, args []types.Value) types.Result {
			if len(args) < 1 {
				return types.Err(types.E_ARGS)
			}
			store := ctx.Store

			hasProgrammer, errCode := ctx.StoreTxn.HasObjectFlag(ctx.Programmer, dbstore.FlagProgrammer)
			if errCode != types.E_NONE || !hasProgrammer {
				return types.Err(types.E_PERM)
			}

			lines := make([]string, 0, len(args))
			for _, arg := range args {
				if arg.Type() != types.TYPE_STR {
					return types.Err(types.E_TYPE)
				}
				// Preserve physical source lines for diagnostics and checkpoints.
				s := arg.Str()
				for {
					line, rest, more := strings.Cut(s, "\n")
					lines = append(lines, line)
					if !more {
						break
					}
					s = rest
				}
			}

			prog, diagnostics := ctx.Registry.Compiler().CompileMOO(lines)
			if len(diagnostics) > 0 {
				errors := make([]types.Value, len(diagnostics))
				for i, diagnostic := range diagnostics {
					errors[i] = types.NewStr(diagnostic.Error())
				}
				return types.Ok(types.NewList([]types.Value{
					types.NewInt(0),
					types.NewList(errors),
				}))
			}

			if ctx.PushEval == nil {
				evalVM := NewVM(store, ctx.Session)
				evalVM.Context = ctx.Context
				evalVM.Task = ctx.Task
				// No scheduler is running (inspection tools); honor the session's
				// foreground tick budget the way the engine path does.
				evalVM.TickLimit, _ = builtins.TaskLimits(ctx.StoreTxn, false)
				frame := evalVM.PrepareVerbFrame(prog, types.ObjNothing, ctx.Player, ctx.ThisObj, "", types.ObjNothing, []types.Value{})
				SetLocalBySlot(frame, prog.BuiltinSlots.This, types.NewObj(types.ObjNothing))
				SetLocalBySlot(frame, prog.BuiltinSlots.Player, types.NewObj(ctx.Player))
				SetLocalBySlot(frame, prog.BuiltinSlots.Caller, types.NewObj(ctx.ThisObj))
				SetLocalBySlot(frame, prog.BuiltinSlots.Verb, types.NewStr(""))
				SetLocalBySlot(frame, prog.BuiltinSlots.Args, types.NewList([]types.Value{}))
				SetLocalBySlot(frame, prog.BuiltinSlots.Argstr, types.NewStr(""))
				SetLocalBySlot(frame, prog.BuiltinSlots.Dobjstr, types.NewStr(""))
				SetLocalBySlot(frame, prog.BuiltinSlots.Iobjstr, types.NewStr(""))
				SetLocalBySlot(frame, prog.BuiltinSlots.Prepstr, types.NewStr(""))
				SetLocalBySlot(frame, prog.BuiltinSlots.Dobj, types.NewObj(types.ObjNothing))
				SetLocalBySlot(frame, prog.BuiltinSlots.Iobj, types.NewObj(types.ObjNothing))
				result := evalVM.ExecuteLoop()
				if result.Flow == types.FlowException {
					return types.Ok(types.NewList([]types.Value{types.NewInt(0), types.NewErr(result.Error)}))
				}
				if result.Val.IsNone() {
					result.Val = types.NewInt(0)
				}
				return types.Ok(types.NewList([]types.Value{types.NewInt(1), result.Val}))
			}

			return ctx.PushEval(prog)
		}},

		builtins.Descriptor{Name: "pass", Signature: &builtins.Signature{MinArgs: 0, MaxArgs: -1, ArgTypes: []int64{}}, Visibility: builtins.Public, Effect: builtins.Transactional, Determinism: builtins.Ambient, Capability: config.Core, Implementation: func(ctx *builtins.Execution, args []types.Value) types.Result {
			if ctx.PushPass == nil {
				return types.Err(types.E_INVIND)
			}
			return ctx.PushPass(args)
		}},
	}
}

func (vm *VM) pushEval(prog *bytecode.Program) types.Result {
	if err := vm.checkFrameLimit(); err != nil {
		result := types.Err(errorCode(err))
		result.Reason = exceptionReason(err)
		return result
	}
	ctx := vm.Context
	// The calling activation's player, which a wizard's verb can have changed
	// from the task's (Toast's setup_activ_for_eval).
	player := ctx.Player
	if caller := vm.CurrentFrame(); caller != nil {
		player = caller.Player
	}
	frame := vm.frameFrom(StackFrame{
		Program:       prog,
		IP:            0,
		BasePointer:   vm.SP,
		Locals:        vm.allocLocals(prog.NumLocals),
		localsOnStack: true,
		This:          types.ObjNothing,
		ThisValue:     types.None,
		Player:        player,
		Verb:          "",
		Caller:        ctx.ThisObj,
		VerbLoc:       types.ObjNothing,
		Args:          []types.Value{},
		IsEvalFrame:   true,
		VerbDebug:     true,
		// Toast's OP_BI_FUNC_CALL records the called builtin with bf_eval's
		// pc 2 on the eval activation (execute.cc setup_activ_for_eval,
		// verbs.cc bf_eval); write_activ saves it.
		BuiltinCaller:   "eval",
		BuiltinPC:       2,
		SavedThisObj:    ctx.ThisObj,
		SavedThisValue:  ctx.ThisValue,
		SavedVerb:       ctx.Verb,
		SavedProgrammer: ctx.Programmer,
		SavedThreadMode: ctx.ThreadMode,
	})

	SetLocalBySlot(frame, prog.BuiltinSlots.This, types.NewObj(types.ObjNothing))
	SetLocalBySlot(frame, prog.BuiltinSlots.Player, types.NewObj(player))
	// caller is the calling activation's this, the value itself for a waif,
	// anonymous object or primitive (Toast's setup_activ_for_eval).
	caller := types.NewObj(ctx.ThisObj)
	if below := vm.CurrentFrame(); below != nil && !below.ThisValue.IsNone() {
		caller = below.ThisValue
	}
	SetLocalBySlot(frame, prog.BuiltinSlots.Caller, caller)
	SetLocalBySlot(frame, prog.BuiltinSlots.Verb, types.NewStr(""))
	SetLocalBySlot(frame, prog.BuiltinSlots.Args, types.NewList([]types.Value{}))
	SetLocalBySlot(frame, prog.BuiltinSlots.Argstr, types.NewStr(""))
	SetLocalBySlot(frame, prog.BuiltinSlots.Dobjstr, types.NewStr(""))
	SetLocalBySlot(frame, prog.BuiltinSlots.Iobjstr, types.NewStr(""))
	SetLocalBySlot(frame, prog.BuiltinSlots.Prepstr, types.NewStr(""))
	SetLocalBySlot(frame, prog.BuiltinSlots.Dobj, types.NewObj(types.ObjNothing))
	SetLocalBySlot(frame, prog.BuiltinSlots.Iobj, types.NewObj(types.ObjNothing))

	ctx.ThisObj = types.ObjNothing
	ctx.ThisValue = types.None
	ctx.Verb = ""
	ctx.ThreadMode = true

	if vm.Task != nil {
		vm.Task.PushFrame(types.ActivationFrame{
			This:          types.ObjNothing,
			ThisValue:     types.None,
			Player:        player,
			Programmer:    ctx.Programmer,
			Verb:          "",
			VerbLoc:       types.ObjNothing,
			LineNumber:    1,
			IsEvalFrame:   true,
			BuiltinCaller: "eval",
			BuiltinPC:     2,
		})
	}

	vm.pushFrame(frame)
	return types.Result{Flow: types.FlowEvalPush}
}
