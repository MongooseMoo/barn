package builtins

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// masterRmatchForTest is builtinRmatch's search as it was before the backward
// scan with first-byte skipping: a suffix scan without skipping for
// suffix-context patterns and non-ASCII subjects, and one greedy-prefix search
// otherwise. The differential test holds the current builtin to its results.
func masterRmatchForTest(subject, pattern string, caseSensitive bool) types.Result {
	subjectValue := types.NewStr(subject)
	view := types.NewCharView(subjectValue)
	re, requiresSuffixScan, err := cachedMOORightmostPattern(pattern, caseSensitive)
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	if !requiresSuffixScan && re.extended == nil && strings.IndexFunc(subject, func(r rune) bool { return r >= 128 }) >= 0 {
		re, err = cachedMOOPattern(pattern, caseSensitive, true)
		if err != nil {
			return types.Err(types.E_INVARG)
		}
		requiresSuffixScan = true
	}
	if requiresSuffixScan {
		for k := view.Len(); k >= 0; k-- {
			i := view.ByteOffset(k)
			loc := re.FindStringSubmatchIndex(subject[i:])
			if loc == nil {
				continue
			}
			for j, idx := range loc {
				if idx >= 0 {
					loc[j] += i
				}
			}
			return types.Ok(buildMatchResult(subjectValue, view, loc))
		}
		return types.Ok(types.NewList([]types.Value{}))
	}
	loc, err := re.find(subject)
	if err != nil {
		return types.Err(types.E_QUOTA)
	}
	if loc == nil {
		return types.Ok(types.NewList([]types.Value{}))
	}
	if re.extended != nil {
		return types.Ok(buildMatchResult(subjectValue, view, loc))
	}
	loc[0], loc[1] = loc[2], loc[3]
	copy(loc[2:], loc[4:])
	loc = loc[:len(loc)-2]
	return types.Ok(buildMatchResult(subjectValue, view, loc))
}

var rmatchDiffSubjectPieces = []string{
	"a", "b", "A", "B", "ab", "x", "_", "0", "9", " ", "\n", ".", "%", "é", "É", "\xff", "\xc3", "K", "K", "ß",
}

var rmatchDiffPatternPieces = []string{
	"a", "b", "A", "ab", "x", "0", "k", "é", " ", ".", ".*", "a*", "b+", "a?", "[ab]", "[^a]", "[a-z]", "[0-9]+",
	"%w", "%W", "%b", "%B", "%.", "%(a%)", "%(b*%)", "%(.%)", "%|", "%(a%|b%)", "%<", "%>", "%1", "$", "^",
}

func randomRmatchSubject(r *rand.Rand, maxPieces int) string {
	var b strings.Builder
	for n := r.Intn(maxPieces + 1); n > 0; n-- {
		b.WriteString(rmatchDiffSubjectPieces[r.Intn(len(rmatchDiffSubjectPieces))])
	}
	return b.String()
}

func randomRmatchPattern(r *rand.Rand) string {
	var b strings.Builder
	for n := 1 + r.Intn(4); n > 0; n-- {
		b.WriteString(rmatchDiffPatternPieces[r.Intn(len(rmatchDiffPatternPieces))])
	}
	return b.String()
}

func TestBuiltinRmatchMatchesPreviousSearchOnRandomInputs(t *testing.T) {
	r := rand.New(rand.NewSource(1262))
	ctx := newTestExecution()
	check := func(subject, pattern string, caseSensitive bool) {
		t.Helper()
		args := []types.Value{types.NewStr(subject), types.NewStr(pattern)}
		if caseSensitive {
			args = append(args, types.NewInt(1))
		}
		got := admitTestBuiltin("rmatch", ctx, args)
		want := masterRmatchForTest(subject, pattern, caseSensitive)
		if got.Flow != want.Flow || got.Error != want.Error || (got.Flow == types.FlowNormal && got.Val.String() != want.Val.String()) {
			t.Fatalf("rmatch(%q, %q, %v) = %v %v %s, want %v %v %s", subject, pattern, caseSensitive,
				got.Flow, got.Error, got.Val, want.Flow, want.Error, want.Val)
		}
	}
	for i := 0; i < 20000; i++ {
		check(randomRmatchSubject(r, 12), randomRmatchPattern(r), r.Intn(2) == 0)
	}
	// Long subjects exhaust the scan budget and take the greedy-prefix search.
	for i := 0; i < 200; i++ {
		check(randomRmatchSubject(r, 3000), randomRmatchPattern(r), r.Intn(2) == 0)
	}
}

func TestBuiltinRmatchBudgetFallbackKeepsResult(t *testing.T) {
	ctx := newTestExecution()
	tests := []struct{ subject, pattern string }{
		// Every 'a' is a candidate start that fails only at the end, so the
		// scan gives up and the greedy-prefix search finds the match at 1.
		{"ax" + strings.Repeat("a", 20000), "a.*x"},
		{strings.Repeat("ab", 10000), "a.*z"},
		{"needle" + strings.Repeat("n", 20000), "needle"},
		{"ax" + strings.Repeat("\xffa", 10000), "a.*x"},
	}
	for _, tc := range tests {
		got := admitTestBuiltin("rmatch", ctx, []types.Value{types.NewStr(tc.subject), types.NewStr(tc.pattern)})
		want := masterRmatchForTest(tc.subject, tc.pattern, false)
		if got.Flow != types.FlowNormal || got.Val.String() != want.Val.String() {
			t.Errorf("rmatch(<%d bytes>, %q) = %s, want %s", len(tc.subject), tc.pattern, got.Val, want.Val)
		}
	}
}

func TestRegexpFirstBytes(t *testing.T) {
	tests := []struct {
		pattern string
		admit   string
		reject  string
		empty   bool
	}{
		{pattern: `\A(?:(?m)abc)`, admit: "a", reject: "Abc\n"},
		{pattern: `\A(?:(?i)(?m)abc)`, admit: "aA", reject: "bc"},
		{pattern: `\A(?:(?i)(?m)k)`, admit: "kK\x80\xe2\xff", reject: "j"},
		{pattern: `\A(?:(?m)[0-9]+)`, admit: "0123456789", reject: "a "},
		{pattern: `\A(?:(?m)^x|\by)`, admit: "xy", reject: "z"},
		{pattern: `\A(?:(?m).)`, admit: "a\x00\xff", reject: "\n"},
		{pattern: `\A(?:(?m)é)`, admit: "\xc3\xff", reject: "e"},
		{pattern: `\A(?:(?m)a*)`, empty: true},
		{pattern: `\A(?:(?m)$)`, empty: true},
	}
	for _, tc := range tests {
		re := &mooRegexp{}
		setAnchoredScanFacts(re, tc.pattern)
		first := re.firstBytes
		if tc.empty {
			if first != nil {
				t.Errorf("regexpFirstBytes(%q) = non-nil, want nil for a pattern matching empty", tc.pattern)
			}
			continue
		}
		if first == nil {
			t.Fatalf("regexpFirstBytes(%q) = nil", tc.pattern)
		}
		for i := 0; i < len(tc.admit); i++ {
			if !first[tc.admit[i]] {
				t.Errorf("regexpFirstBytes(%q) rejects %q", tc.pattern, tc.admit[i])
			}
		}
		for i := 0; i < len(tc.reject); i++ {
			if first[tc.reject[i]] {
				t.Errorf("regexpFirstBytes(%q) admits %q", tc.pattern, tc.reject[i])
			}
		}
	}
}

func TestAnchoredScanFactsMaxLen(t *testing.T) {
	tests := []struct {
		pattern string
		want    int
	}{
		{`\A(?:(?m)abc)`, 3},
		{`\A(?:(?i)(?m)(a|bc)d?)`, 3},
		{`\A(?:(?m)^x\b.)`, 2},
		{`\A(?:(?m)a{2,3})`, 3},
		{`\A(?:(?m)ab*)`, -1},
		{`\A(?:(?m)(a|b+))`, -1},
		{`\A(?:(?m)a{2,})`, -1},
		{`\A(?:(?m)$)`, 0},
	}
	for _, tc := range tests {
		re := &mooRegexp{}
		setAnchoredScanFacts(re, tc.pattern)
		if re.maxLen != tc.want {
			t.Errorf("maxLen(%q) = %d, want %d", tc.pattern, re.maxLen, tc.want)
		}
		if re.progLen == 0 {
			t.Errorf("progLen(%q) = 0", tc.pattern)
		}
	}
}
