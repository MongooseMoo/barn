package engine

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func BenchmarkOrderCosts(b *testing.B) {
	rt := NewRuntime(dbstore.NewStore())
	b.Cleanup(rt.Stop)
	for _, tc := range []struct {
		name string
		code []string
		want int64
	}{
		{"map-first", []string{
			"m = []; for i in [1..500] m[i] = i; endfor",
			"c = 0; for i in [1..2000] c = c + (1 in m); endfor return c;",
		}, 2000},
		{"uppercase-order", []string{
			`a = "Alpha_String_Value_123456"; b = "Alpha_String_Value_123457";`,
			"c = 0; for i in [1..10000] if (a < b) c = c + 1; endif endfor return c;",
		}, 10000},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out := rt.Eval(types.ObjNothing, tc.code)
				if out.Panic != nil || out.Result.Flow != types.FlowReturn || out.Result.Val.Int() != tc.want {
					b.Fatalf("result = %+v, want %d", out, tc.want)
				}
			}
		})
	}
}
