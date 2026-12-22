package vm

//   go test ./vm -run=^$ -bench=BenchmarkWaifProperty -benchmem

import (
	"strconv"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

var waifPropertyBenchWorkloads = []struct {
	name string
	code string
}{
	// The WAIF holds its own foo; bar is read from the class.
	{"own_read_100k", "w = #0.benchwaif; x = 0; for i in [1..100000]; x = w.foo; endfor; return x;"},
	{"class_read_100k", "w = #0.benchwaif; x = 0; for i in [1..100000]; x = w.bar; endfor; return x;"},
	{"mixed_read_100k", "w = #0.benchwaif; for i in [1..100000]; x = w.Foo + w.bAr; endfor; return x;"},
	{"keyed_read_100k", `for i in [1..100000]; x = #0.bench_map["42"]; endfor; return x;`},
	{"write_100k", "w = #0.benchwaif; for i in [1..100000]; w.foo = i; endfor; return w.foo;"},
	{"write_300k", "w = #0.benchwaif; for i in [1..300000]; w.x = i; endfor; return w.x;"},
	{"write_list1k_1k", "w = #0.benchwaif; v = #0.bench_list; for i in [1..1000]; w.foo = v; endfor; return length(w.foo);"},
	{"write_map500_200", "w = #0.benchwaif; v = #0.bench_map; for i in [1..200]; w.foo = v; endfor; return length(w.foo);"},
}

// BenchmarkWaifProperty runs each workload in a task snapshot transaction, as
// a task does, over a class #0 defining :foo, :bar and :x.
func BenchmarkWaifProperty(b *testing.B) {
	for _, w := range waifPropertyBenchWorkloads {
		b.Run(w.name, func(b *testing.B) {
			prog, registry := compileBench(b, w.code)
			store := newBenchStore(b)
			txn := store.DirectTxn()
			for _, name := range []string{":foo", ":bar", ":x"} {
				if errCode := txn.DefineProperty(0, name, dbstore.NewProperty(types.NewInt(7), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
					b.Fatalf("DefineProperty(%s): %v", name, errCode)
				}
			}
			waif := types.NewWaif(0, 0).SetProperty("foo", types.NewInt(5))
			store.RegisterWaif(0, waif)
			if errCode := txn.DefineProperty(0, "benchwaif", dbstore.NewProperty(waif, 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
				b.Fatalf("DefineProperty(benchwaif): %v", errCode)
			}
			list := make([]types.Value, 1000)
			for i := range list {
				list[i] = types.NewInt(int64(i))
			}
			pairs := make([][2]types.Value, 500)
			for i := range pairs {
				pairs[i] = [2]types.Value{types.NewStr(strconv.Itoa(i)), types.NewInt(int64(i))}
			}
			for name, value := range map[string]types.Value{"bench_list": types.NewList(list), "bench_map": types.NewMap(pairs)} {
				if ec := txn.DefineProperty(0, name, dbstore.NewProperty(value, 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
					b.Fatal(ec)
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
				if w.name == "write_300k" && !res.Val.Identical(types.NewInt(300000)) {
					b.Fatalf("final w.x = %v, want 300000", res.Val)
				}
			}
		})
	}
}

func BenchmarkWaifContainmentMixedMap(b *testing.B) {
	store := dbstore.NewStore()
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	target := types.NewWaif(0, 0)
	pairs := make([][2]types.Value, 32)
	for i := range pairs {
		pairs[i] = [2]types.Value{types.NewInt(int64(i)), types.NewList([]types.Value{types.NewInt(0)})}
	}
	pairs[len(pairs)-1][1] = types.NewList([]types.Value{target})
	input := types.NewMap(pairs)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if found, ec := containsWaif(tx, input, target); ec != types.E_NONE || !found {
			b.Fatalf("containsWaif = %v, %v", found, ec)
		}
	}
}
