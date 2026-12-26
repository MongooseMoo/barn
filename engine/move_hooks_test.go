package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func addMoveHookTestVerb(t *testing.T, store *dbstore.Store, object types.ObjID, name string, code ...string) {
	t.Helper()
	if _, errCode := store.AddVerb(object, dbstore.NewVerb(
		[]string{name},
		2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		code,
	)); errCode != types.E_NONE {
		t.Fatalf("add %s on #%d: %s", name, object, errCode)
	}
}

func TestMoveAcceptCoarseMutationPublishesBeforeEnterfunc(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 10, 0)
	addServerVerbTestObject(t, store, 11, 0)
	addMoveHookTestVerb(t, store, 10, "accept",
		`add_verb(this, {player, "rxd", "added_by_accept"}, {"this", "none", "this"});`,
		"return 1;",
	)
	addMoveHookTestVerb(t, store, 10, "enterfunc", "check_live_move(args[1]);")
	checkLiveMove := builtins.BuiltinFunc(func(ctx *builtins.Execution, args []types.Value) types.Result {
		location, code := ctx.Store.DirectTxn().Location(args[0].ID())
		if code != types.E_NONE {
			return types.Err(code)
		}
		if !ctx.LiveStoreMutated || location != 10 {
			return types.Err(types.E_RECMOVE)
		}
		return types.Ok(types.NewInt(1))
	})
	runtime := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("check_live_move", 1, 1, []int64{int64(types.TYPE_OBJ)}, &checkLiveMove))
	t.Cleanup(runtime.Stop)
	if line := runtime.EvalCommandOutput(2, "move(#11, #10); return 1;"); line != "{1, 1}" {
		t.Fatalf("move with coarse :accept and live read in :enterfunc = %s, want {1, 1}", line)
	}
}

func TestMoveHooksResumeOnOwningVM(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	const (
		old         types.ObjID = 10
		destination types.ObjID = 11
		what        types.ObjID = 12
		driver      types.ObjID = 13
	)
	for _, object := range []types.ObjID{old, destination, what, driver} {
		addServerVerbTestObject(t, store, object, 0)
	}
	if errCode := store.DirectTxn().MoveObject(what, old, 0); errCode != types.E_NONE {
		t.Fatalf("initial move: %s", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(what, "move_trace", dbstore.NewProperty(
		types.NewList(nil), 2, dbstore.PropRead|dbstore.PropWrite, false, true,
	)); errCode != types.E_NONE {
		t.Fatalf("define move_trace: %s", errCode)
	}
	addMoveHookTestVerb(t, store, driver, "run_move", "move(args[1], args[2]);")
	addMoveHookTestVerb(t, store, old, "exitfunc",
		`args[1].move_trace = {@args[1].move_trace, "exit-before"};`,
		"suspend(0);",
		`args[1].move_trace = {@args[1].move_trace, "exit-after"};`,
	)
	addMoveHookTestVerb(t, store, destination, "enterfunc",
		`args[1].move_trace = {@args[1].move_trace, "enter-before"};`,
		"suspend(0);",
		`args[1].move_trace = {@args[1].move_trace, "enter-after"};`,
	)

	runtime := NewRuntime(store)
	t.Cleanup(runtime.Stop)
	if line := runtime.EvalCommandOutput(2, "#13:run_move(#12, #11); return 1;"); line != "{1, 1}" {
		t.Fatalf("eval result = %s, want {1, 1}", line)
	}
	got, errCode := store.DirectTxn().PropertyValue(what, "move_trace")
	if errCode != types.E_NONE {
		t.Fatalf("read move_trace: %s", errCode)
	}
	want := types.NewList([]types.Value{
		types.NewStr("exit-before"),
		types.NewStr("exit-after"),
		types.NewStr("enter-before"),
		types.NewStr("enter-after"),
	})
	if !got.Equal(want) {
		t.Fatalf("move_trace = %s, want %s", got.String(), want.String())
	}
}

// The object moves between :accept and :exitfunc. Which :exitfunc and whether
// :enterfunc runs follow where earlier hooks left the object.
func TestMoveHooksFollowTheObject(t *testing.T) {
	for name, tc := range map[string]struct{ accept, exitfunc, want string }{
		"plain": {"return 1;", "",
			`{1, {{"to:accept", "from"}, {"from:exitfunc", "to"}, {"to:enterfunc", "to"}}}`},
		"exitfunc moves it away": {"return 1;", "move(args[1], #0.other);",
			`{1, {{"to:accept", "from"}, {"from:exitfunc", "to"}, {"other:accept", "to"}, {"to:exitfunc", "other"}, {"other:enterfunc", "other"}}}`},
		"accept moves it away": {"if (#0.once) #0.once = 0; move(args[1], #0.other); endif return 1;", "",
			`{1, {{"to:accept", "from"}, {"other:accept", "from"}, {"from:exitfunc", "other"}, {"other:enterfunc", "other"}, {"other:exitfunc", "to"}, {"to:enterfunc", "to"}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			rt := NewRuntime(protectedRedirectStore(t))
			defer rt.Stop()
			evalCallbackEnding(t, rt, `add_property(#0, "log", {}, {player, "rw"}); add_property(#0, "once", 0, {player, "rw"}); `+
				`for name in ({"thing", "from", "to", "other"}) o = create(#-1); o.name = name; add_property(#0, name, o, {player, "rw"}); `+
				`for hook in ({"accept", "exitfunc", "enterfunc"}) add_verb(o, {player, "rxd", hook}, {"this", "none", "this"}); `+
				`set_verb_code(o, hook, {"#0.log = {@#0.log, {tostr(this.name, \":\", verb), args[1].location == #-1 ? \"\" | args[1].location.name}};", "return 1;"}); endfor endfor `+
				`move(#0.thing, #0.from); `+
				`line = verb_code(#0.to, "accept")[1]; set_verb_code(#0.to, "accept", {line, `+types.NewStr(tc.accept).String()+`}); `+
				`set_verb_code(#0.from, "exitfunc", {line, `+types.NewStr(tc.exitfunc).String()+`}); `+
				`#0.log = {}; #0.once = 1; return 1;`, "{1, 1}")
			evalCallbackEnding(t, rt, `move(#0.thing, #0.to); return #0.log;`, tc.want)
		})
	}
}

// With no :accept to ask, only a wizard's move goes ahead.
func TestMoveWithoutAcceptNeedsWizard(t *testing.T) {
	rt := NewRuntime(protectedRedirectStore(t))
	defer rt.Stop()
	evalCallbackEnding(t, rt, `p = create(#-1); p.programmer = 1; o = create(#-1); o.owner = p; dest = create(#-1); `+
		`add_verb(#0, {p, "rxd", "mover"}, {"this", "none", "this"}); `+
		`set_verb_code(#0, "mover", {"try return move(args[1], args[2]); except e (ANY) return e[1]; endtry"}); `+
		`r = #0:mover(o, dest); a = o.location; move(o, dest); return {r, a, o.location == dest};`, "{1, {E_NACC, #-1, 1}}")
}
