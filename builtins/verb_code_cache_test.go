package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func checkVerbCode(t testing.TB, result types.Result, lines []string) {
	t.Helper()
	if result.IsError() || result.Val.Type() != types.TYPE_LIST || result.Val.Len() != len(lines) {
		t.Fatalf("verb_code = %+v, want %q", result, lines)
	}
	for i, line := range lines {
		if got := result.Val.Get(i + 1).Str(); got != line {
			t.Fatalf("line %d = %q, want %q", i+1, got, line)
		}
	}
}

func TestVerbCodeCacheDisplayModes(t *testing.T) {
	ctx, store := newReviewCtx(t)
	obj := mustCreate(t, store, []types.ObjID{types.ObjNothing}, 0)
	mustAddVerb(t, store, obj, "v", 0, dbstore.VerbRead)
	source := []string{"if (1)", "return 1 + 2 * 3;", "elseif (2)", "return 1.2345678901234567;", "endif"}
	if ec := store.DirectTxn().SetVerbCode(obj, "v", source); ec != types.E_NONE {
		t.Fatal(ec)
	}
	ctx.StoreTxn = store.DirectTxn()
	args := []types.Value{types.NewObj(obj), types.NewStr("v")}
	read := admissionTestFunction("verb_code")
	for _, test := range []struct {
		paren, indent int64
		body, float   string
	}{
		{0, 1, "  return 1 + 2 * 3;", "  return 1.23456789012346;"},
		{1, 0, "return 1 + (2 * 3);", "return 1.23456789012346;"},
		{0, 0, "return 1 + 2 * 3;", "return 1.23456789012346;"},
		{1, 1, "  return 1 + (2 * 3);", "  return 1.23456789012346;"},
	} {
		modeArgs := append(args, types.NewInt(test.paren), types.NewInt(test.indent))
		want := []string{"if (1)", test.body, "elseif (2)", test.float, "endif"}
		checkVerbCode(t, read(ctx, modeArgs), want)
		checkVerbCode(t, read(ctx, modeArgs), want)
	}
	checkVerbCode(t, read(ctx, args), []string{"if (1)", "  return 1 + 2 * 3;", "elseif (2)", "  return 1.23456789012346;", "endif"})
	legacy := []string{"  return (", ""}
	if ec := store.DirectTxn().SetVerbCode(obj, "v", legacy); ec != types.E_NONE {
		t.Fatal(ec)
	}
	checkVerbCode(t, read(ctx, args), legacy)
	checkVerbCode(t, read(ctx, args), legacy)
}

func TestVerbCodeCacheSourceReplacement(t *testing.T) {
	old, store := verbMetadataTxnTestContext(t)
	defer old.StoreTxn.Release()
	writer := newTestExecutionForSession(NewSession(old.Registry, NoHost()))
	writer.Store, writer.StoreTxn = store, store.BeginSnapshot(0)
	writer.Programmer = 0
	defer writer.StoreTxn.Release()
	args := []types.Value{types.NewObj(0), types.NewStr("look")}
	read := admissionTestFunction("verb_code")
	check := func(ctx *Execution, line string) *bytecode.Program {
		t.Helper()
		checkVerbCode(t, read(ctx, args), []string{line})
		verb, _, err := ctx.StoreTxn.FindVerb(0, "look")
		if err != nil {
			t.Fatal(err)
		}
		program, diags := ctx.Registry.Compiler().CompileMOOWithKey(verb.Code, verb.CodeKey)
		if len(diags) != 0 || program == nil || len(program.Source) != 1 || program.Source[0] != line {
			t.Fatalf("compiled source %q: program=%v diagnostics=%v, want source %q", verb.Code, program, diags, line)
		}
		return program
	}
	oldProgram := check(old, "return 1;")
	set := admissionTestFunction("set_verb_code")
	result := set(writer, append(args, types.NewList([]types.Value{types.NewStr("return 73;")})))
	if result.IsError() || result.Val.Len() != 0 {
		t.Fatalf("set_verb_code = %+v, want no diagnostics", result)
	}
	newProgram := check(writer, "return 73;")
	if check(old, "return 1;") != oldProgram {
		t.Fatal("staged replacement changed the historical compiled program")
	}
	if ec := writer.StoreTxn.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	live := newTestExecutionForSession(NewSession(old.Registry, NoHost()))
	live.Store, live.StoreTxn, live.Programmer = store, store.BeginSnapshot(0), 0
	defer live.StoreTxn.Release()
	if check(live, "return 73;") != newProgram || check(old, "return 1;") != oldProgram {
		t.Fatal("published replacement did not preserve each snapshot's compiled program")
	}
}

func BenchmarkVerbCodeRepeated(b *testing.B) {
	store := dbstore.NewStore()
	lines := []string{"x = 0;", "for i in [1..10]", "  if (i % 2 == 0)", "    x = x + i;", "  else", "    x = x - 1;", "  endif", "endfor", "return x;"}
	obj, ec := store.DirectTxn().CreateObject([]types.ObjID{types.ObjNothing}, 0, false)
	if ec != types.E_NONE {
		b.Fatal(ec)
	}
	if _, ec := store.AddVerb(obj, dbstore.NewVerb([]string{"v"}, 0, dbstore.VerbRead, dbstore.VerbArgs{}, lines)); ec != types.E_NONE {
		b.Fatal(ec)
	}
	ctx := newTestExecution()
	ctx.Store, ctx.Programmer = store, obj
	setProgrammerWizard(ctx.Context, true)
	ctx.StoreTxn = store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()
	args := []types.Value{types.NewObj(obj), types.NewStr("v")}
	fn := admissionTestFunction("verb_code")
	checkVerbCode(b, fn(ctx, args), lines)
	b.ReportAllocs()
	for b.Loop() {
		if result := fn(ctx, args); result.IsError() {
			b.Fatal(result.Error)
		}
	}
	checkVerbCode(b, fn(ctx, args), lines)
}
