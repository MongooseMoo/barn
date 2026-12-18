package dbtool

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MongooseMoo/barn/config"
)

// BenchmarkObjectScanBuiltins times the object-scan builtins the way
// scripts/bench_differ.py does: an eval task over Test.db calling each
// builtin in a MOO loop. Divide ns/op by the loop count for ns per call.
func BenchmarkObjectScanBuiltins(b *testing.B) {
	// BARN_SCAN_BENCH_DB names another database, such as the conformance
	// suite's Test.db that bench_differ uses.
	path := filepath.Join("..", "..", "Test.db")
	if env := os.Getenv("BARN_SCAN_BENCH_DB"); env != "" {
		path = env
	}
	if _, err := os.Stat(path); err != nil {
		b.Skipf("Test.db: %v", err)
	}
	options := config.DefaultOptions()
	store, err := LoadStore(path, options)
	if err != nil {
		b.Fatal(err)
	}
	session, err := NewEvalSession(store, options)
	if err != nil {
		b.Fatal(err)
	}
	defer session.Close()
	for _, bench := range []struct{ name, call string }{
		{"players", "players()"},
		{"locate_by_name", "locate_by_name(\"Wizard\")"},
		{"recycled_objects", "recycled_objects()"},
		{"next_recycled_object", "next_recycled_object()"},
		{"owned_objects", "owned_objects(#3)"},
	} {
		source := []string{"for i in [1..1000]; x = " + bench.call + "; endfor; return 1;"}
		b.Run(bench.name+"_x1000", func(b *testing.B) {
			for b.Loop() {
				outcome, err := session.eval(source)
				if err != nil || !completed(outcome) {
					b.Fatalf("%s: %v %v", bench.call, err, resultLine(outcome))
				}
			}
		})
	}
}
