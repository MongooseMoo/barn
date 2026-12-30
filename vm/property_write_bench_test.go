package vm

//   go test ./vm -run=^$ -bench=BenchmarkPropertyWrite -benchmem

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

var propertyWriteBenchWorkloads = []struct {
	name string
	code string
}{
	// The bench_differ workloads of issue #1255.
	{"defined_100k", "for i in [1..100000]; #0.bp_w = i; endfor; return #0.bp_w;"},
	{"map_key_rw_50k", `x = 0; for i in [1..50000]; #0.bp_m["a"] = i; x = #0.bp_m["a"]; endfor; return x;`},
	// Every write after the first is elided: the slot already holds 7.
	{"same_value_100k", "for i in [1..100000]; #0.bp_w = 7; endfor; return #0.bp_w;"},
	{"dynamic_100k", `for i in [1..100000]; #0.("bp_w") = i; endfor; return #0.bp_w;`},
	{"name_100k", `s=#0.name; for i in [1..100000] #0.name=s; endfor return #0.name;`},
	{"new_read_100k", `add_property(#0,"fresh",0,{#0,"rw"}); for i in [1..100000] x=#0.fresh; endfor return x;`},
	{"new_write_100k", `add_property(#0,"fresh",0,{#0,"rw"}); for i in [1..100000] #0.fresh=i; endfor return #0.fresh;`},
	{"indexed_100k", `#0.bp_w={0,0}; for i in [1..100000] #0.bp_w[2]=i; endfor return #0.bp_w;`},
	{"nested_100k", `#0.bp_w={0,{0,0}}; for i in [1..100000] #0.bp_w[2][1]=i; endfor return #0.bp_w;`},
	{"observe_100k", `s=0; for i in [1..100000] #0.bp_w=i; s=s+#0.bp_w; endfor return s;`},
	{"changing_50k", `o=#0; s=0; for i in [1..50000] n=i%2 ? "bp_w" | "bp_m"; o.(n)=i; s=s+o.(n); endfor return s;`},
	{"alias_30k", `o=#0; o.bp_w={{0,0},{0,0}}; i=0; s=0; while (i<30000) i=i+1; j=1+i%2; before=o.bp_w; v=(o.bp_w[j][j]=i); s=s+before[j][j]+o.bp_w[j][j]+v; endwhile return s;`},
}

// BenchmarkPropertyWrite runs each workload in a task snapshot transaction, as
// a task does, writing properties #0 defines.
func BenchmarkPropertyWrite(b *testing.B) {
	for _, w := range propertyWriteBenchWorkloads {
		b.Run(w.name, func(b *testing.B) {
			prog, registry := compileBench(b, w.code)
			store := newBenchStore(b)
			txn := store.DirectTxn()
			props := map[string]types.Value{
				"bp_w": types.NewInt(0),
				"bp_m": types.NewMap([][2]types.Value{
					{types.NewStr("a"), types.NewInt(1)},
					{types.NewStr("b"), types.NewInt(2)},
					{types.NewStr("c"), types.NewInt(3)},
				}),
			}
			for name, value := range props {
				if errCode := txn.DefineProperty(0, name, dbstore.NewProperty(value, 0, dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
					b.Fatalf("DefineProperty(%s): %v", name, errCode)
				}
			}
			setTestWizardFlag(store, testWizardProgrammer, true)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ctx := task.NewContext()
				ctx.Programmer = testWizardProgrammer
				ctx.Store = store
				ctx.TicksRemaining = 1 << 60
				ctx.StoreTxn = store.BeginSnapshot(0)
				m := NewVM(store, newTestSession(registry))
				m.Context = ctx
				m.Task = task.NewState(1, types.ObjID(0), ctx.TicksRemaining, 1)
				m.TickLimit = 1 << 60
				res := m.Run(prog)
				ctx.StoreTxn.Release()
				if res.Flow == types.FlowException {
					b.Fatalf("%s raised: %v", w.name, res.Error)
				}
			}
		})
	}
}
