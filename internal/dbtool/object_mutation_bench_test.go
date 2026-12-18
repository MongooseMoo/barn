package dbtool

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/config"
)

// objectMutationWorkloads are the 2026-12-18 builtin-vs-Toast corpus lines for
// the builtins that change objects, with the loop count lowered to K.
var objectMutationWorkloads = []struct{ name, setup, body, teardown string }{
	{"chparent", "o = create(#1);", "chparent(o, #1); chparent(o, #2);", "recycle(o);"},
	{"chparents", "o = create(#1);", "chparents(o, {#1}); chparents(o, {#2});", "recycle(o);"},
	{"create_anon", "", "o = create(#1, 1);", ""},
	{"move", "o = create(#1);", "move(o, #2); move(o, #-1);", "recycle(o);"},
	{"add_delete_property", "o = create(#1); add_property(o, \"p\", 1, {player, \"rc\"});", "add_property(o, \"q\", 1, {player, \"r\"}); delete_property(o, \"q\");", "recycle(o);"},
	{"clear_property", "o = create(#1); add_property(o, \"p\", 1, {player, \"rc\"}); c = create(o);", "clear_property(c, \"p\");", "recycle(c); recycle(o);"},
	{"set_player_flag", "o = create(#1);", "set_player_flag(o, 1); set_player_flag(o, 0);", "recycle(o);"},
	{"set_property_info", "o = create(#1); add_property(o, \"p\", 1, {player, \"rc\"});", "set_property_info(o, \"p\", {player, \"rc\"});", "recycle(o);"},
}

// BenchmarkObjectMutationBuiltins reports ns per loop iteration of each
// workload through the same eval path scripts/bench_differ.py times. Set
// BARN_BENCH_DB to a database (bench_differ uses the conformance Test.db) to
// run against it instead of the four-object evalStore fixture.
func BenchmarkObjectMutationBuiltins(b *testing.B) {
	const k = 5000
	for _, w := range objectMutationWorkloads {
		b.Run(w.name, func(b *testing.B) {
			src := fmt.Sprintf("set_thread_mode(0); %s for i in [1..%d]; %s endfor; %s return 1;", w.setup, k, w.body, w.teardown)
			opts := config.DefaultOptions()
			store := evalStore(b)
			if path := os.Getenv("BARN_BENCH_DB"); path != "" {
				loaded, err := LoadStore(path, opts)
				if err != nil {
					b.Fatalf("load %s: %v", path, err)
				}
				store = loaded
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var out, errOut bytes.Buffer
				if err := EvalExpression(&out, &errOut, store, src, opts); err != nil || !strings.Contains(out.String(), "=> 1") {
					b.Fatalf("eval: %v %q %q", err, out.String(), errOut.String())
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*k), "ns/iter")
		})
	}
}
