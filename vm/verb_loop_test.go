package vm

import (
	"bytes"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/coverage"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func loopVM(t *testing.T, body, source string) (*VM, *bytecode.Program) {
	t.Helper()
	m, compile := newParityVM(t)
	store := newBytecodeVerbStore()
	b := dbstore.NewObjectBuilder(1)
	b.SetParents([]types.ObjID{0})
	if err := store.Add(b.Build()); err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct {
		id         types.ObjID
		name, code string
	}{
		{0, "calc", "return args[1]+7;"}, {1, "calc", body}, {1, "score", "return args[1]*3+args[2];"},
		{0, "bf_abs", "n=args[1]; return {n,args};"},
	} {
		if _, ec := store.AddVerb(v.id, dbstore.NewVerb([]string{v.name}, 0, dbstore.VerbDebug|dbstore.VerbExecute, dbstore.VerbArgs{}, []string{v.code})); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	m.Store = store
	m.Context.Store = store
	m.Context.StoreTxn = store.BeginSnapshot(0)
	t.Cleanup(m.Context.StoreTxn.Release)
	return m, compile(source)
}

func TestVerbLoopParity(t *testing.T) {
	for _, tc := range []struct{ name, body, call string }{
		{"return", "return args[1];", "#1:calc(i)"},
		{"computed", "return args[1];", `#1:("calc")(i)`},
		{"local", "a=args[1]; return a+1;", "#1:calc(i)"},
		{"args", "a=args[1]; return args;", "#1:calc(i)"},
		{"overwrite", "a=args[1]; args={a+1}; return args[1];", "#1:calc(i)"},
		{"branch", "if(args[1]>=100) return 9; endif return args[1];", "#1:calc(i)"},
		{"scatter", "{a}=args; return a+1;", "#1:calc(i)"},
		{"scatter_comment", `"about"; "more"; {a,b}=args; return {b,a};`, "#1:calc(i,2)"},
		{"scatter_rest", "{a,@b}=args; return {a,b,length(b)};", "#1:calc(i,2,3)"},
		{"scatter_middle_rest", "{a,@b,c}=args; return {a,b,c};", "#1:calc(i,2,3)"},
		{"scatter_empty_rest", "{a,@b}=args; return {a,b};", "#1:calc(i)"},
		{"scatter_optional", "{a,?b,?c}=args; a=a+b; return c;", "#1:calc(i,2)"},
		{"scatter_default", "{a,?b=a+1}=args; return a+b;", "#1:calc(i)"},
		{"scatter_too_few", "{a,b,c}=args; return a;", "#1:calc(i)"},
		{"scatter_too_many", "{a}=args; return a;", "#1:calc(i,2)"},
		{"scatter_caught", "try {a,b}=args; except e (ANY) return e[1..3]; endtry", "#1:calc(i)"},
		{"scatter_twice", "{a,b}=args; {b,a}=args; return {a,b};", "#1:calc(i,2)"},
		{"scatter_then_list", "{a}=args; return {a,args};", "#1:calc(i)"},
		{"scatter_onto_args", "{args}=args; return args;", "#1:calc(i)"},
		{"scatter_args_set", "{a}=args; args[1]=5; return args;", "#1:calc(i)"},
		{"scatter_error_later", "{a}=args; return 4/(a-50);", "#1:calc(i)"},
		{"scatter_pass", "{a}=args; return pass(@{a});", "#1:calc(i)"},
		{"scatter_pass_plain", "{a}=args; return pass();", "#1:calc(i)"},
		{"index_both", "a=this:score(args[2],args[1]); return {a,args[1]};", "#1:calc(i,2)"},
		{"index_after_call", "a=max(1,2); b=toint(\"3\"); return a+b+args[2]+args[1];", "#1:calc(i,2)"},
		{"index_missing", "a=toint(\"3\"); return args[2];", "#1:calc(i)"},
		{"index_caught", "a=toint(\"3\"); return `args[2] ! ANY => args[1]';", "#1:calc(i)"},
		{"index_range", "n=0; for j in [1..5] n=n+args[1]*j; endfor return n;", "#1:calc(i)"},
		{"index_list_loop", "n=0; for j in ({1,2,args[1]}) n=n+j+args[2]; endfor return n;", "#1:calc(i,4)"},
		{"index_while", "n=args[1]; while(n>3) n=n-args[2]; endwhile return n;", "#1:calc(i,5)"},
		{"index_and_scatter", "a=args[1]; {b,@c}=args; return {a,b,c,args[2]};", "#1:calc(i,5)"},
		{"index_map", "return [\"a\"->args[1],\"b\"->args[2]];", "#1:calc(i,5)"},
		{"index_write", "a=args[1]; args[1]=a+1; return args[1];", "#1:calc(i,5)"},
		{"count", "return length(args);", "#1:calc(i,1)"},
		{"parent", "return pass(args[1]);", "#1:calc(i)"},
		{"nested", "return this:score(args[1],7)+2;", "#1:calc(i)"},
		{"range", "n=0; for j in [1..3] n=n+this:score(j,args[1]); endfor return n;", "#1:calc(i)"},
		{"error", "return 4/(args[1]-50);", "#1:calc(i)"},
		{"getter_error", "return this.missing;", "#1:calc()"},
		{"changed_receiver", "return args[1];", "o:calc(i); o=#0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "o=#1; for i in [1..410] r=" + tc.call + "; endfor return r;"
			for _, limit := range []int64{375, 1 << 28} {
				m, p := loopVM(t, tc.body, src)
				ref, q := loopVM(t, tc.body, src)
				m.TickLimit, ref.TickLimit = limit, limit
				var reg coverage.Registry
				ref.Context.Coverage, _ = reg.Start(1)
				got, want := m.Run(p), ref.Run(q)
				reg.Stop(1, ref.Context.Coverage)
				if got.Flow != want.Flow || got.Error != want.Error || got.Reason != want.Reason || !got.Val.Equal(want.Val) ||
					m.Ticks != ref.Ticks || len(got.CallStack) != len(want.CallStack) || m.SP != ref.SP {
					t.Fatalf("limit %d got %+v ticks=%d sp=%d, want %+v ticks=%d sp=%d", limit, got, m.Ticks, m.SP, want, ref.Ticks, ref.SP)
				}
			}
		})
	}
}

func TestProtectedIndexedArguments(t *testing.T) {
	for _, stepped := range []bool{false, true} {
		m, program := loopVM(t, "return 0;", "return abs(-7);")
		m.beginProgram(program)
		m.Context.ThisObj = 1
		m.Context.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{"abs": true}}
		for bytecode.OpCode(program.Code[m.CurrentFrame().IP]) != bytecode.OP_CALL_BUILTIN {
			if err := m.Step(); err != nil {
				t.Fatal(err)
			}
		}
		if stepped {
			if err := m.Step(); err != nil {
				t.Fatal(err)
			}
		} else {
			m.CurrentFrame().IP++
			if err := m.executeCallBuiltin(int(m.FetchByte())); err != nil {
				t.Fatal(err)
			}
		}
		f := m.CurrentFrame()
		if f.Verb != "bf_abs" || !f.argsOnStack {
			t.Fatalf("expected deferred protected wrapper, got %q", f.Verb)
		}
		slot := f.Program.BuiltinSlots.Args - 1
		if f.Locals[slot].IsUnbound() == stepped {
			t.Fatalf("stepped=%v, args=%v", stepped, f.Locals[slot])
		}
		saved := f.copyLocals()[slot]
		result := m.ExecuteLoop()
		if result.Flow != types.FlowReturn || result.Val.String() != "{-7, {-7}}" || saved.String() != "{-7}" {
			t.Fatalf("stepped=%v: result=%+v saved=%v", stepped, result, saved)
		}
	}
}

func TestVerbLoopRetainsArguments(t *testing.T) {
	m, p := loopVM(t, "a=args[1]; return args;", "return #1:calc(42);")
	m.beginProgram(p)
	for bytecode.OpCode(p.Code[m.CurrentFrame().IP]) != bytecode.OP_CALL_VERB {
		if err := m.Step(); err != nil {
			t.Fatal(err)
		}
	}
	m.CurrentFrame().IP++
	if err := m.executeCallVerb(bytecode.OP_CALL_VERB, runningCall); err != nil {
		t.Fatal(err)
	}
	f := m.CurrentFrame()
	if !f.argsOnStack || f.Verb != "calc" {
		t.Fatal("expected VM-owned arguments")
	}
	slot := f.Program.BuiltinSlots.Args - 1
	if !f.Locals[slot].IsUnbound() {
		t.Fatal("built args list before use")
	}
	saved := f.copyLocals()
	retry := copyRetryVM(m)
	result := m.ExecuteLoop()
	for _, v := range []types.Value{saved[slot], retry.CurrentFrame().Locals[slot], result.Val} {
		if v.Type() != types.TYPE_LIST || v.Len() != 1 || v.Get(1).Int() != 42 {
			t.Fatalf("args changed after return: %v", v)
		}
	}
}

func TestVerbLoopGetterPermissions(t *testing.T) {
	for _, owner := range []types.ObjID{0, 1} {
		m, p := loopVM(t, "return this.private;", "return #1:calc();")
		m.Context.Programmer = 1
		if ec := m.Store.DirectTxn().DefineProperty(1, "private", dbstore.NewProperty(types.NewInt(42), owner, 0, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
		tx := m.Store.BeginSnapshot(0)
		defer tx.Release()
		m.Context.StoreTxn = tx
		got := m.Run(p)
		if owner == 0 && (got.Flow != types.FlowReturn || got.Val.Int() != 42 || m.Context.Programmer != 1) {
			t.Fatalf("owner read: %+v programmer=%d", got, m.Context.Programmer)
		}
		if owner == 1 && (got.Error != types.E_PERM || len(got.CallStack) != 2 || got.CallStack[1].Verb != "calc") {
			t.Fatalf("caller privilege leaked: %+v", got)
		}
	}
}

func TestVerbLoopRechecksProtectionAndDepth(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"pass", "return pass(args[1]);"}, {"length", "return length(args);"},
	} {
		m, p := loopVM(t, tc.body, "for i in [1..400] x=#1:calc(i); endfor return x;")
		m.beginProgram(p)
		f := m.CurrentFrame()
		pc := stepVerbIteration(t, m, f)
		var l registerLoop
		if !l.derive(m, f, pc) || len(l.verbs) == 0 {
			t.Fatal("expected inline call")
		}
		before := m.Ticks
		m.Context.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{tc.name: true}}
		l.run(m, f, pc)
		if m.Ticks != before {
			t.Fatal("skipped protected dispatch")
		}
		m.Context.ServerOptions = nil
		m.MaxStackDepth = len(m.Frames) + len(l.verbs) - 1
		l.run(m, f, pc)
		if m.Ticks != before {
			t.Fatal("skipped activation limit")
		}
	}
}

func TestVerbLoopRechecksTarget(t *testing.T) {
	m, p := loopVM(t, "return this:score(args[1],7);", "for i in [1..400] x=#1:calc(i); endfor return x;")
	m.beginProgram(p)
	f := m.CurrentFrame()
	pc := stepVerbIteration(t, m, f)
	var l registerLoop
	l.run(m, f, pc)
	if len(l.verbs) != 2 || f.Locals[l.next].Int() <= 2 {
		t.Fatalf("did not batch: %+v", l)
	}
	if ec := m.Context.StoreTxn.SetVerbCode(1, "score", []string{"return 99;"}); ec != types.E_NONE {
		t.Fatal(ec)
	}
	before := m.Ticks
	l.run(m, f, pc)
	if before != m.Ticks {
		t.Fatal("ran stale nested code")
	}
	if r := m.ExecuteLoop(); r.Flow != types.FlowReturn || r.Val.Int() != 99 {
		t.Fatalf("edit result: %+v", r)
	}
}

func stepVerbIteration(t *testing.T, m *VM, f *StackFrame) int {
	t.Helper()
	for bytecode.OpCode(f.Program.Code[f.IP]) != bytecode.OP_FOR_RANGE_CHECK_WIDE {
		if err := m.Step(); err != nil {
			t.Fatal(err)
		}
	}
	pc := f.IP
	for {
		if err := m.Step(); err != nil {
			t.Fatal(err)
		}
		if m.CurrentFrame() == f && f.IP == pc {
			break
		}
	}
	return pc
}

// A verb that uses args only in `{...} = args` binds its targets without
// the list, and readers outside the program still see it.
func TestScatteredArgumentsBuildNoList(t *testing.T) {
	m, p := loopVM(t, `"about"; {a,@b}=args; return this:score(a,b[1]);`, "return #1:calc(42, 5);")
	m.beginProgram(p)
	for bytecode.OpCode(p.Code[m.CurrentFrame().IP]) != bytecode.OP_CALL_VERB {
		if err := m.Step(); err != nil {
			t.Fatal(err)
		}
	}
	m.CurrentFrame().IP++
	if err := m.executeCallVerb(bytecode.OP_CALL_VERB, runningCall); err != nil {
		t.Fatal(err)
	}
	f := m.CurrentFrame()
	ip := bytes.IndexByte(f.Program.Code, byte(bytecode.OP_GET_VAR))
	if !f.argsOnStack || f.Program.FrameBindings&bytecode.DirectArgs == 0 || m.scatterDeferredArgs(f, ip) == 0 {
		t.Fatal("argument list was not deferred")
	}
	f.materializeArgs(bytecode.OP_PASS)
	slot := f.Program.BuiltinSlots.Args - 1
	if !f.Locals[slot].IsUnbound() {
		t.Fatal("built the args list after its only use")
	}
	if got := f.copyLocals()[slot].String(); got != "{42, 5}" {
		t.Fatalf("snapshot args = %s", got)
	}
	if got := copyRetryVM(m).Frames[len(m.Frames)-1].Locals[slot].String(); got != "{42, 5}" {
		t.Fatalf("retry args = %s", got)
	}
	f.publishArgs()
	if got := f.Locals[slot].String(); got != "{42, 5}" {
		t.Fatalf("published args = %s", got)
	}
}
