package vm

import (
	"fmt"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func BenchmarkVerbCallShapes(b *testing.B) {
	store := newBenchStore(b)
	for _, id := range []types.ObjID{1, 2} {
		builder := dbstore.NewObjectBuilder(id)
		builder.SetParents([]types.ObjID{id - 1})
		if err := store.Add(builder.Build()); err != nil {
			b.Fatal(err)
		}
	}
	for _, verb := range []struct {
		obj  types.ObjID
		name string
		code string
	}{
		{1, "v0", "return length(args);"},
		{1, "unused", "return 17;"},
		{1, "with_command", "dobj = #1; return this:relay();"},
		{1, "relay", "return this:inner();"},
		{1, "inner", "return this:unused();"},
		{1, "score", "return args[1] * 3 + args[2];"},
		{1, "total", "n = 0; for j in [1..3] n = n + this:score(j, args[1]); endfor return n;"},
		{1, "branch", "if (args[1] < 0) return 0; endif return args[1];"},
		{1, ":waif", "return this.foo;"},
		{1, "poly", "return 2;"},
		{1, "getter", "return this.benchprop;"},
		{1, "outer", "return this:v2(args[1], 1) + 2;"},
		{1, "ordinary", "a = args[1]; return a + 1;"},
		{2, "poly", "return 3;"},
		{1, "v1", "return args[1];"},
		{1, "v2", "return args[1] + args[2];"},
		{1, "v3", "return args[1] + args[2] + args[3];"},
		{2, "v1", "return pass(args[1]);"},
	} {
		if _, ec := store.AddVerb(verb.obj, dbstore.NewVerb([]string{verb.name}, 0,
			dbstore.VerbExecute|dbstore.VerbDebug, dbstore.VerbArgs{}, []string{verb.code})); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	txn := store.DirectTxn()
	waif := types.NewWaif(1, 0)
	store.RegisterWaif(1, waif)
	if ec := txn.DefineProperty(1, ":foo", dbstore.NewProperty(types.NewInt(9), 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
		b.Fatal(ec)
	}
	if ec := txn.DefineProperty(0, "benchwaif", dbstore.NewProperty(waif, 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
		b.Fatal(ec)
	}
	for _, workload := range []struct {
		name, call string
		want       int64
	}{
		{"zero", "#1:v0()", 0},
		{"computed", `#1:("v1")(i)`, 100000},
		{"getter", "#1:getter()", 42},
		{"outer", "#1:outer(i)", 100003},
		{"ordinary", "#1:ordinary(i)", 100001},
		{"unused", "#1:unused(i, 1)", 17},
		{"nested_command", "#1:with_command()", 17},
		{"nested_score", "#1:total(i)", 300018},
		{"branch", "#1:branch(i)", 100000},
		{"one", "#1:v1(i)", 100000},
		{"while_one", "#1:v1(i)", 100000},
		{"while_local", "#1:ordinary(i)", 100001},
		{"while_outer", "#1:outer(i)", 100003},
		{"while_pass", "#2:v1(i)", 100000},
		{"two", "#1:v2(i, 1)", 100001},
		{"three", "#1:v3(i, 1, 2)", 100003},
		{"pass_one", "#2:v1(i)", 100000},
		{"waif", "#0.benchwaif:waif()", 9},
		{"alternating", "{#1, #2}[i % 2 + 1]:poly()", 2},
	} {
		b.Run(workload.name, func(b *testing.B) {
			source := fmt.Sprintf("for i in [1..1000] r = %s; endfor for i in [1..100000] r = %s; endfor return r;", workload.call, workload.call)
			if strings.HasPrefix(workload.name, "while_") {
				source = fmt.Sprintf("i=0; while(i<1000) i=i+1; r=%s; endwhile i=0; while(i<100000) i=i+1; r=%s; endwhile return r;", workload.call, workload.call)
			}
			prog, registry := compileBench(b, source)
			session := newTestSession(registry)
			b.ReportAllocs()
			for b.Loop() {
				tx := store.BeginSnapshot(0)
				ctx := task.NewContext()
				ctx.StoreTxn = tx
				ctx.TicksRemaining = 100000000
				machine := NewVM(store, session)
				machine.Context = ctx
				machine.Task = task.NewState(1, 0, ctx.TicksRemaining, 1)
				machine.TickLimit = ctx.TicksRemaining
				result := machine.Run(prog)
				tx.Release()
				if result.Flow != types.FlowReturn || result.Val.Int() != workload.want {
					b.Fatalf("result = %+v, want %d", result, workload.want)
				}
			}
		})
	}
}
