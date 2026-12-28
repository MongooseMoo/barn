package vm

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/coverage"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// wrapperCase calls a protected builtin from #1:go, whose owner #1 is an
// ordinary programmer. The wrapper on #0 belongs to wizard #2. #3 is
// unreadable, and #4 is a child of #1.
type wrapperCase struct {
	name, builtin, body, caller string
	frameless                   bool
}

const (
	screenAndTry = "if (typeof(args[1]) == MAP) return 1; endif try return valid(@args); except (E_TYPE) return 0; endtry"
	screenBoth   = "if (typeof(args[1]) == MAP) return 0; endif if (typeof(args[2]) == MAP) return 0; endif return isa(@args);"
	largest      = "try if (!args) raise(E_ARGS); elseif (`(m = args[1]) ^ 0 ! E_TYPE => 0') m = max(@args); else m = -1; endif except (ANY) return -2; endtry return m;"
)

var wrapperCases = []wrapperCase{
	{"valid", "valid", screenAndTry, "return valid(#4);", true},
	{"invalid", "valid", screenAndTry, "return valid(#99);", true},
	{"screened", "valid", screenAndTry, "return valid([1 -> 2]);", true},
	{"handler", "valid", screenAndTry, "return valid(7);", false},
	{"no_arguments", "valid", screenAndTry, "return valid();", false},
	{"too_many_arguments", "valid", screenAndTry, "return valid(#4, #4);", false},
	{"isa", "isa", screenBoth, "return isa(#4, #1);", true},
	{"isa_miss", "isa", screenBoth, "return isa(#4, #2);", true},
	{"isa_list", "isa", screenBoth, "return isa(#4, {#2, #1}, 1);", true},
	{"isa_error", "isa", screenBoth, `return isa(#4, "x");`, false},
	{"max", "max", largest, "return max(3, 9, 4);", true},
	{"max_one", "max", largest, "return max(-3);", true},
	{"max_none", "max", largest, "return max();", false},
	{"max_strings", "max", largest, `return max("a", "b");`, false},
	{"max_mixed", "max", largest, `return max(1, "b");`, false},
	{"max_floats", "max", largest, "return max(1.5, 2.5);", true},
	{"max_float_int", "max", largest, "return max(1.5, 2);", false},
	{"max_infinite", "max", largest, "return max(1.0e200, 2.0);", true},
	{"power_float", "max", "return args[1] ^ args[2];", "return max(2.5, 3);", true},
	{"power_overflow", "max", "return args[1] ^ args[2];", "return max(1.0e200, 2);", false},
	{"power_float_negative", "max", "return args[1] ^ args[2];", "return max(2.5, -2);", true},
	{"power_underflow", "max", "return args[1] ^ args[2];", "return max(1.0e200, -2);", false},
	{"power_zero_negative", "max", "return args[1] ^ args[2];", "return max(0.0, -2);", false},
	{"incarnation_owner_perms", "valid", screenAndTry, `return {valid(#4, "one"), valid(#4, "two")};`, true},
	{"whole_args_dup", "max", "x = args; return 1;", "return max(1);", false},
	{"negative_power", "max", "return args[1] ^ args[2];", "return max(2, -1);", false},
	{"power", "max", "return args[1] ^ args[2];", "return max(2, 5);", true},
	{"not_equal", "valid", "if (typeof(args[1]) != OBJ) return -1; endif x = valid(args[1]); return x;", "return valid(#4);", true},
	{"falls_off", "valid", "typeof(args[1]);", "return valid(#4);", true},
	{"arithmetic", "valid", "return valid(args[1]) + 10;", "return valid(#4);", false},
	{"caller_perms", "valid", "return isa(caller_perms(), #1);", "return valid(#4);", false},
	{"caller", "valid", "return valid(caller);", "return valid(#4);", false},
	{"unassigned", "valid", "if (typeof(args[1]) == MAP) x = 1; endif return valid(x);", "return valid(#4);", false},
	{"type_constant_assigned", "valid", "MAP = 1; return MAP;", "return valid(#4);", false},
	{"whole_args", "valid", "return args;", "return valid(#4);", false},
	{"loop", "valid", "while (typeof(args[1]) == MAP) endwhile return 5;", "return valid(#4);", true},
}

func wrapperStore(t *testing.T, tc wrapperCase) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	for id, flags := range []dbstore.ObjectFlags{
		dbstore.FlagRead, dbstore.FlagRead | dbstore.FlagProgrammer,
		dbstore.FlagRead | dbstore.FlagWizard | dbstore.FlagProgrammer, 0, dbstore.FlagRead, dbstore.FlagRead,
	} {
		b := dbstore.NewObjectBuilder(types.ObjID(id))
		b.SetOwner(2)
		b.SetFlags(flags)
		if id == 4 {
			b.SetParents([]types.ObjID{1})
			// Only its owner and wizards can read it: the wrapper, not #1.
			b.SetProperty("incarnation_id", dbstore.NewProperty(types.NewStr("one"), 2, 0, false, true))
		}
		if err := store.Add(b.Build()); err != nil {
			t.Fatal(err)
		}
	}
	perms := dbstore.VerbRead | dbstore.VerbExecute | dbstore.VerbDebug
	for _, v := range []struct {
		on, owner  types.ObjID
		name, code string
	}{{0, 2, "bf_" + tc.builtin, tc.body}, {1, 1, "go", tc.caller}, {3, 2, "hidden", "return 1;"}} {
		if _, ec := store.AddVerb(v.on, dbstore.NewVerb([]string{v.name}, v.owner, perms, dbstore.VerbArgs{}, []string{v.code})); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	return store
}

type wrapperRun struct {
	result      types.Result
	ticks       int64
	sp          int
	frames      int // activations beyond the root and #1:go
	checkpoints string
	stale       string
}

// runWrapperCase runs the call twice, so the second finds the wrapper
// compiled, then reports the second. ordinary turns line coverage on, which
// always gives the wrapper its activation.
func runWrapperCase(t *testing.T, tc wrapperCase, ordinary, remove bool, start, limit int64) wrapperRun {
	t.Helper()
	m, compile := newParityVM(t)
	store := wrapperStore(t, tc)
	session := m.Builtins
	m = NewVM(store, session)
	var out wrapperRun
	for pass := range 2 {
		var registry coverage.Registry
		ctx := task.NewContext()
		ctx.Store, ctx.StoreTxn, ctx.Programmer = store, store.BeginSnapshot(0), 1
		ctx.RuntimeOptions.ValidIncarnation = strings.HasPrefix(tc.name, "incarnation")
		ctx.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{tc.builtin: true}}
		m.Context, m.Task, m.Ticks, m.TickLimit = ctx, task.NewState(1, 1, 1<<40, 3600), 0, 1<<40
		m.framePool = nil
		if pass == 1 {
			m.Ticks, m.TickLimit = start, limit
			m.Preempt = func(vm *VM) {
				f := vm.CurrentFrame()
				out.checkpoints += fmt.Sprintln(f.Verb, len(vm.Frames), vm.Ticks, vm.Context.Programmer, vm.Context.ThisObj, vm.Context.Verb)
			}
		}
		if ordinary {
			ctx.Coverage, _ = registry.Start(1)
		}
		out.result = m.Run(compile("return #4:go();"))
		out.ticks, out.sp, out.frames = m.Ticks, m.SP, len(m.framePool)-2
		if ctx.Programmer != 1 || !m.Context.ThisValue.IsNone() {
			t.Fatalf("context not restored: %+v", ctx)
		}
		if pass == 1 {
			// Rewrite or remove everything the calls could have read, then
			// commit an unrelated write to learn which reads went stale.
			for id := range types.ObjID(5) {
				tx := store.BeginSnapshot(0)
				if remove && id != 1 && id != 2 {
					if handled, ec := tx.RecycleObject(id); !handled || ec != types.E_NONE {
						t.Fatal(handled, ec)
					}
				} else {
					tx.SetObjectOwner(id, 3)
					tx.SetObjectFlag(id, dbstore.FlagFertile, true)
					tx.SetVerbCodeByIndex(id, 0, []string{"return 0;"})
				}
				if ec := tx.Commit(); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			ctx.StoreTxn.SetObjectName(5, "written")
			ctx.StoreTxn.Commit()
			stale := strings.Fields(ctx.StoreTxn.StaleReads(1000))
			slices.Sort(stale)
			out.stale = strings.Join(stale, " ")
		}
	}
	return out
}

func (r wrapperRun) String() string {
	stack := ""
	for _, f := range r.result.CallStack {
		stack += fmt.Sprintln(f.This, f.Verb, f.Programmer, f.LineNumber)
	}
	value := "none"
	if !r.result.Val.IsNone() {
		value = r.result.Val.String()
	}
	return fmt.Sprintf("flow=%v error=%v reason=%v value=%s ticks=%d sp=%d\nstack:\n%scheckpoints:\n%sstale:\n%s",
		r.result.Flow, r.result.Error, r.result.Reason, value, r.ticks, r.sp, stack, r.checkpoints, r.stale)
}

func TestFramelessWrapperMatchesActivation(t *testing.T) {
	for _, tc := range wrapperCases {
		t.Run(tc.name, func(t *testing.T) {
			compare := func(remove bool, start, limit int64) (got, want wrapperRun) {
				got, want = runWrapperCase(t, tc, false, remove, start, limit), runWrapperCase(t, tc, true, remove, start, limit)
				if got.String() != want.String() {
					t.Fatalf("remove %v start %d limit %d: got %v\nwant %v", remove, start, limit, got, want)
				}
				return got, want
			}
			compare(true, 0, 1<<40)
			got, want := compare(false, 0, 1<<40)
			if want.stale == "" {
				t.Fatal("no stale reads to compare")
			}
			if want.frames < 1 {
				t.Fatalf("the reference run gave the wrapper no activation: %d", want.frames)
			}
			if (got.frames == 0) != tc.frameless {
				t.Fatalf("frames beyond the caller's = %d, want frameless %v", got.frames, tc.frameless)
			}
			// Put the tick checkpoint, then the end of the budget, at every
			// instruction of the call.
			for n := int64(1); n <= want.ticks+1; n++ {
				compare(false, 1024-n, 1<<40)
				compare(false, 0, n)
			}
		})
	}
}

func TestFramelessWrapperDepthLimit(t *testing.T) {
	tc := wrapperCases[0]
	run := func(depth int) types.Result {
		m, compile := newParityVM(t)
		m = NewVM(wrapperStore(t, tc), m.Builtins)
		m.TickLimit = 1 << 40
		m.Context = task.NewContext()
		m.Context.Store, m.Context.Programmer = m.Store, 1
		m.Context.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{tc.builtin: true}}
		m.Task = task.NewState(1, 1, 1<<40, 3600)
		p := compile("return #4:go();")
		m.Run(p)
		m.MaxStackDepth = depth
		return m.Run(p)
	}
	if r := run(3); r.Flow != types.FlowReturn {
		t.Fatalf("depth 3: %+v", r)
	}
	if r := run(2); r.Error != types.E_MAXREC || r.Reason != types.ExceptionReasonFrameDepth {
		t.Fatalf("depth 2: %+v", r)
	}
}

// A code change must not leave the old plan in use.
func TestFramelessWrapperFollowsVerbCode(t *testing.T) {
	m, compile := newParityVM(t)
	store := wrapperStore(t, wrapperCases[0])
	m = NewVM(store, m.Builtins)
	p := compile("return #4:go();")
	for i, body := range []string{screenAndTry, "return -5;", screenAndTry, "return -6;"} {
		want := []int64{1, -5, 1, -6}[i]
		for range 2 {
			ctx := task.NewContext()
			ctx.Store, ctx.StoreTxn, ctx.Programmer = store, store.BeginSnapshot(0), 1
			ctx.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{"valid": true}}
			if ec := ctx.StoreTxn.SetVerbCode(0, "bf_valid", []string{body}); ec != types.E_NONE {
				t.Fatal(ec)
			}
			m.Context, m.Task, m.Ticks, m.TickLimit = ctx, task.NewState(1, 1, 1<<40, 3600), 0, 1<<40
			if r := m.Run(p); r.Flow != types.FlowReturn || r.Val.Int() != want {
				t.Fatalf("code %d: %+v, want %d", i, r, want)
			}
		}
	}
}
