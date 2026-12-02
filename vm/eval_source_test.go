package vm

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func evalSourceBuiltin(t testing.TB) (builtins.BuiltinFunc, *builtins.Execution) {
	t.Helper()
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetFlags(dbstore.FlagProgrammer)
	if err := store.Add(root.Build()); err != nil {
		t.Fatal(err)
	}
	registry := BuildVMRegistry()
	eval, found := registry.Get("eval")
	if !found {
		t.Fatal("missing eval builtin")
	}
	ctx := task.NewContext()
	ctx.Programmer = 0
	ctx.Store = store
	return eval, newTestSession(registry).NewExecution(ctx, nil)
}

func TestEvalSourcePreservesEmbeddedAndEmptyLines(t *testing.T) {
	eval, execution := evalSourceBuiltin(t)
	var got []string
	execution.PushEval = func(program *bytecode.Program) types.Result {
		got = program.Source
		return types.Result{Flow: types.FlowEvalPush}
	}
	args := []types.Value{types.NewStr(""), types.NewStr("v = 40;\n"), types.NewStr(""), types.NewStr("return v + 2;")}
	if result := eval(execution, args); result.Flow != types.FlowEvalPush {
		t.Fatalf("eval = %+v, want compiled eval frame", result)
	}
	if want := []string{"", "v = 40;", "", "", "return v + 2;"}; !slices.Equal(got, want) {
		t.Fatalf("compiled source = %q, want %q", got, want)
	}
}

func BenchmarkEvalSourceAssembly(b *testing.B) {
	eval, execution := evalSourceBuiltin(b)
	execution.PushEval = func(*bytecode.Program) types.Result {
		return types.Result{Flow: types.FlowEvalPush}
	}
	args := make([]types.Value, 1024)
	for i := range args {
		args[i] = types.NewStr("value = 42;")
	}
	if result := eval(execution, args); result.Flow != types.FlowEvalPush {
		b.Fatalf("eval = %+v, want compiled eval frame", result)
	}
	b.ReportAllocs()
	for b.Loop() {
		eval(execution, args)
	}
}
