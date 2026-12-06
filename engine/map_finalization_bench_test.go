package engine

import (
	"fmt"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func BenchmarkWaifMapMutation(b *testing.B) {
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagRead | dbstore.FlagWrite)
	if err := store.Add(root.Build()); err != nil {
		b.Fatal(err)
	}
	rt := NewRuntime(store)
	b.Cleanup(rt.Stop)
	setup := rt.Eval(0, []string{
		"c = create(#-1);",
		`add_verb(c, {#0, "rxd", "make"}, {"this", "none", "this"});`,
		`set_verb_code(c, "make", {"return new_waif();"});`,
		`add_property(#0, "waif_map_bench_class", c, {#0, "rw"});`,
		"return c;",
	})
	if setup.Panic != nil || setup.Result.Flow != types.FlowReturn || setup.Result.Val.Type() != types.TYPE_OBJ {
		b.Fatalf("WAIF class setup: %+v", setup)
	}
	for _, size := range []int{100, 1000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			source := []string{
				"w = #0.waif_map_bench_class:make();",
				"m = [];",
				fmt.Sprintf("for i in [1..%d] m[i] = w; endfor", size),
				fmt.Sprintf("return {length(m), m[%d] == w};", size),
			}
			b.ReportAllocs()
			for b.Loop() {
				out := rt.Eval(0, source)
				if out.Panic != nil || out.Result.Flow != types.FlowReturn || out.Result.Val.Type() != types.TYPE_LIST ||
					out.Result.Val.Get(1).Int() != int64(size) || !out.Result.Val.Get(2).Truthy() {
					b.Fatalf("WAIF map construction: %+v", out)
				}
			}
		})
	}
}
