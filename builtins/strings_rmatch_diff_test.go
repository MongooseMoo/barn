package builtins

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Compare the bounded scan to the whole-subject search. For multibyte
// subjects keep the original character-by-character reference scan when
// the pattern can be matched independently on each suffix.
func referenceRmatchForTest(subject, pattern string, caseSensitive bool) types.Result {
	subjectValue := types.NewStr(subject)
	view := types.NewCharView(subjectValue)
	re, err := cachedMOORightmostPattern(pattern, caseSensitive)
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	if re.anchored != nil && view.Len() != len(subject) {
		re = re.anchored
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

func TestBuiltinRmatchMatchesReferenceOnRandomInputs(t *testing.T) {
	r := rand.New(rand.NewSource(1262))
	ctx := newTestExecution()
	check := func(subject, pattern string, caseSensitive bool) {
		t.Helper()
		args := []types.Value{types.NewStr(subject), types.NewStr(pattern)}
		if caseSensitive {
			args = append(args, types.NewInt(1))
		}
		got := admitTestBuiltin("rmatch", ctx, args)
		want := referenceRmatchForTest(subject, pattern, caseSensitive)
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
		want := referenceRmatchForTest(tc.subject, tc.pattern, false)
		if got.Flow != types.FlowNormal || got.Val.String() != want.Val.String() {
			t.Errorf("rmatch(<%d bytes>, %q) = %s, want %s", len(tc.subject), tc.pattern, got.Val, want.Val)
		}
	}
}

// A multi-byte subject used to scan every start unbudgeted: each attempt of
// an unbounded pattern walks its suffix, so the scan was quadratic and a
// 4 KB fuzz subject took seconds (#2590). The scan must give up and leave
// the match to the greedy-prefix search.
func TestRmatchScanBudgetsMultibyteSubjects(t *testing.T) {
	tests := []struct{ subject, pattern string }{
		{"ax" + strings.Repeat("éa", 1000), "a.*x"},
		// An invalid pattern byte gives every subject byte its own rune.
		{"ax\xff" + strings.Repeat("\x97a", 1000), "a.*x\xff"},
	}
	for _, tc := range tests {
		text, pattern := mooMatchInputs(types.NewStr(tc.subject), tc.pattern)
		re, err := cachedMOORightmostPattern(pattern, false)
		if err != nil || re.anchored == nil {
			t.Fatalf("rmatch pattern %q: err %v, anchored scan %v", tc.pattern, err, re != nil && re.anchored != nil)
		}
		view := types.NewCharView(text)
		if view.Len() == len(text.Str()) {
			t.Fatalf("subject for %q is single-byte", tc.pattern)
		}
		if _, finished := rmatchBudgetedScan(text.Str(), view, re.anchored); finished {
			t.Errorf("rmatch scan of <%d bytes> with %q finished unbudgeted", len(text.Str()), tc.pattern)
		}
		ctx := newTestExecution()
		got := admitTestBuiltin("rmatch", ctx, []types.Value{types.NewStr(tc.subject), types.NewStr(tc.pattern)})
		want := referenceRmatchForTest(text.Str(), pattern, false)
		if got.Flow != types.FlowNormal || want.Flow != types.FlowNormal {
			t.Fatalf("rmatch(<%d bytes>, %q) = %v %v, reference %v %v", len(tc.subject), tc.pattern, got.Flow, got.Error, want.Flow, want.Error)
		}
		if gl, wl := got.Val.Len(), want.Val.Len(); gl != wl || (gl > 0 && (!got.Val.Get(1).Identical(want.Val.Get(1)) || !got.Val.Get(2).Identical(want.Val.Get(2)))) {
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
		setScanFacts(re, tc.pattern, true)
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
		setScanFacts(re, tc.pattern, true)
		if re.maxLen != tc.want {
			t.Errorf("maxLen(%q) = %d, want %d", tc.pattern, re.maxLen, tc.want)
		}
		if re.progLen == 0 {
			t.Errorf("progLen(%q) = 0", tc.pattern)
		}
	}
}
