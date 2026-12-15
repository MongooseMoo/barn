package builtins

import (
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Exercise both a stable working set and churn beyond the visible stats cache.
func BenchmarkSharedPcreLookup(b *testing.B) {
	for _, n := range []int{4, 64} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			var stats pcreStatsCache
			patterns := make([]string, n)
			for i := range patterns {
				patterns[i] = "item" + strconv.Itoa(i)
				if _, err := cachedPCREPattern(patterns[i], true); err != nil {
					b.Fatal(err)
				}
			}
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				i := 0
				for pb.Next() {
					pattern := patterns[i%n]
					_, err := cachedPCREPattern(pattern, true)
					stats.recordLookup(pattern, true, err == nil)
					i++
				}
			})
		})
	}
}

func BenchmarkCommandBuiltins(b *testing.B) {
	ctx := newTestExecution()
	literal := strings.Repeat("ordinary command text ", 32)
	items := make([]types.Value, 256)
	for i := range items {
		items[i] = types.NewStr("item" + strconv.Itoa(i))
	}
	list := types.NewList(items)
	subject := types.NewStr("abc")
	match := buildMatchResult(subject, types.NewCharView(subject), []int{0, 3})
	for _, tc := range []struct {
		name string
		fn   func(*Execution, []types.Value) types.Result
		args []types.Value
	}{
		{"replace", builtinPcreReplace, []types.Value{types.NewStr("abc"), types.NewStr("s/b/z/g")}},
		{"binary", builtinEncodeBinary, []types.Value{types.NewStr(literal + "~")}},
		{"substitute", builtinSubstitute, []types.Value{types.NewStr(literal + "%0"), match}},
		{"setadd", builtinSetadd, []types.Value{list, types.NewStr("ITEM255")}},
		{"setremove", builtinSetremove, []types.Value{list, types.NewInt(200)}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			if res := tc.fn(ctx, tc.args); res.Error != types.E_NONE {
				b.Fatal(res.Error)
			}
			for b.Loop() {
				tc.fn(ctx, tc.args)
			}
		})
	}
}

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
