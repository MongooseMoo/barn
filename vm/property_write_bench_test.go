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
