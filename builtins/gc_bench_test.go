package builtins

import "testing"

func BenchmarkRunGCBuiltin(b *testing.B) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	for b.Loop() {
		if result := builtinRunGC(ctx, nil); !result.IsNormal() {
			b.Fatalf("run_gc() = %+v", result)
		}
	}
}
