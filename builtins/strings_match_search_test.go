package builtins

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

var matchSearchSubject = strings.Repeat("The quick brown Fox jumps, 42; ", 256)

func TestMatchSearchFirstBytes(t *testing.T) {
	for _, pattern := range []string{"zebra", "z[a-z]*q", "%(zoo%|zap%)"} {
		re, err := cachedMOOPattern(pattern, false, false)
		if err != nil {
			t.Fatal(err)
		}
		first := re.firstBytes
		if first == nil || !first['Z'] || !first['z'] || re.firstCandidate(matchSearchSubject) != len(matchSearchSubject) {
			t.Errorf("%q should admit Z and z and skip the entire issue #2424 subject", pattern)
		}
	}
	digits, err := cachedMOOPattern("[0-9][0-9][0-9]", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if digits.firstBytes == nil || digits.firstCandidate(matchSearchSubject+"123") != len(matchSearchSubject) {
		t.Error("expected to skip every 42 before the first three-digit run")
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
