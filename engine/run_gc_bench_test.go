package engine

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
)

// BenchmarkRunGCEval times run_gc() through the eval path with no anonymous
// objects, the case bench_differ's run_gc workload measures.
func BenchmarkRunGCEval(b *testing.B) {
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser)
	if err := store.Add(root.Build()); err != nil {
		b.Fatal(err)
	}
	rt := NewRuntime(store)
	defer rt.Stop()
	const program = "for i in [1..100]; run_gc(); endfor; return 1;"
	if line := rt.EvalCommandOutput(0, program); line != "{1, 1}" {
		b.Fatalf("run_gc loop = %q", line)
	}
	b.ResetTimer()
	for b.Loop() {
		rt.EvalCommandOutput(0, program)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*100), "ns/run_gc")
}
