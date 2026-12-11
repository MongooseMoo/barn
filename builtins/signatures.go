package builtins

import (
	"cmp"
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"

	"github.com/MongooseMoo/barn/types"
)

func functionInfoEntry(name string, sig Signature) types.Value {
	argTypes := make([]types.Value, 0, len(sig.ArgTypes))
	for _, t := range sig.ArgTypes {
		argTypes = append(argTypes, types.NewInt(t))
	}
	return types.NewList([]types.Value{
		types.NewStr(name),
		types.NewInt(sig.MinArgs),
		types.NewInt(sig.MaxArgs),
		types.NewList(argTypes),
	})
}

// waifObjectArg is the object number a waif stands for where Toast accepts it
// as an object (Var::is_object() admits OBJ, ANON and WAIF) and then checks it
// with is_valid (db_objects.cc), which reads the waif pointer as an object
// number no database reaches: every validity check on it fails.
const waifObjectArg = types.ObjID(math.MaxInt64)

// objectArg is the object number a builtin taking Toast's is_object() argument
// works on: an OBJ or ANON reference's own number, or waifObjectArg for a waif.
// ok is false for any other type (E_TYPE).
func objectArg(v types.Value) (id types.ObjID, ok bool) {
	switch v.Type() {
	case types.TYPE_OBJ, types.TYPE_ANON:
		return v.ID(), true
	case types.TYPE_WAIF:
		return waifObjectArg, true
	}
	return 0, false
}

// isObjectRef reports whether v is an object reference (regular or anonymous).
// The pre-de-box code used a single ObjValue type whose assertion matched both
// TYPE_OBJ and TYPE_ANON, so callers that asserted ObjValue accepted anonymous
// references too; this preserves that exact behavior.
func isObjectRef(v types.Value) bool {
	t := v.Type()
	return t == types.TYPE_OBJ || t == types.TYPE_ANON
}

// Registration wildcards (structures.h): argument types below zero that admit
// more than one value type. function_info reports them as these codes.
const (
	argAny     int64 = -1 // TYPE_ANY
	argNumeric int64 = -2 // TYPE_NUMERIC: INT or FLOAT
	argFlag    int64 = -3 // TYPE_FLAG: INT or BOOL
)

func valueMatchesFunctionArgType(v types.Value, expected int64) bool {
	switch expected {
	case argAny:
		return true
	case argNumeric:
		t := v.Type()
		return t == types.TYPE_INT || t == types.TYPE_FLOAT
	case argFlag:
		t := v.Type()
		return t == types.TYPE_INT || t == types.TYPE_BOOL
	default:
		return int64(v.Type()) == expected
	}
}

// flagArg is is_true of a value in an argFlag position; ok is false when the
// value is neither INT nor BOOL (E_TYPE).
func flagArg(v types.Value) (truth, ok bool) {
	if !valueMatchesFunctionArgType(v, argFlag) {
		return false, false
	}
	return v.Truthy(), true
}

func validateFunctionArgs(sig Signature, args []types.Value) (code types.ErrorCode, index int, expectedType int64) {
	if int64(len(args)) < sig.MinArgs {
		return types.E_ARGS, 0, 0
	}
	if sig.MaxArgs >= 0 && int64(len(args)) > sig.MaxArgs {
		return types.E_ARGS, 0, 0
	}
	for i, expected := range sig.ArgTypes {
		if i >= len(args) {
			break
		}
		matchedAlternative := false
		for _, alternative := range sig.Alternatives[i] {
			if valueMatchesFunctionArgType(args[i], alternative) {
				matchedAlternative = true
				break
			}
		}
		if matchedAlternative {
			continue
		}
		if !valueMatchesFunctionArgType(args[i], expected) {
			return types.E_TYPE, i, expected
		}
	}
	if sig.VariadicType != nil {
		for i := len(sig.ArgTypes); i < len(args); i++ {
			if !valueMatchesFunctionArgType(args[i], *sig.VariadicType) {
				return types.E_TYPE, i, *sig.VariadicType
			}
		}
	}
	return types.E_NONE, 0, 0
}

func functionArgTypeError(function string, position int, expected int64, actual types.Value) types.Result {
	var expectedName string
	switch expected {
	case argNumeric:
		expectedName = "number"
	case argFlag:
		expectedName = "integer or boolean"
	default:
		expectedName = types.TypeCode(expected).ToastName()
	}
	message := fmt.Sprintf("Type mismatch (args[%d] of %s() expected %s; got %s)", position, function, expectedName, actual.Type().ToastName())
	return types.Raise(types.NewErr(types.E_TYPE), message, types.NewInt(0))
}

func functionArgError(name string, sig Signature, args []types.Value, code types.ErrorCode, index int, expectedType int64) types.Result {
	if code == types.E_TYPE {
		return functionArgTypeError(name, index+1, expectedType, args[index])
	}
	if sig.PlainArityError {
		return types.Err(types.E_ARGS)
	}
	// functions.cc call_bi_func: "expected MIN-MAX" whenever the bounds differ
	// (a variadic MAX of -1 prints as "MIN--1"), "expected N" otherwise.
	expected := fmt.Sprintf("%d", sig.MinArgs)
	if sig.MinArgs != sig.MaxArgs {
		expected = fmt.Sprintf("%d-%d", sig.MinArgs, sig.MaxArgs)
	}
	message := fmt.Sprintf("Incorrect number of arguments (expected %s; got %d)", expected, len(args))
	return types.Result{
		Flow:  types.FlowException,
		Error: code,
		Val: types.NewList([]types.Value{
			types.NewErr(code),
			types.NewStr(message),
			types.NewInt(0),
		}),
	}
}

type functionInfoOption struct {
	index int
	entry *builtinEntry
}

// prepareFunctionInfo builds immutable MOO lists after capability filtering.
func (r *Registry) prepareFunctionInfo() {
	visible := make([]*builtinEntry, 0, len(r.nameToID))
	for _, entry := range r.entries {
		if entry != nil && entry.visibility != Hidden {
			visible = append(visible, entry)
		}
	}
	slices.SortFunc(visible, func(a, b *builtinEntry) int {
		return cmp.Compare(a.name, b.name)
	})

	entries := make([]types.Value, len(visible))
	for i, entry := range visible {
		entry.info = functionInfoEntry(entry.name, entry.sig)
		entries[i] = entry.info
		if entry.optionSig != nil {
			entry.optionInfo = functionInfoEntry(entry.name, *entry.optionSig)
			r.functionInfoOptions = append(r.functionInfoOptions, functionInfoOption{i, entry})
		}
	}
	r.functionInfoList = types.NewList(entries)
}

func (r *Registry) allFunctionInfo(ctx *Execution) types.Value {
	if r.nameToID == nil {
		return types.NewEmptyList()
	}
	var entries []types.Value
	for _, option := range r.functionInfoOptions {
		if option.entry.signature(ctx) == option.entry.optionSig {
			if entries == nil {
				entries = slices.Clone(r.functionInfoList.Elements())
			}
			entries[option.index] = option.entry.optionInfo
		}
	}
	if entries != nil {
		return types.NewList(entries)
	}
	return r.functionInfoList
}

func builtinFunctionInfo(ctx *Execution, args []types.Value) types.Result {
	r := ctx.Registry
	if r == nil {
		return types.Err(types.E_INVARG)
	}

	if len(args) > 1 {
		return types.Err(types.E_ARGS)
	}

	if len(args) == 0 {
		return types.Ok(r.allFunctionInfo(ctx))
	}

	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	name := args[0].Str()
	id, found := r.lookupID(name)
	if !found || r.entries[id].visibility == Hidden {
		return types.Err(types.E_INVARG)
	}
	entry := r.entries[id]
	if entry.signature(ctx) == entry.optionSig {
		return types.Ok(entry.optionInfo)
	}
	return types.Ok(entry.info)
}

// debugCallFunction gates temporary call_function failure logging (shares the
// BARN_DEBUG_RETRY diagnosis env with the store/engine instrumentation).
var debugCallFunction = os.Getenv("BARN_DEBUG_RETRY") != ""

func builtinCallFunction(ctx *Execution, args []types.Value) types.Result {
	if ctx.Session == nil {
		return types.Err(types.E_INVARG)
	}

	if len(args) < 1 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	name := args[0].Str()
	r := ctx.Session.registry
	id, found := r.lookupID(name)
	if !found {
		// execute.cc bf_call_function: make_raise_pack(E_INVARG, "Unknown
		// built-in function", <name>).
		return types.Result{
			Flow:  types.FlowException,
			Error: types.E_INVARG,
			Val:   types.NewList([]types.Value{types.NewErr(types.E_INVARG), types.NewStr("Unknown built-in function"), args[0]}),
		}
	}
	result := ctx.Session.CallByIDWithExecution(id, ctx, args[1:])
	if debugCallFunction && result.Flow == types.FlowException {
		slog.Warn("DEBUG-CALLFN", slog.String("fn", name),
			slog.String("error", types.NewErr(result.Error).String()),
			slog.Int("nargs", len(args)-1))
	}
	if r.entries[id].name == "max_object" && result.IsNormal() {
		if result.Val.Type() == types.TYPE_INT {
			return types.Ok(types.NewObj(types.ObjID(result.Val.Int())))
		}
	}
	return result
}

func signaturesDescriptors() []Descriptor {
	return []Descriptor{
		function("call_function", Ambient, builtinCallFunction, 1, -1, 2).withLineSync(),
		function("function_info", Ambient, builtinFunctionInfo, 0, 1, 2),
	}
}
