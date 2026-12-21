package engine

import (
	"fmt"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// BenchmarkContentsRead runs the full wizard eval from #2421, including moves.
func BenchmarkContentsRead(b *testing.B) {
	for _, tc := range []struct{ objects, reads int }{{30, 100000}, {300, 50000}} {
		b.Run(fmt.Sprintf("%dx%d", tc.objects, tc.reads), func(b *testing.B) {
			source := []string{
				"a = create(#1);",
				fmt.Sprintf("for i in [1..%d]", tc.objects),
				"  move(create(#1), a);",
				"endfor",
				"x = 0;",
				fmt.Sprintf("for i in [1..%d]", tc.reads),
				"  x = x + length(a.contents);",
				"endfor",
				"return x;",
			}
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				store := protectedRedirectStore(b)
				if ec := store.DirectTxn().DefineProperty(1, "fg_ticks", dbstore.NewProperty(types.NewInt(10000000), 2, dbstore.PropRead, false, true)); ec != types.E_NONE {
					b.Fatal(ec)
				}
				rt := NewRuntime(store)
				b.StartTimer()
				out := rt.Eval(2, source)
				b.StopTimer()
				rt.Stop()
				if out.Result.Flow != types.FlowReturn || !out.Result.Val.Equal(types.NewInt(int64(tc.objects*tc.reads))) {
					b.Fatalf("contents eval: %+v", out)
				}
				b.StartTimer()
			}
		})
	}
}
