package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// mongooseURLPattern is $url_utils.url_re, which Mongoose runs on every say.
const mongooseURLPattern = `(?:\w+://|www\.)[^ ,.?!#%=+][^ ]*(?<![.,;:!?)])`

// BenchmarkPcreMatch measures pcre_match on the workloads of issue #1297.
// newTestExecution has no transaction, so server option reads are not timed.
func BenchmarkPcreMatch(b *testing.B) {
	long := strings.Repeat("lorem ipsum dolor sit amet ", 33) + "END_4242"
	cases := []struct {
		name, subject, pattern string
		caseMatters, findAll   int64
	}{
		{"ShortASCII_Single", "the quick brown fox jumps over the lazy dog 12345", `([a-z]+) ([0-9]+)`, 0, 0},
		{"LongASCII_Single", long, `END_([0-9]+)`, 1, 0},
		{"LongASCII_Single_CI", long, `END_([0-9]+)`, 0, 0},
		{"ShortASCII_NoMatch", "the quick brown fox jumps over the lazy dog", `END_([0-9]+)`, 1, 1},
		{"ShortASCII_NoMatch_CI", "the quick brown fox jumps over the lazy dog", `xyz[0-9]+`, 0, 1},
		{"ShortASCII_FindAll", "a1 b22 c333 d4444 e55555 f666666 g7777777 h88888888", `([a-z])([0-9]+)`, 1, 1},
		{"MongooseURL_NoMatch", "I think we should head north to the market before it closes, what do you all think?", mongooseURLPattern, 0, 1},
		{"MongooseURL_Match", "have a look at https://example.com/some/page.html and tell me what you think", mongooseURLPattern, 0, 1},
		{"NonASCII_Single", "the quick brown fox jumps over the lazy dög 12345", `([a-z]+) ([0-9]+)`, 0, 0},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			ctx := newTestExecution()
			args := []types.Value{types.NewStr(c.subject), types.NewStr(c.pattern), types.NewInt(c.caseMatters), types.NewInt(c.findAll)}
			if res := builtinPcreMatch(ctx, args); res.Error != types.E_NONE {
				b.Fatalf("pcre_match: %v", res.Error)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				builtinPcreMatch(ctx, args)
			}
		})
	}
}
