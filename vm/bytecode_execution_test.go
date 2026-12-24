package vm

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func runBytecodeProgram(t *testing.T, code string, store *dbstore.Store, ctx *task.Context) types.Result {
	t.Helper()
	registry := BuildVMRegistry()
	prog, diagnostics := registry.Compiler().CompileMOO([]string{code})
	if len(diagnostics) > 0 {
		t.Fatalf("compile failed: %v", diagnostics)
	}
	return runCompiledBytecodeProgram(prog, registry, store, ctx)
}

func runCompiledBytecodeProgram(prog *bytecode.Program, registry *builtins.Registry, store *dbstore.Store, ctx *task.Context) types.Result {
	if store == nil {
		store = dbstore.NewStore()
	}
	if ctx == nil {
		ctx = task.NewContext()
	}
	taskValue := task.NewState(1, types.ObjID(0), ctx.TicksRemaining, 1)

	session := newTestSessionWithTaskManager(registry)
	ctx.Store = store

	machine := NewVM(store, session)
	machine.Context = ctx
	machine.Task = taskValue
	result := machine.Run(prog)
	for result.Flow == types.FlowSuspend || result.Flow == types.FlowFork {
		if result.Flow == types.FlowFork && result.ForkInfo != nil && result.ForkInfo.VarName != "" {
			machine.SetForkResult(0)
		}
		result = machine.Resume()
	}
	return result
}

// Raw reported input: builtins/map.yaml::first_last_index. Markers evaluated
// inside range bounds must expose the actual first/last keys, not the map size.
func TestMapRangeFirstLastMarkersExposeActualKeys(t *testing.T) {
	result := runBytecodeProgram(t, `
x = [];
r = {};
x[1] = 1;
x[(a = ^)..(b = $)];
r = {@r, {a, b}};
x[2] = 2;
x[(a = ^)..(b = $)];
r = {@r, {a, b}};
x[3] = 3;
x[(a = ^)..(b = $)];
r = {@r, {a, b}};
x[5] = 5;
x[(a = ^)..(b = $)];
r = {@r, {a, b}};
x[8] = 8;
x[(a = ^)..(b = $)];
return {@r, {a, b}};`, nil, nil)
	if result.Flow != types.FlowReturn || result.Val.String() != `{{1, 1}, {1, 2}, {1, 3}, {1, 5}, {1, 8}}` {
		t.Fatalf("map range marker result = %+v; want actual first and last keys", result)
	}
}

func runBytecodeExpr(t *testing.T, expr string) types.Result {
	t.Helper()
	return runBytecodeProgram(t, "return "+expr+";", nil, nil)
}

func TestIntegerLiteralPreservesFullWidth(t *testing.T) {
	for _, want := range []int64{0, 1, -1, 4294967296, 4294967297, -4294967297, 4294968296} {
		literal := strconv.FormatInt(want, 10)
		t.Run(literal, func(t *testing.T) {
			requireInt(t, runBytecodeExpr(t, literal), want)
		})
	}
}

func TestForRangeSupportsObjectBounds(t *testing.T) {
	result := runBytecodeProgram(t, `values = {}; for object in [#0..#2] values = {@values, object}; endfor return values;`, nil, nil)
	if result.Flow != types.FlowReturn || result.Val.String() != `{#0, #1, #2}` {
		t.Fatalf("object range result = flow %v, value %v, error %v; want {#0, #1, #2}", result.Flow, result.Val, result.Error)
	}
}

func TestForRangeObjectBoundsCanBeEmpty(t *testing.T) {
	result := runBytecodeProgram(t, `values = {}; for object in [#2..#0] values = {@values, object}; endfor return values;`, nil, nil)
	if result.Flow != types.FlowReturn || result.Val.String() != `{}` {
		t.Fatalf("empty object range result = flow %v, value %v, error %v; want {}", result.Flow, result.Val, result.Error)
	}
}

func TestForRangeTerminatesAtScalarCeilings(t *testing.T) {
	tests := []struct {
		name string
		code string
		want string
	}{
		{"integer", `values = {}; for value in [9223372036854775806..9223372036854775807] values = {@values, value}; endfor return values;`, `{9223372036854775806, 9223372036854775807}`},
		{"object", `values = {}; for value in [#9223372036854775806..#9223372036854775807] values = {@values, value}; endfor return values;`, `{#9223372036854775806, #9223372036854775807}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := runBytecodeProgram(t, test.code, nil, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != test.want {
				t.Fatalf("ceiling range result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}

func TestForRangeRejectsMismatchedBoundsBeforeBody(t *testing.T) {
	result := runBytecodeProgram(t, `runs = 0; try for value in [1..#2] runs = runs + 1; endfor except (E_TYPE) endtry return runs;`, nil, nil)
	if result.Flow != types.FlowReturn || result.Val.Int() != 0 {
		t.Fatalf("rejected range result = flow %v, value %v, error %v; want zero body executions", result.Flow, result.Val, result.Error)
	}
}

func TestComputedPropertyAssignmentEvaluatesTargetBeforeValue(t *testing.T) {
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagProgrammer)
	root.SetProperty("first", dbstore.NewProperty(types.NewStr("initial"), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	root.SetProperty("second", dbstore.NewProperty(types.NewStr("unchanged"), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("store.Add failed: %v", err)
	}

	result := runBytecodeProgram(t, `name = "first"; #0.(name) = (name = "second"); return {#0.first, #0.second, name};`, store, nil)
	if result.Flow != types.FlowReturn {
		t.Fatalf("assignment flow = %v error = %v value = %v, want return", result.Flow, result.Error, result.Val)
	}
	if got := result.Val.String(); got != `{"second", "unchanged", "second"}` {
		t.Fatalf("assignment result = %s, want target evaluated before value", got)
	}
}

func TestComputedVerbCallEvaluatesNameBeforeArguments(t *testing.T) {
	store := newBytecodeVerbStore()
	if _, errCode := store.AddVerb(0, dbstore.NewVerb([]string{"target"}, 0,
		dbstore.VerbRead|dbstore.VerbWrite|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"return args[1];"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	result := runBytecodeProgram(t, `name = "target"; result = #0:(name)((name = "missing")); return {result, name};`, store, nil)
	if result.Flow != types.FlowReturn {
		t.Fatalf("call flow = %v error = %v value = %v, want return", result.Flow, result.Error, result.Val)
	}
	if got := result.Val.String(); got != `{"missing", "missing"}` {
		t.Fatalf("call result = %s, want name evaluated before arguments", got)
	}
}

func TestDynamicBuiltinNamesFoldASCII(t *testing.T) {
	store := newBytecodeVerbStore()
	ctx := task.NewContext()
	ctx.Programmer = 0
	result := runBytecodeProgram(t, `
		return {
		    `+"`"+`function_info("TOSTR") ! ANY',
		    `+"`"+`call_function("TOSTR", 42) ! ANY',
		    `+"`"+`call_function("Max_Object") ! ANY',
		    `+"`"+`call_function("CALL_FUNCTION", "EVAL", "return 73;") ! ANY',
		    `+"`"+`function_info("ticKs_left") ! ANY',
		    `+"`"+`call_function("ticKs_left") ! ANY',
		    `+"`"+`call_function("LENGTH", 42) ! ANY',
		    `+"`"+`call_function("LENGTH") ! ANY'
		};`, store, ctx)
	const want = `{{"tostr", 0, -1, {}}, "42", #0, {1, 73}, E_INVARG, E_INVARG, E_TYPE, E_ARGS}`
	if result.Flow != types.FlowReturn || result.Val.String() != want {
		t.Fatalf("dynamic builtin results = %v, want %s", result, want)
	}
}

func TestCallFunctionCallersReportsLiveSourceLine(t *testing.T) {
	for _, tc := range []struct{ name, expression string }{
		{"direct", "callers(1)"},
		{"dynamic", `call_function("callers", 1)`},
		{"nested dynamic", `call_function("call_function", "callers", 1)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newBytecodeVerbStore()
			code := []string{"frame = " + tc.expression + "[1];", "return {frame[1], frame[2], frame[6]};"}
			perms := dbstore.VerbRead | dbstore.VerbExecute
			if _, errCode := store.AddVerb(0, dbstore.NewVerb([]string{"line_reader"}, 0, perms, dbstore.VerbArgs{}, code)); errCode != types.E_NONE {
				t.Fatalf("add line_reader: %s", errCode)
			}

			registry := BuildVMRegistry()
			driverCode := []string{"x = 1;", "x = x + 1;", "return this:line_reader();"}
			prog, diagnostics := registry.Compiler().CompileMOO(driverCode)
			if len(diagnostics) > 0 {
				t.Fatalf("compile line_driver: %v", diagnostics)
			}
			machine := NewVM(store, newTestSession(registry))
			machine.Context = task.NewContext()
			machine.Task = task.NewState(1, 0, machine.Context.TicksRemaining, 1)
			// A top-level verb has a root task activation before its VM runs.
			machine.Task.PushFrame(types.ActivationFrame{This: 0, ThisValue: types.NewObj(0), Verb: "line_driver", LineNumber: 1})
			result := machine.RunWithVerbContext(prog, 0, 0, types.ObjNothing, "line_driver", 0, nil)
			requireList(t, result,
				types.NewObj(0), types.NewStr("line_driver"), types.NewInt(3))
		})
	}
}

func TestWaifIndexOperationsDispatchToClassHandlers(t *testing.T) {
	store := newBytecodeVerbStore()
	if errCode := store.DirectTxn().SetObjectFlag(0, dbstore.FlagWizard, true); errCode != types.E_NONE {
		t.Fatalf("SetObjectFlag wizard failed: %v", errCode)
	}
	class := dbstore.NewObjectBuilder(1)
	class.SetOwner(0)
	class.SetParents([]types.ObjID{0})
	class.SetFlags(dbstore.FlagRead | dbstore.FlagWrite)
	if err := store.Add(class.Build()); err != nil {
		t.Fatalf("store.Add class failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "waif", dbstore.NewProperty(types.NewWaif(1, 0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty waif failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(1, ":last_key", dbstore.NewProperty(types.NewStr(""), 0, 0, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty last_key failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(1, ":last_value", dbstore.NewProperty(types.NewInt(0), 0, 0, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty last_value failed: %v", errCode)
	}
	execPerms := dbstore.VerbRead | dbstore.VerbWrite | dbstore.VerbExecute
	if _, errCode := store.AddVerb(1, dbstore.NewVerb([]string{":_set_index"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{
			"this.last_key = args[1];",
			"this.last_value = args[2];",
			"return this;",
		})); errCode != types.E_NONE {
		t.Fatalf("AddVerb _set_index failed: %v", errCode)
	}
	if _, errCode := store.AddVerb(1, dbstore.NewVerb([]string{":_index"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{
			"return {args[1], this.last_key, this.last_value, typeof(this) == WAIF};",
		})); errCode != types.E_NONE {
		t.Fatalf("AddVerb _index failed: %v", errCode)
	}

	result := runBytecodeProgram(t, `w = #0.waif; w["answer"] = 42; return w["answer"];`, store, nil)
	requireList(t, result,
		types.NewStr("answer"),
		types.NewStr("answer"),
		types.NewInt(42),
		types.NewInt(1),
	)
}

func TestWaifIndexWithoutHandlerReturnsTypeError(t *testing.T) {
	store := newBytecodeVerbStore()
	if errCode := store.DirectTxn().SetObjectFlag(0, dbstore.FlagWizard, true); errCode != types.E_NONE {
		t.Fatalf("SetObjectFlag wizard failed: %v", errCode)
	}
	class := dbstore.NewObjectBuilder(1)
	class.SetOwner(0)
	class.SetParents([]types.ObjID{0})
	class.SetFlags(dbstore.FlagRead | dbstore.FlagWrite)
	if err := store.Add(class.Build()); err != nil {
		t.Fatalf("store.Add class failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "waif", dbstore.NewProperty(types.NewWaif(1, 0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty waif failed: %v", errCode)
	}

	result := runBytecodeProgram(t, `return #0.waif["missing"];`, store, nil)
	requireError(t, result, types.E_TYPE)
}

func TestNonwizardOwnedWaifClassCannotDispatchIndex(t *testing.T) {
	store := newBytecodeVerbStore()
	class := dbstore.NewObjectBuilder(1)
	class.SetOwner(0)
	class.SetParents([]types.ObjID{0})
	class.SetFlags(dbstore.FlagRead | dbstore.FlagWrite)
	if err := store.Add(class.Build()); err != nil {
		t.Fatalf("store.Add class failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "waif", dbstore.NewProperty(types.NewWaif(1, 0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty waif failed: %v", errCode)
	}
	execPerms := dbstore.VerbRead | dbstore.VerbWrite | dbstore.VerbExecute
	if _, errCode := store.AddVerb(1, dbstore.NewVerb([]string{":_index"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{"return args[1];"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb _index failed: %v", errCode)
	}

	result := runBytecodeProgram(t, `return #0.waif["key"];`, store, nil)
	requireError(t, result, types.E_TYPE)
}

func TestListAppendOpcodeUsesPendingListValueByteLimit(t *testing.T) {
	ctx := task.NewContext()
	resultList := types.NewList([]types.Value{types.NewInt(1), types.NewInt(2)})
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  types.ValueBytes(resultList) - 1,
			MaxConcatCatchable: true,
		},
	}}

	result := runBytecodeProgram(t, `x = {1}; return {@x, 2};`, nil, ctx)
	requireError(t, result, types.E_QUOTA)
}

// Toast 2.8.1 (6505a7f, execute.cc OP_ADD) raises E_QUOTA when the list +
// result's value_bytes exceeds max_list_value_bytes; a result of exactly the
// limit is allowed, unlike the builtins' exclusive check.
func TestListAddUsesInclusiveListValueByteLimit(t *testing.T) {
	size := types.ValueBytes(types.NewList([]types.Value{types.NewInt(1), types.NewInt(2)}))
	for _, source := range []string{`x = {1}; return x + {2};`, `x = {1}; return x + 2;`} {
		for _, limit := range []int{size - 1, size} {
			ctx := task.NewContext()
			ctx.PendingEffects = []task.PendingEffect{{
				Kind:          task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{MaxListValueBytes: limit, MaxConcatCatchable: true},
			}}
			result := runBytecodeProgram(t, source, nil, ctx)
			if limit < size {
				requireError(t, result, types.E_QUOTA)
			} else if result.Flow != types.FlowReturn || result.Val.String() != `{1, 2}` {
				t.Fatalf("%s with byte limit %d = %+v, want {1, 2}", source, limit, result)
			}
		}
	}
}

// OP_LIST_RANGE remains executable in persisted bytecode, although MOO source
// has no list-range production. Exercise the opcode without invalid source.
func runListRangeBytecode(start, end int64, ctx *task.Context) types.Result {
	program := &bytecode.Program{
		Constants: []types.Value{types.NewInt(start), types.NewInt(end)},
		Code: []byte{
			byte(bytecode.OP_PUSH), 0, byte(bytecode.OP_PUSH), 1,
			byte(bytecode.OP_LIST_RANGE), byte(bytecode.OP_RETURN),
		},
	}
	return runCompiledBytecodeProgram(program, BuildVMRegistry(), nil, ctx)
}

func TestListRangeChecksQuotaBeforeAllocation(t *testing.T) {
	for _, bounds := range [][2]int64{
		{35 << 35, 35},
		{35, 35 << 35},
		{math.MinInt64, math.MaxInt64},
		{math.MaxInt64, math.MinInt64},
	} {
		ctx := task.NewContext()
		ctx.PendingEffects = []task.PendingEffect{{
			Kind: task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{
				MaxListValueBytes:  1021,
				MaxConcatCatchable: true,
			},
		}}
		requireError(t, runListRangeBytecode(bounds[0], bounds[1], ctx), types.E_QUOTA)
	}
}

func TestListRangeUsesInclusivePendingQuota(t *testing.T) {
	for _, limit := range []int{31, 63, 64, 65} {
		ctx := task.NewContext()
		ctx.PendingEffects = []task.PendingEffect{{
			Kind:          task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{MaxListValueBytes: limit, MaxConcatCatchable: true},
		}}
		result := runListRangeBytecode(1, 2, ctx)
		if limit < 64 {
			requireError(t, result, types.E_QUOTA)
		} else if result.Flow != types.FlowReturn || result.Val.String() != `{1, 2}` {
			t.Fatalf("range with byte limit %d = %+v, want {1, 2}", limit, result)
		}
	}
}

func TestListRangeUncatchableQuotaAbortsForSeconds(t *testing.T) {
	ctx := task.NewContext()
	ctx.PendingEffects = []task.PendingEffect{{
		Kind:          task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{MaxListValueBytes: 63},
	}}
	result := runListRangeBytecode(1, 2, ctx)
	if result.Flow != types.FlowException || result.Error != types.E_MAXREC || result.Reason != types.ExceptionReasonSecondsBudget {
		t.Fatalf("range over uncatchable quota = %+v, want seconds-budget abort", result)
	}
}

func TestListRangeTerminatesAtIntegerEndpoints(t *testing.T) {
	for bounds, want := range map[[2]int64]string{
		{math.MaxInt64 - 1, math.MaxInt64}: `{9223372036854775806, 9223372036854775807}`,
		{math.MinInt64 + 1, math.MinInt64}: `{-9223372036854775807, -9223372036854775808}`,
	} {
		result := runListRangeBytecode(bounds[0], bounds[1], nil)
		if result.Flow != types.FlowReturn || result.Val.String() != want {
			t.Fatalf("%v = %+v, want %s", bounds, result, want)
		}
	}
}

// Toast OP_INDEXSET checks a map against max_map_value_bytes, not the list limit.
func TestMapIndexAssignmentUsesPendingMapValueByteLimit(t *testing.T) {
	ctx := task.NewContext()
	resultMap := types.NewMap([][2]types.Value{{types.NewInt(1), types.NewInt(1)}})
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  types.ValueBytes(resultMap) + 1,
			MaxMapValueBytes:   types.ValueBytes(resultMap) - 1,
			MaxConcatCatchable: true,
		},
	}}

	result := runBytecodeProgram(t, `x = []; x[1] = 1; return x;`, nil, ctx)
	requireError(t, result, types.E_QUOTA)
}

func TestMapLiteralUsesPendingMapValueByteLimit(t *testing.T) {
	// The 32-byte map base, 24-byte node, and two 16-byte integers total 88.
	for _, tt := range []struct {
		name  string
		limit int
	}{
		{name: "below exact size", limit: 87},
		{name: "at exact size", limit: 88},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := task.NewContext()
			ctx.PendingEffects = []task.PendingEffect{{
				Kind: task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{
					MaxMapValueBytes:   tt.limit,
					MaxConcatCatchable: true,
				},
			}}
			result := runBytecodeProgram(t, `return [1 -> 1];`, nil, ctx)
			if tt.limit == 87 {
				requireError(t, result, types.E_QUOTA)
			} else if result.Flow != types.FlowReturn || result.Val.String() != "[1 -> 1]" {
				t.Fatalf("result = %+v, want [1 -> 1]", result)
			}
		})
	}
}

// Toast EOP_RANGESET checks a map against max_map_value_bytes, not the list limit.
func TestMapRangeAssignmentUsesPendingMapValueByteLimit(t *testing.T) {
	ctx := task.NewContext()
	initialMap := types.NewMap([][2]types.Value{{types.NewInt(1), types.NewInt(0)}})
	resultMap := types.NewMap([][2]types.Value{{types.NewInt(1), types.NewInt(1)}})
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  types.ValueBytes(resultMap) + 1,
			MaxMapValueBytes:   types.ValueBytes(resultMap) - 1,
			MaxConcatCatchable: true,
		},
	}}

	machine := NewVM(nil, newTestSession(BuildVMRegistry()))
	machine.Context = ctx
	machine.pushFrame(&StackFrame{
		Program: &bytecode.Program{Code: []byte{0}},
		Locals:  []types.Value{initialMap},
	})
	machine.Push(resultMap)
	machine.Push(types.NewInt(1))
	machine.Push(types.NewInt(1))

	if err := machine.executeRangeSet(); err == nil || err.Error() != "E_QUOTA: map too large" {
		t.Fatalf("map range assignment error = %v, want E_QUOTA", err)
	}
}

func TestRangeAssignmentAllowsEndPastCollectionLength(t *testing.T) {
	tests := []struct {
		name string
		code string
		want string
	}{
		{"list from first", `value = {1, 2, 3}; value[1..5] = {9}; return value;`, `{9}`},
		{"list from middle", `value = {1, 2, 3}; value[2..5] = {9}; return value;`, `{1, 9}`},
		{"string from first", `value = "abc"; value[1..5] = "X"; return value;`, `"X"`},
		{"string from middle", `value = "abc"; value[2..5] = "X"; return value;`, `"aX"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := runBytecodeProgram(t, test.code, nil, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != test.want {
				t.Fatalf("range assignment result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}

// Toast raises E_RANGE for a list or string range assignment only when
// from > length + 1 or to < 0 (execute.cc EOP_RANGESET); a start below 1
// keeps no prefix (list.cc listrangeset, strrangeset).
func TestRangeAssignmentAcceptsStartBelowOne(t *testing.T) {
	tests := []struct {
		name string
		code string
		want string
	}{
		{"list start zero", `l = {1, 2}; l[0..1] = {9}; return l;`, `{9, 2}`},
		{"list start negative", `l = {1, 2}; l[-1..1] = {9}; return l;`, `{9, 2}`},
		{"list start zero end zero", `l = {1, 2}; l[0..0] = {9}; return l;`, `{9, 1, 2}`},
		{"list start negative end zero", `l = {1, 2}; l[-1..0] = {9}; return l;`, `{9, 1, 2}`},
		{"list start zero end past length", `l = {1, 2}; l[0..5] = {9}; return l;`, `{9}`},
		{"list start length plus one", `l = {1, 2}; l[3..2] = {9}; return l;`, `{1, 2, 9}`},
		{"list nested start zero", `l = {{1, 2}, "ab"}; l[1][0..1] = {9}; return l;`, `{{9, 2}, "ab"}`},
		{"string start zero", `s = "ab"; s[0..1] = "z"; return s;`, `"zb"`},
		{"string start negative", `s = "ab"; s[-1..1] = "z"; return s;`, `"zb"`},
		{"string start zero end zero", `s = "ab"; s[0..0] = "z"; return s;`, `"zab"`},
		{"string start negative end zero", `s = "ab"; s[-1..0] = "z"; return s;`, `"zab"`},
		{"string start zero end past length", `s = "ab"; s[0..5] = "z"; return s;`, `"z"`},
		{"string start length plus one", `s = "ab"; s[3..2] = "z"; return s;`, `"abz"`},
		{"string multibyte start negative", `s = "éb"; s[-1..1] = "z"; return s;`, `"zb"`},
		{"string start min int", `s = "abcdef"; s[-9223372036854775807 - 1..2] = "X"; return s;`, `"Xcdef"`},
		{"string multibyte start min int", `s = "éb"; s[-9223372036854775807 - 1..1] = "z"; return s;`, `"zb"`},
		{"list start min int", `l = {1, 2, 3}; l[-9223372036854775807 - 1..1] = {9}; return l;`, `{9, 2, 3}`},
		{"string nested start zero", `l = {{1, 2}, "ab"}; l[2][0..1] = "z"; return l;`, `{{1, 2}, "zb"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := runBytecodeProgram(t, test.code, nil, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != test.want {
				t.Fatalf("range assignment result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}

func TestRangeAssignmentRejectsNegativeEndOrStartPastAppendPosition(t *testing.T) {
	tests := []struct {
		name string
		code string
	}{
		{"list start negative end negative", `l = {1, 2}; l[-1..-1] = {9};`},
		{"list end negative", `l = {1, 2}; l[1..-1] = {9};`},
		{"list start length plus two", `l = {1, 2}; l[4..3] = {9};`},
		{"list nested end negative", `l = {{1, 2}, "ab"}; l[1][-1..-1] = {9};`},
		{"string start negative end negative", `s = "ab"; s[-1..-1] = "z";`},
		{"string end negative", `s = "ab"; s[1..-1] = "z";`},
		{"string start length plus two", `s = "ab"; s[4..3] = "z";`},
		{"string nested end negative", `l = {{1, 2}, "ab"}; l[2][-1..-1] = "z";`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requireError(t, runBytecodeProgram(t, test.code, nil, nil), types.E_RANGE)
		})
	}
}

func TestRangeAssignmentRejectsStartPastCollectionAppendPosition(t *testing.T) {
	tests := []struct {
		name string
		code string
	}{
		{"list", `value = {1, 2, 3}; value[5..1] = {9}; return value;`},
		{"string", `value = "abc"; value[5..1] = "X"; return value;`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requireError(t, runBytecodeProgram(t, test.code, nil, nil), types.E_RANGE)
		})
	}
}

func TestCaughtErrorDiscardsPartialExpressionOperands(t *testing.T) {
	code := `return {` +
		"`max(1, @5) ! E_TYPE => 11'," +
		"`#0.(max(@5)) ! E_TYPE => 22'," +
		"{1, @`max(@5) ! E_TYPE => {2, 3}', 4}" +
		`};`
	result := runBytecodeProgram(t, code, nil, nil)
	if result.Flow != types.FlowReturn {
		t.Fatalf("guarded expression flow = %v error = %v value = %v, want return", result.Flow, result.Error, result.Val)
	}
	if got := result.Val.String(); got != `{11, 22, {1, 2, 3, 4}}` {
		t.Fatalf("guarded expression result = %s, want partial operands discarded", got)
	}
}

func requireInt(t *testing.T, result types.Result, want int64) {
	t.Helper()
	if result.Flow != types.FlowReturn && result.Flow != types.FlowNormal {
		t.Fatalf("flow = %v, want value %d (error %s, val %v)", result.Flow, want, result.Error, result.Val)
	}
	if result.Val.Type() != types.TYPE_INT {
		t.Fatalf("value = %v, want int %d", result.Val, want)
	}
	if result.Val.Int() != want {
		t.Fatalf("value = %d, want %d", result.Val.Int(), want)
	}
}

func requireString(t *testing.T, result types.Result, want string) {
	t.Helper()
	if result.Flow != types.FlowReturn && result.Flow != types.FlowNormal {
		t.Fatalf("flow = %v, want string %q (error %s, val %v)", result.Flow, want, result.Error, result.Val)
	}
	if result.Val.Type() != types.TYPE_STR {
		t.Fatalf("value = %v, want string %q", result.Val, want)
	}
	if result.Val.Str() != want {
		t.Fatalf("value = %q, want %q", result.Val.Str(), want)
	}
}

func requireError(t *testing.T, result types.Result, want types.ErrorCode) {
	t.Helper()
	if result.Flow != types.FlowException {
		t.Fatalf("flow = %v, want exception %s with val %v", result.Flow, want, result.Val)
	}
	if result.Error != want {
		t.Fatalf("error = %s, want %s", result.Error, want)
	}
}

func requireList(t *testing.T, result types.Result, want ...types.Value) {
	t.Helper()
	if result.Flow != types.FlowReturn && result.Flow != types.FlowNormal {
		t.Fatalf("flow = %v, want list (error %s, val %v)", result.Flow, result.Error, result.Val)
	}
	if result.Val.Type() != types.TYPE_LIST {
		t.Fatalf("value = %v, want list", result.Val)
	}
	got := result.Val
	if got.Len() != len(want) {
		t.Fatalf("list length = %d, want %d: %v", got.Len(), len(want), got)
	}
	for i, wantVal := range want {
		gotVal := got.Get(i + 1)
		if gotVal.Type() != wantVal.Type() || !gotVal.Equal(wantVal) {
			t.Fatalf("list[%d] = %v (%T), want %v (%T)", i+1, gotVal, gotVal, wantVal, wantVal)
		}
	}
}

func TestBytecodeExpressionBasics(t *testing.T) {
	cases := map[string]int64{
		"1 + 2 * 3":         7,
		"{10, 20}[2]":       20,
		"length(\"hello\")": 5,
		"#123 == #123":      1,
	}
	for expr, want := range cases {
		t.Run(expr, func(t *testing.T) {
			requireInt(t, runBytecodeExpr(t, expr), want)
		})
	}
}

func TestBytecodeErrorOrderingComparisons(t *testing.T) {
	cases := map[string]int64{
		"E_NONE < E_TYPE":   1,
		"E_TYPE < E_NONE":   0,
		"E_NONE <= E_NONE":  1,
		"E_PERM > E_TYPE":   1,
		"E_PERM >= E_PERM":  1,
		"E_DIV < E_PERM":    1,
		"E_RANGE < E_PERM":  0,
		"E_QUOTA > E_RANGE": 1,
	}
	for expr, want := range cases {
		t.Run(expr, func(t *testing.T) {
			requireInt(t, runBytecodeExpr(t, expr), want)
		})
	}

	requireError(t, runBytecodeExpr(t, "E_NONE < 1"), types.E_TYPE)
}

func TestBytecodeStringOrderingIsCaseInsensitive(t *testing.T) {
	cases := map[string]int64{
		`"a" < "B"`:             1,
		`"B" < "a"`:             0,
		`"a" <= "A"`:            1,
		`"a" > "B"`:             0,
		`"abc" < "ABD"`:         1,
		`"Zebra" < "apple"`:     0,
		`"hello" <= "HELLO"`:    1,
		`"hello" > "HELLO"`:     0,
		`"a" == "A"`:            1,
		`equal("a", "A")`:       0,
		`strcmp("a", "A") != 0`: 1,
	}
	for expr, want := range cases {
		t.Run(expr, func(t *testing.T) {
			requireInt(t, runBytecodeExpr(t, expr), want)
		})
	}
}

func TestBytecodeFloatOverflowRaisesEFloat(t *testing.T) {
	exprs := []string{
		"1.0e308 * 10.0",
		"1.0e200 * 1.0e200",
		"1.0e308 + 1.0e308",
		"-1.0e308 - 1.0e308",
		"floor(1.0e308 * 10.0)",
	}
	for _, expr := range exprs {
		t.Run(expr, func(t *testing.T) {
			requireError(t, runBytecodeExpr(t, expr), types.E_FLOAT)
		})
	}
}

// Toast's do_power raises E_FLOAT when pow() sets errno, which libm does when a
// nonzero base underflows to zero. Subnormal results and a zero base do not.
func TestBytecodeFloatPowUnderflowRaisesEFloat(t *testing.T) {
	exprs := []string{
		"2.0 ^ -2000",
		"2.0 ^ -1075",
		"0.5 ^ 2000",
		"(-2.0) ^ -2001",
		"1.0e-300 ^ 1.5",
		"0.1 ^ 324",
		"1425^5%-84264%492.425^2.24455^2.244^42.455^-242616",
	}
	for _, expr := range exprs {
		t.Run(expr, func(t *testing.T) {
			requireError(t, runBytecodeExpr(t, expr), types.E_FLOAT)
		})
	}
	values := map[string]float64{
		"2.0 ^ -1074": math.SmallestNonzeroFloat64,
		"0.5 ^ 1074":  math.SmallestNonzeroFloat64,
		"0.0 ^ 2.0":   0,
	}
	for expr, want := range values {
		t.Run(expr, func(t *testing.T) {
			result := runBytecodeExpr(t, expr)
			if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_FLOAT || result.Val.Float() != want {
				t.Fatalf("%s: got flow=%v error=%v val=%v, want %v", expr, result.Flow, result.Error, result.Val, want)
			}
		})
	}
}

func TestBytecodeIntegerLiteralOverflowWraps(t *testing.T) {
	cases := map[string]int64{
		"9223372036854775808":  -9223372036854775807 - 1,
		"18446744073709551616": 0,
		"18446744073709551615": -1,
		"10000000000000000000": -8446744073709551616,
		"99999999999999999999": 7766279631452241919,
	}
	for expr, want := range cases {
		t.Run(expr, func(t *testing.T) {
			requireInt(t, runBytecodeExpr(t, expr), want)
		})
	}

	requireInt(t, runBytecodeExpr(t, "-9223372036854775808 == 9223372036854775807 + 1"), 1)
}

func TestBytecodeFloatFormattingUsesToastPrecision(t *testing.T) {
	cases := map[string]string{
		"tostr(sqrt(2.0))":          "1.4142135623731",
		"tostr(1.0 / 3.0)":          "0.333333333333333",
		"tostr(10.0 / 3.0)":         "3.33333333333333",
		"tostr(0.1 + 0.2)":          "0.3",
		"tostr(exp(1.0))":           "2.71828182845905",
		"tostr(123456789012345.0)":  "123456789012345.0",
		"tostr(1234567890123456.0)": "1.23456789012346e+15",
		"tostr(1.0e10)":             "10000000000.0",
		"toliteral(1.0 / 3.0)":      "0.333333333333333",
	}
	for expr, want := range cases {
		t.Run(expr, func(t *testing.T) {
			requireString(t, runBytecodeExpr(t, expr), want)
		})
	}
}

func TestBytecodeScatterAssignment(t *testing.T) {
	cases := map[string][]types.Value{
		"optional_default": {
			types.NewInt(5),
		},
		"optional_keeps_existing": {types.NewInt(42)},
		"optional_and_rest":       {types.NewStr("hello"), types.NewList([]types.Value{})},
	}
	programs := map[string]string{
		"optional_default":        `{a, ?b = 5} = {1}; return {b};`,
		"optional_keeps_existing": `b = 42; {a, ?b} = {1}; return {b};`,
		"optional_and_rest":       `b = "hello"; {a, ?b, @rest} = {1}; return {b, rest};`,
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			requireList(t, runBytecodeProgram(t, programs[name], nil, nil), want...)
		})
	}

	t.Run("optional_without_existing_value", func(t *testing.T) {
		requireError(t, runBytecodeProgram(t, `{a, ?b} = {1}; return b;`, nil, nil), types.E_VARNF)
	})
}

// Toast's EOP_SCATTER (execute.cc) binds every target an element reaches in
// one instruction, before any default expression runs, and gives the elements
// beyond the required ones to the optional targets from the left. Barn bound
// targets one by one around the defaults, those after @rest first: a default
// read a later target's old value, and an optional target after @rest took an
// element before one in front of it.
func TestBytecodeScatterBindsEveryTargetBeforeDefaults(t *testing.T) {
	cases := []struct{ source, want string }{
		{`c = 5; {a, ?b = c, @c} = {1}; return {a, b, c};`, "{1, {}, {}}"},
		{`d = 7; {a, ?b = d, c, d} = {1, 2, 3}; return {a, b, c, d};`, "{1, 3, 2, 3}"},
		{`a = 0; b = 0; {?a, @r, ?b} = {1}; return {a, r, b};`, "{1, {}, 0}"},
		{`a = 0; b = 0; c = 0; {?a, ?b, @r, ?c} = {1, 2}; return {a, b, r, c};`, "{1, 2, {}, 0}"},
		{`{?a = 1, ?b = a + 1, ?c = b + 1} = {5}; return {a, b, c};`, "{5, 6, 7}"},
		{`{a, ?b = 8, @r, ?c = 9, d} = {1, 2, 3, 4, 5, 6}; return {a, b, r, c, d};`, "{1, 2, {3, 4}, 5, 6}"},
		{`{a, ?b = 8, @r, ?c = 9, d} = {1, 2, 3}; return {a, b, r, c, d};`, "{1, 2, {}, 9, 3}"},
		{`{a, ?b = 8, @r, ?c = 9, d} = {1, 2}; return {a, b, r, c, d};`, "{1, 8, {}, 9, 2}"},
		{`{@r, a} = {1, 2, 3}; return {r, a};`, "{{1, 2}, 3}"},
		{`return {a, ?b = ({c, ?d = 4} = {3})[1], @r} = {1};`, "{1}"},
	}
	for _, tc := range cases {
		if got := runBytecodeProgram(t, tc.source, nil, nil); got.Flow != types.FlowReturn || got.Val.String() != tc.want {
			t.Errorf("%s: flow %v value %v, want %s", tc.source, got.Flow, got.Val, tc.want)
		}
	}
}

func TestBytecodeScatterAt255Targets(t *testing.T) {
	const targetCount = 255
	targets := make([]string, targetCount)
	values := make([]string, targetCount+1)
	for i := range targets {
		targets[i] = "a" + strconv.Itoa(i+1)
	}
	for i := range values {
		values[i] = strconv.Itoa(i + 1)
	}
	withoutRest := "{" + strings.Join(targets, ",") + "}"
	targets[targetCount-1] = "@tail"
	withRest := "{" + strings.Join(targets, ",") + "}"

	// Stock Toast accepts excess input without a rest target at exactly 255
	// targets. Its one-byte absent-rest operand wraps to zero, bypassing the
	// excess-argument check, while the binding loop still starts at position one.
	cases := []struct {
		name, lhs, last, want string
		rhsLength             int
	}{
		{"no_rest_exact", withoutRest, "a255", "{1, 254, 255}", targetCount},
		{"no_rest_excess", withoutRest, "a255", "{1, 254, 255}", targetCount + 1},
		{"rest_exact", withRest, "tail", "{1, 254, {255}}", targetCount},
		{"rest_excess", withRest, "tail", "{1, 254, {255, 256}}", targetCount + 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := tc.lhs + " = {" + strings.Join(values[:tc.rhsLength], ",") + "}; return {a1, a254, " + tc.last + "};"
			if got := runBytecodeProgram(t, source, nil, nil); got.Flow != types.FlowReturn || got.Val.String() != tc.want {
				t.Errorf("flow %v value %v, want return value %s", got.Flow, got.Val, tc.want)
			}
		})
	}
}

func newBytecodeVerbStore() *dbstore.Store {
	store := dbstore.NewStore()
	rootBuilder := dbstore.NewObjectBuilder(0)
	rootBuilder.SetOwner(0)
	rootBuilder.SetName("Root")
	rootBuilder.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagProgrammer)
	store.Add(rootBuilder.Build())

	execPerms := dbstore.VerbRead | dbstore.VerbWrite | dbstore.VerbExecute
	debugPerms := execPerms | dbstore.VerbDebug
	store.AddVerb(0, dbstore.NewVerb([]string{"test_return"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{"return 42;"}))
	store.AddVerb(0, dbstore.NewVerb([]string{"test_throw"}, 0,
		debugPerms, dbstore.VerbArgs{}, []string{"return 1 / 0;"}))
	store.AddVerb(0, dbstore.NewVerb([]string{"test_chain_b"}, 0,
		debugPerms, dbstore.VerbArgs{}, []string{"return this:test_chain_c();"}))
	store.AddVerb(0, dbstore.NewVerb([]string{"test_chain_c"}, 0,
		debugPerms, dbstore.VerbArgs{}, []string{"return 1 / 0;"}))
	store.AddVerb(0, dbstore.NewVerb([]string{"test_no_exec"}, 0,
		dbstore.VerbRead|dbstore.VerbWrite, dbstore.VerbArgs{}, []string{"return 1;"}))
	return store
}

func TestBytecodeVerbCallExceptions(t *testing.T) {
	store := newBytecodeVerbStore()
	requireError(t, runBytecodeProgram(t, `return #0:test_throw();`, store, nil), types.E_DIV)

	caught := `
		try
			return #0:test_throw();
		except (E_DIV)
			return "caught";
		endtry`
	requireString(t, runBytecodeProgram(t, caught, store, nil), "caught")

	deepCaught := `
		try
			return #0:test_chain_b();
		except (E_DIV)
			return "caught from C";
		endtry`
	requireString(t, runBytecodeProgram(t, deepCaught, store, nil), "caught from C")

	noExecCaught := `
		try
			return #0:test_no_exec();
		except (E_VERBNF)
			return "no such verb";
		endtry`
	requireString(t, runBytecodeProgram(t, noExecCaught, store, nil), "no such verb")
}

func TestRejectedVerbCallDoesNotLeakTaskActivationFrame(t *testing.T) {
	store := newBytecodeVerbStore()
	registry := BuildVMRegistry()
	program, diagnostics := registry.Compiler().CompileMOO([]string{`
		try
			#0:test_return();
		except (E_MAXREC)
			return "caught";
		endtry
	`})
	if len(diagnostics) != 0 {
		t.Fatalf("compile failed: %v", diagnostics)
	}

	taskValue := task.NewState(1, 0, 30_000, 1)
	machine := NewVM(store, newTestSession(registry))
	machine.MaxStackDepth = 1
	machine.Context = task.NewContext()
	machine.Context.ThisObj = 7
	machine.Context.Programmer = 7
	machine.Context.ThreadMode = false
	machine.Task = taskValue

	result := machine.Run(program)
	if result.Flow != types.FlowReturn || result.Val.String() != `"caught"` {
		t.Fatalf("result = flow %v, value %v, error %v; want caught E_MAXREC", result.Flow, result.Val, result.Error)
	}
	if got := len(taskValue.CallStack); got != 0 {
		t.Fatalf("task activation frames after rejected call = %d, want 0", got)
	}
	// Toast's call_verb2 refuses the call before it changes any VM state, so
	// the catching activation keeps its own this, permissions, and thread mode.
	ctx := machine.Context
	if ctx.ThisObj != 7 || ctx.Programmer != 7 || ctx.IsWizard() || ctx.ThreadMode {
		t.Fatalf("context after rejected call = this %v programmer %v wizard %v thread mode %v; want #7, #7, false, false",
			ctx.ThisObj, ctx.Programmer, ctx.IsWizard(), ctx.ThreadMode)
	}
}

func TestPassWithNoParentRaisesInvind(t *testing.T) {
	store := newBytecodeVerbStore()
	obj, errCode := store.DirectTxn().CreateObject(nil, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if _, errCode := store.AddVerb(obj, dbstore.NewVerb([]string{"foo"}, 0,
		dbstore.VerbRead|dbstore.VerbWrite|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"return pass();"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	result := runBytecodeProgram(t, "return `#1:foo() ! ANY';", store, nil)
	if result.Flow != types.FlowReturn && result.Flow != types.FlowNormal {
		t.Fatalf("flow = %v error = %v val = %v, want caught error value", result.Flow, result.Error, result.Val)
	}
	if result.Val.Type() != types.TYPE_ERR {
		t.Fatalf("value = %T %v, want ErrValue", result.Val, result.Val)
	}
	if result.Val.Code() != types.E_INVIND {
		t.Fatalf("caught error = %v, want E_INVIND", result.Val.Code())
	}
}

func TestPassSetsCallerToDelegatingReceiver(t *testing.T) {
	store := newBytecodeVerbStore()
	for id, parent := range map[types.ObjID]types.ObjID{1: 0, 2: 1, 3: 2} {
		builder := dbstore.NewObjectBuilder(id)
		builder.SetOwner(0)
		builder.SetName("pass test object")
		builder.SetFlags(dbstore.FlagRead | dbstore.FlagWrite)
		builder.SetParents([]types.ObjID{parent})
		if err := store.Add(builder.Build()); err != nil {
			t.Fatalf("add object #%d: %v", id, err)
		}
	}

	execPerms := dbstore.VerbRead | dbstore.VerbWrite | dbstore.VerbExecute | dbstore.VerbDebug
	if _, errCode := store.AddVerb(1, dbstore.NewVerb([]string{"pass_caller"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{"return caller;"})); errCode != types.E_NONE {
		t.Fatalf("add pass target: %s", errCode)
	}
	if _, errCode := store.AddVerb(2, dbstore.NewVerb([]string{"pass_caller"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{"return pass();"})); errCode != types.E_NONE {
		t.Fatalf("add pass source: %s", errCode)
	}

	verb, defObjID, err := store.DirectTxn().FindVerb(3, "pass_caller")
	if err != nil {
		t.Fatalf("find inherited verb: %v", err)
	}
	registry := BuildVMRegistry()
	prog, diagnostics := registry.Compiler().CompileMOO(verb.Code)
	if len(diagnostics) != 0 {
		t.Fatalf("compile inherited verb: %v", diagnostics)
	}
	machine := NewVM(store, newTestSession(registry))
	machine.Context = task.NewContext()
	result := machine.RunWithVerbContext(prog, 3, 3, 0, "pass_caller", defObjID, nil)
	if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_OBJ || result.Val.Obj() != 3 {
		t.Fatalf("pass target caller = %v, want delegating receiver #3", result.Val)
	}
}

func TestBytecodeAnonymousNestedThisCallPreservesCallerIdentity(t *testing.T) {
	store := newBytecodeVerbStore()
	anon := dbstore.NewObjectBuilder(1)
	anon.SetOwner(0)
	anon.SetFlags(dbstore.FlagRead | dbstore.FlagAnonymous)
	anon.SetAnonymous(true)
	anon.SetParents([]types.ObjID{0})
	if err := store.Add(anon.Build()); err != nil {
		t.Fatalf("add anonymous object: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "anon", dbstore.NewProperty(types.NewAnon(1), 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("define anonymous reference: %s", errCode)
	}

	execPerms := dbstore.VerbRead | dbstore.VerbWrite | dbstore.VerbExecute
	if _, errCode := store.AddVerb(0, dbstore.NewVerb([]string{"anon_inner"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{"return {typeof(this) == ANON, typeof(caller) == ANON, caller == this};"})); errCode != types.E_NONE {
		t.Fatalf("add inner verb: %s", errCode)
	}
	if _, errCode := store.AddVerb(0, dbstore.NewVerb([]string{"anon_outer"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{"return this:anon_inner();"})); errCode != types.E_NONE {
		t.Fatalf("add outer verb: %s", errCode)
	}
	if _, errCode := store.AddVerb(0, dbstore.NewVerb([]string{"caller_type"}, 0,
		execPerms, dbstore.VerbArgs{}, []string{"return typeof(caller);"})); errCode != types.E_NONE {
		t.Fatalf("add caller type verb: %s", errCode)
	}

	requireList(t, runBytecodeProgram(t, "return #0.anon:anon_outer();", store, nil),
		types.NewInt(1), types.NewInt(1), types.NewInt(1))

	staleContext := task.NewContext()
	staleContext.ThisValue = types.NewAnon(1)
	requireInt(t, runBytecodeProgram(t, "return #0:caller_type();", store, staleContext), int64(types.TYPE_OBJ))
}

// TestBytecodeNestedCatchInsideTryDoesNotPopOuterHandler covers a case where
// a backtick catch-expression (its own single-clause try/except) evaluates
// inside the body of an outer try/except, on an early loop iteration that
// never reaches the exception-raising call. OP_END_EXCEPT used to pop every
// trailing Except-type handler instead of exactly the count its matching
// OP_TRY_EXCEPT pushed, so closing the inner catch-expression's handler also
// discarded the outer loop's still-live handler — leaving a later iteration's
// real exception uncaught.
func TestBytecodeNestedCatchInsideTryDoesNotPopOuterHandler(t *testing.T) {
	store := newBytecodeVerbStore()
	program := "" +
		"results = {};\n" +
		"for i in ({1, 2})\n" +
		"try\n" +
		"x = `1 + 1 ! ANY => 0';\n" +
		"if (i == 1)\n" +
		"continue;\n" +
		"endif\n" +
		"#0:test_no_exec();\n" +
		"except (E_VERBNF)\n" +
		"results = {@results, \"caught\"};\n" +
		"continue i;\n" +
		"endtry\n" +
		"endfor\n" +
		"return results;"
	requireList(t, runBytecodeProgram(t, program, store, nil), types.NewStr("caught"))
}
func TestBytecodeFinallyDuringVerbUnwind(t *testing.T) {
	store := newBytecodeVerbStore()
	program := `
		x = 0;
		try
			try
				#0:test_chain_b();
			finally
				x = 42;
			endtry
		except (E_DIV)
			return x;
		endtry`
	requireInt(t, runBytecodeProgram(t, program, store, nil), 42)
}

func TestBytecodeNestedFinallyUnwindsEveryFinalizer(t *testing.T) {
	tests := []struct {
		name    string
		program string
		want    []types.Value
	}{
		{
			name: "two levels",
			program: `
				result = {};
				try
					try
						try
							raise(E_INVARG);
						finally
							result = {@result, "inner"};
						endtry
					finally
						result = {@result, "outer"};
					endtry
				except (E_INVARG)
					return result;
				endtry`,
			want: []types.Value{types.NewStr("inner"), types.NewStr("outer")},
		},
		{
			name: "three levels",
			program: `
				result = {};
				try
					try
						try
							try
								raise(E_INVARG);
							finally
								result = {@result, "inner"};
							endtry
						finally
							result = {@result, "middle"};
						endtry
					finally
						result = {@result, "outer"};
					endtry
				except (E_INVARG)
					return result;
				endtry`,
			want: []types.Value{
				types.NewStr("inner"),
				types.NewStr("middle"),
				types.NewStr("outer"),
			},
		},
		{
			name: "finally inside except",
			program: `
				result = {};
				try
					try
						raise(E_INVARG);
					except (E_INVARG)
						result = {@result, "except"};
						try
							raise(E_TYPE);
						finally
							result = {@result, "finally"};
						endtry
					endtry
				except (E_TYPE)
					result = {@result, "outer-except"};
				endtry
				return result;`,
			want: []types.Value{
				types.NewStr("except"),
				types.NewStr("finally"),
				types.NewStr("outer-except"),
			},
		},
		{
			name: "except inside finally",
			program: `
				result = {};
				try
					try
						raise(E_INVARG);
					finally
						try
							raise(E_TYPE);
						except (E_TYPE)
							result = {@result, "inner-except"};
						endtry
						result = {@result, "finally"};
					endtry
				except (E_INVARG)
					result = {@result, "outer-except"};
				endtry
				return result;`,
			want: []types.Value{
				types.NewStr("inner-except"),
				types.NewStr("finally"),
				types.NewStr("outer-except"),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requireList(t, runBytecodeProgram(t, test.program, nil, nil), test.want...)
		})
	}
}

func TestBytecodeForkAndSuspendResume(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, `fork (0) x = 1; endfork return 7;`, nil, nil), 7)
	requireInt(t, runBytecodeProgram(t, `suspend(0); return 9;`, nil, nil), 9)
}

func TestBytecodeSuspendClearsDeadStackSlots(t *testing.T) {
	store := dbstore.NewStore()
	registry := BuildVMRegistry()
	session := newTestSessionWithTaskManager(registry)
	ctx := task.NewContext()
	taskValue := task.NewState(1, 0, ctx.TicksRemaining, 1)

	program, diagnostics := registry.Compiler().CompileMOO([]string{`suspend(); return 9;`})
	if len(diagnostics) > 0 {
		t.Fatalf("compile failed: %v", diagnostics)
	}

	machine := NewVM(store, session)
	machine.Context = ctx
	machine.Task = taskValue
	// Model a stack that previously grew past its current live region. These
	// reference-bearing values must not remain reachable while the VM sleeps.
	machine.Stack = []types.Value{
		types.NewStr("dead 1"),
		types.NewStr("dead 2"),
		types.NewStr("dead 3"),
	}
	machine.SP = 0

	if result := machine.Run(program); result.Flow != types.FlowSuspend {
		t.Fatalf("result = %#v, want suspend", result)
	}
	if len(machine.Stack) <= machine.SP {
		t.Fatalf("stack len = %d, SP = %d; test did not create dead slots", len(machine.Stack), machine.SP)
	}
	for i := machine.SP; i < len(machine.Stack); i++ {
		if !machine.Stack[i].Equal(types.Value{}) {
			t.Errorf("dead stack slot %d = %v, want cleared value", i, machine.Stack[i])
		}
	}
}

func TestBytecodeErrorResumeRaisesIntoSavedExcept(t *testing.T) {
	store := dbstore.NewStore()
	registry := BuildVMRegistry()
	session := newTestSessionWithTaskManager(registry)
	ctx := task.NewContext()
	taskValue := task.NewState(1, 0, ctx.TicksRemaining, 1)
	ctx.Store = store
	program, diagnostics := registry.Compiler().CompileMOO([]string{`
		try
			suspend();
			return "returned";
		except error (E_INTRPT)
			return error[1];
		endtry
	`})
	if len(diagnostics) > 0 {
		t.Fatalf("compile failed: %v", diagnostics)
	}

	machine := NewVM(store, session)
	machine.Context = ctx
	machine.Task = taskValue
	if result := machine.Run(program); result.Flow != types.FlowSuspend {
		t.Fatalf("initial result = %#v, want suspend", result)
	}
	machine.SetResumeValue(types.NewErr(types.E_INTRPT), false)
	result := machine.Resume()
	if result.Flow != types.FlowReturn || !result.Val.Equal(types.NewErr(types.E_INTRPT)) {
		t.Fatalf("error resume result = %#v, want caught E_INTRPT", result)
	}
}

func TestBytecodeMapRangeBoundariesSelectAllKeys(t *testing.T) {
	read := runBytecodeExpr(t, `["b" -> 2, "a" -> 1][^..$]`)
	wantRead := types.NewMap([][2]types.Value{
		{types.NewStr("a"), types.NewInt(1)},
		{types.NewStr("b"), types.NewInt(2)},
	})
	if read.Flow != types.FlowReturn || !read.Val.Equal(wantRead) {
		t.Fatalf("map range read = %#v, want %v", read, wantRead)
	}

	assigned := runBytecodeProgram(t,
		`m = [10 -> "a", 20 -> "b"]; m[^..$] = [30 -> "c"]; return m;`,
		nil,
		nil,
	)
	wantAssigned := types.NewMap([][2]types.Value{
		{types.NewInt(30), types.NewStr("c")},
	})
	if assigned.Flow != types.FlowReturn || !assigned.Val.Equal(wantAssigned) {
		t.Fatalf("map range assignment = %#v, want %v", assigned, wantAssigned)
	}
}

// Toast's ^ is 0 on an empty string or list, so a range starting at ^ raises
// E_RANGE there while an explicit [1..0] or [1..$] is empty (issue #883).
// Expected values are the WSL Toast oracle's.
func TestBytecodeFirstBoundaryOnEmptySequence(t *testing.T) {
	for _, code := range []string{
		`return ""[^..$];`,
		`return {}[^..$];`,
		`x = ""; return x[^..$];`,
		`return ""[^..0];`,
		`return ""[$..^];`,
	} {
		t.Run(code, func(t *testing.T) {
			requireError(t, runBytecodeProgram(t, code, nil, nil), types.E_RANGE)
		})
	}
	for code, want := range map[string]string{
		`return ""[1..0];`:                 `""`,
		`return ""[1..$];`:                 `""`,
		`return {}[1..$];`:                 `{}`,
		`return {}[^ + 1..$];`:             `{}`,
		`return "abc"[^..$];`:              `"abc"`,
		`x = ""; x[^..$] = "b"; return x;`: `"b"`,
		`x = {}; x[^..$] = {1}; return x;`: `{1}`,
		`x = {}; x[^..$] = {}; return x;`:  `{}`,
		`return {1, 2, 3}[^..^];`:          `{1}`,
	} {
		t.Run(code, func(t *testing.T) {
			result := runBytecodeProgram(t, code, nil, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, want)
			}
		})
	}
}

func TestBytecodeMapRangeIntegerEndpointsAreKeys(t *testing.T) {
	for _, test := range []struct {
		name, program, want string
	}{
		{"sparse keys", `return mapkeys([10 -> "a", 20 -> "b", 30 -> "c"][10..20]);`, `{10, 20}`},
		{"missing keys", `try return [10 -> "a", 20 -> "b"][1..2]; except e (E_RANGE) return e[1]; endtry`, `E_RANGE`},
		{"inverted missing keys", `return mapkeys([10 -> "a", 20 -> "b"][9..2]);`, `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := runBytecodeProgram(t, test.program, nil, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != test.want {
				t.Fatalf("map range result = %+v; want %s", result, test.want)
			}
		})
	}
}

func trimStringFront(machine *VM, s types.Value) (types.Value, error) {
	machine.Push(s)
	machine.Push(types.NewInt(2))
	machine.Push(types.NewInt(int64(s.StrCharLen())))
	err := machine.executeRange()
	if err != nil {
		return types.None, err
	}
	return machine.Pop(), nil
}

func TestStringFrontSlice(t *testing.T) {
	m := NewVM(nil, nil)
	for _, raw := range []string{strings.Repeat("abcd", 5000), strings.Repeat("\xff", 520), "aλ日", "x"} {
		s := types.NewStr(raw)
		got, err := trimStringFront(m, s)
		if err != nil || got.Str() != raw[1:] || got.StrCharLen() != types.CharCount(raw[1:]) {
			t.Fatalf("slice of %d bytes: length %d, err %v", len(raw), got.StrCharLen(), err)
		}
	}
	source := types.NewStr(strings.Repeat("abcd", 5000))
	allocs := testing.AllocsPerRun(3, func() {
		s := source
		for range 512 {
			var err error
			s, err = trimStringFront(m, s)
			if err != nil {
				t.Fatal(err)
			}
		}
	})
	if allocs > 2 {
		t.Fatalf("512 single-byte slices allocated %.0f times", allocs)
	}
}

func BenchmarkStringFrontSlice(b *testing.B) {
	m := NewVM(nil, nil)
	source := types.NewStr(strings.Repeat("abcd", 5000))
	b.ReportAllocs()
	for b.Loop() {
		s := source
		for range 20000 {
			var err error
			s, err = trimStringFront(m, s)
			if err != nil {
				b.Fatal(err)
			}
		}
		if s.Str() != "" {
			b.Fatal("nonempty remainder")
		}
	}
}

func TestBytecodeMapRangeAcceptsAnonymousKeyEndpoints(t *testing.T) {
	anon := types.NewAnon(123)
	mapping := types.NewMap([][2]types.Value{
		{anon, types.NewStr("value")},
	})
	machine := NewVM(nil, nil)
	machine.Push(mapping)
	machine.Push(anon)
	machine.Push(anon)

	if err := machine.executeRange(); err != nil {
		t.Fatalf("anonymous map range: %v", err)
	}
	if got := machine.Pop(); !got.Equal(mapping) {
		t.Fatalf("anonymous map range = %v, want %v", got, mapping)
	}
}

// Toast builds f(a, b) arguments with OP_LIST_ADD_TAIL, which refuses only a
// list of more than max_list_value_bytes; an argument list of exactly the limit
// is accepted.
func TestBuiltinArgumentListUsesInclusiveListValueByteLimit(t *testing.T) {
	big := types.NewStr(strings.Repeat("x", 2000))
	size := types.ValueBytes(types.NewList([]types.Value{big, types.NewStr("y")}))
	for _, limit := range []int{size - 1, size} {
		ctx := task.NewContext()
		ctx.ServerOptions = &task.PendingServerOptions{MaxListValueBytes: limit, MaxStringConcat: 1 << 20, MaxConcatCatchable: true}
		result := runBytecodeProgram(t, `x = "`+big.Str()+`"; return index(x, "y");`, nil, ctx)
		if limit < size {
			requireError(t, result, types.E_QUOTA)
		} else if result.Flow != types.FlowReturn || result.Val.String() != "0" {
			t.Fatalf("argument list at byte limit %d = %+v, want 0", limit, result)
		}
	}
}
