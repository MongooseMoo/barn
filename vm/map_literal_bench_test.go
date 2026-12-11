package vm

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func BenchmarkMapLiteral(b *testing.B) {
	for _, count := range []int{1, 4, 16, 17, 64} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			pairs := make([]string, count)
			for i := range pairs {
				pairs[i] = fmt.Sprintf(`"key%d" -> x`, i)
			}
			// Build several maps per VM entry to amortize frame setup.
			const repeats = 100
			source := fmt.Sprintf(`x = 42; for i in [1..%d] m = [%s]; endfor return m;`, repeats, strings.Join(pairs, ", "))
			program, registry := compileBench(b, source)
			store := newBenchStore(b)
			machine := NewVM(store, newTestSession(registry))
			machine.Context = task.NewContext()
			machine.Context.Store = store
			machine.Task = task.NewState(1, 0, machine.Context.TicksRemaining, 1)
			b.ReportAllocs()
			for b.Loop() {
				machine.Ticks = 0
				result := machine.Run(program)
				if result.Flow != types.FlowReturn || result.Val.Type() != types.TYPE_MAP || result.Val.Len() != count {
					b.Fatalf("expected %d entries, got %+v", count, result)
				}
			}
		})
	}
}
