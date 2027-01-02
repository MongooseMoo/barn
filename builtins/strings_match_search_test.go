package builtins

import (
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

var matchSearchSubject = strings.Repeat("The quick brown Fox jumps, 42; ", 256)

func TestMatchSearchFirstBytes(t *testing.T) {
	warm := func(re *mooRegexp) {
		for range 2 {
			if _, err := re.find(matchSearchSubject); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, pattern := range []string{"zebra", "z[a-z]*q", "%(zoo%|zap%)"} {
		re, err := cachedMOOPattern(pattern, false, false)
		if err != nil {
			t.Fatal(err)
		}
		warm(re)
		first := re.firstBytes
		if first == nil || !first['Z'] || !first['z'] || re.firstCandidate(matchSearchSubject) != len(matchSearchSubject) {
			t.Errorf("%q should admit Z and z and skip the entire issue #2424 subject", pattern)
		}
	}
	digits, err := cachedMOOPattern("[0-9][0-9][0-9]", false, false)
	if err != nil {
		t.Fatal(err)
	}
	warm(digits)
	if digits.firstBytes == nil || digits.firstCandidate(matchSearchSubject+"123") != len(matchSearchSubject) {
		t.Error("expected to skip every 42 before the first three-digit run")
	}
}

func TestMatchSearchCaptureLayout(t *testing.T) {
	for _, tc := range []struct {
		subject, pattern string
		want             []int
	}{
		{"aba", "%(%(a%)c%|ab%)", []int{0, 2, 0, 2, 0, 1}},
		{"aba", "%<%(%(a%)c%|ab%)%2", []int{0, 3, 0, 2, 0, 1}},
		{"9B KA ß B_.ÉBK%a.a9", "%(b*%)[ab]%|", []int{0, 0, 0, 0}},
		{matchSearchSubject + "ZAP", "%(zoo%)%|%(zap%)", []int{7936, 7939, -1, -1, 7936, 7939}},
	} {
		re, err := cachedMOOPattern(tc.pattern, false, false)
		if err != nil {
			t.Fatal(err)
		}
		got, err := re.findMatch(tc.subject)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%q indices = %v, %v, want %v", tc.pattern, got, err, tc.want)
		}
	}
}

func TestMatchSearchAgainstFullSubject(t *testing.T) {
	check := func(subject, pattern string, sensitive bool) {
		t.Helper()
		re, err := cachedMOOPattern(pattern, sensitive, false)
		if err != nil || re.extended != nil {
			return // Only valid RE2 patterns use the forward scan.
		}
		want := re.FindStringSubmatchIndex(subject)
		if _, err := re.find(subject); err != nil {
			t.Fatal(err)
		}
		got, err := re.find(subject)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("match(%q, %q, %t) = %v, %v; full search = %v", subject, pattern, sensitive, got, err, want)
		}
	}
	for _, tc := range []struct{ subject, pattern string }{
		{matchSearchSubject, "zebra"},
		{matchSearchSubject + "ZAP", "%(zoo%)%|%(zap%)"},
		{matchSearchSubject + "123", "[0-9][0-9][0-9]"},
		{"éxZebra\nZebra", "^zebra"},
		{"xxZebra", "^zebra"},
		{"xxKite", "%(k%)ite"},
		{"xxaKite", "akite"},
		{"xxabKite", "abkite"},
		{"xxbBear", "bear"},
		{"xxbe", "bear"},
		{"xx\xff!", "�!"},
		{"xxZebra", "z*"},
		{"xxZebra", "a?z"},
		{"xyz", "$"},
	} {
		check(tc.subject, tc.pattern, false)
		check(tc.subject, tc.pattern, true)
	}
	r := rand.New(rand.NewSource(2424))
	for range 5000 {
		check(randomRmatchSubject(r, 24), randomRmatchPattern(r), r.Intn(2) == 0)
	}
}

func TestMatchCold(t *testing.T) {
	resetRegexpCacheForTest()
	args := []types.Value{types.NewStr("the quick brown fox"), types.NewStr("fox1")}
	if got := builtinMatch(nil, args); !got.IsNormal() || !got.Val.Equal(types.NewEmptyList()) || regexpCacheLenForTest() != 0 {
		t.Error("a plain ASCII search compiled a regular expression")
	}
	args[1] = types.NewStr("FOX")
	want := buildMatchResult(args[0], types.NewCharView(args[0]), []int{16, 19})
	if got := builtinMatch(nil, args); !got.IsNormal() || !got.Val.Equal(want) {
		t.Errorf("case folded literal = %v, want %v", got, want)
	}
	if got := builtinMatch(nil, append(args, types.NewInt(1))); !got.Val.Equal(types.NewEmptyList()) {
		t.Error("case-sensitive search matched FOX")
	}
	key := regexpCacheKey{pattern: "%(foo%|bar%)1.*x"}
	args[1] = types.NewStr(key.pattern)
	for attempt := 1; attempt <= 2; attempt++ {
		if !builtinMatch(nil, args).IsNormal() {
			t.Fatal("match failed")
		}
		entry, ok := loadRegexpCacheEntry(key)
		if !ok || (entry.moo.firstBytes != nil) != (attempt == 2) {
			t.Fatalf("unexpected scan analysis on attempt %d", attempt)
		}
	}
}

func BenchmarkMatchCold(b *testing.B) {
	for _, tc := range []struct{ name, prefix, suffix string }{
		{"literal", "fox", ""}, {"alternation", "%(foo%|bar%)", ".*x"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			args := []types.Value{types.NewStr("the quick brown fox"), {}}
			for i := 0; b.Loop(); i++ {
				args[1] = types.NewStr(tc.prefix + strconv.Itoa(i) + tc.suffix)
				builtinMatch(nil, args)
			}
		})
	}
}

func BenchmarkMatchSearch(b *testing.B) {
	long := matchSearchSubject
	short := long[:75] + "bear"
	for _, tc := range []struct{ name, subject, pattern string }{
		{"long/miss", long, "zebra"},
		{"long/class", long, "z[a-z]*q"},
		{"long/alternation", long, "%(zoo%|zap%)"},
		{"long/digits", long, "[0-9][0-9][0-9]"},
		{"long/late", long + "Zebra", "zebra"},
		{"long/early", long, "the"},
		{"short/miss", short, "zebra"},
		{"short/url", short, "https?://[^ ]+"},
		{"short/late", short, "bear"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			benchStringBuiltin(b, builtinMatch, types.NewStr(tc.subject), types.NewStr(tc.pattern))
		})
	}
	b.Run("long/sensitive", func(b *testing.B) {
		benchStringBuiltin(b, builtinMatch, types.NewStr(long), types.NewStr("zebra"), types.NewInt(1))
	})
}
