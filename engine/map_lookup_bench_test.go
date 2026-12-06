package engine

import (
	"fmt"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func BenchmarkMapMutationLookup(b *testing.B) {
	for _, tc := range []struct {
		name, key, caseArg string
		size               int
	}{
		{"integer/400", "i", "", 400},
		{"integer/1000", "i", "", 1000},
		{"case-sensitive/400", `"k" + tostr(i)`, ", 1", 400},
	} {
		b.Run(tc.name, func(b *testing.B) {
			runtime := NewRuntime(dbstore.NewStore())
			b.Cleanup(runtime.Stop)
			source := []string{
				"m = []; hits = 0;",
				fmt.Sprintf("for i in [1..%d] k = %s; m[k] = i; if (maphaskey(m, k%s)) hits = hits + 1; endif endfor", tc.size, tc.key, tc.caseArg),
				"return hits;",
			}
			b.ReportAllocs()
			for b.Loop() {
				out := runtime.Eval(types.ObjNothing, source)
				if out.Panic != nil || out.Result.Flow != types.FlowReturn || out.Result.Val.Int() != int64(tc.size) {
					b.Fatalf("lookup workload outcome = %+v, want %d hits", out, tc.size)
				}
			}
		})
	}
}
