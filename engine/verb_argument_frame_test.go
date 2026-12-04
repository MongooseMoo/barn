package engine

import "testing"

const argumentFrameSetup = `
add_verb(#0, {player, "rxd", "leaf"}, {"this", "none", "this"});
set_verb_code(#0, "leaf", {"return args;"});
add_verb(#0, {player, "rxd", "nested"}, {"this", "none", "this"});
set_verb_code(#0, "nested", {"return {this:leaf(8, 9), args};"});
add_verb(#0, {player, "rxd", "ignored"}, {"this", "none", "this"});
set_verb_code(#0, "ignored", {"return 1;"});`

func TestVerbArgumentFramesKeepDistinctNestedValues(t *testing.T) {
	runMidTask(t, argumentFrameSetup,
		`return {#0:leaf(1), #0:nested(2, 3), #0:leaf(4, 5, 6)};`,
		"{{1}, {{8, 9}, {2, 3}}, {4, 5, 6}}")
}

func BenchmarkVerbArgumentFrame(b *testing.B) {
	for _, workload := range []struct{ name, source string }{
		{"one", `for i in [1..100] #0:leaf(i); endfor return 1;`},
		{"nested", `for i in [1..100] #0:nested(i, 2); endfor return 1;`},
		{"unused", `for i in [1..100] #0:ignored(i, 2); endfor return 1;`},
	} {
		b.Run(workload.name, func(b *testing.B) {
			runtime := NewRuntime(protectedRedirectStore(b))
			defer runtime.Stop()
			if got := runtime.EvalCommandOutput(2, argumentFrameSetup+"return 1;"); got != "{1, 1}" {
				b.Fatalf("setup: %s", got)
			}
			b.ReportAllocs()
			for b.Loop() {
				if got := runtime.EvalCommandOutput(2, workload.source); got != "{1, 1}" {
					b.Fatalf("got %s", got)
				}
			}
		})
	}
}
