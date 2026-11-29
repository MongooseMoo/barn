package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// BenchmarkRmatch covers both rmatch search paths: patterns that run one
// greedy-prefix search, and patterns (begin-of-line, word boundary) or
// non-ASCII subjects that scan suffixes.
func BenchmarkRmatch(b *testing.B) {
	short := "The quick brown fox 1234 jumps over"
	long := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 230) // ~10 KB
	cases := []struct {
		name, subject, pattern string
	}{
		{"short/literal", short, "o"},
		{"short/class", short, "[0-9]+"},
		{"short/capture", short, "%(o%)%(v%)"},
		{"short/none", short, "zzz"},
		{"short/bol", short, "^The"},
		{"short/word", short, "%bfox%b"},
		{"short/extended", short, "%<fox%>"},
		{"short/candidates_hit_start", "ax" + strings.Repeat("a", 33), "a.*x"},
		{"mid/candidates_hit_start", "ax" + strings.Repeat("a", 300), "a.*x"},
		{"mid/literal_start", "needle" + long[:300], "needle"},
		{"long/literal_end", long, "dog"},
		{"long/literal_start", "needle" + long, "needle"},
		{"long/none", long, "zzz"},
		{"long/word_end", long, "%bdog%b"},
		{"long/bol_none", long, "^zzz"},
		{"long/unicode_end", "é" + long, "dog"},
		{"long/candidates_hit_start", "ax" + strings.Repeat("a", 10000), "a.*x"},
		{"long/candidates_none", strings.Repeat("ab", 5000), "a.*z"},
		{"long/extended_end", long, "%<dog%>"},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			ctx := newTestExecution()
			args := []types.Value{types.NewStr(tc.subject), types.NewStr(tc.pattern)}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if result := admitTestBuiltin("rmatch", ctx, args); result.Flow != types.FlowNormal {
					b.Fatalf("rmatch flow = %v, error = %v", result.Flow, result.Error)
				}
			}
		})
	}
}
