package builtins

import (
	"math/rand"
	"reflect"
	"regexp/syntax"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MongooseMoo/barn/types"
	"github.com/go-regexp/pcre2"
)

func TestPcreRE2TranslateSubset(t *testing.T) {
	for _, tc := range []struct {
		pattern    string
		ok         bool
		contextual bool
		dollar     bool
	}{
		{`([a-z]+) ([0-9]+)`, true, false, false},
		{`END_([0-9]+)`, true, false, false},
		{`^\w+\s*=\s*(\d+)$`, true, true, true},
		{`\bfoo\B`, true, true, false},
		{`a{2,3}b{4}c{5,}`, true, false, false},
		{`(?:a|b)*?c??\.\-\[`, true, false, false},
		{`[^a-z\d\]_-]`, true, false, false},
		{`a\tb\nc\rd\fe`, true, false, false},
		{`(?=a)`, false, false, false},
		{`(?<!a)b`, false, false, false},
		{`(a)\1`, false, false, false},
		{`(?P<n>a)`, false, false, false},
		{`(?<n>a)`, false, false, false},
		{`(?i)a`, false, false, false},
		{`(?#c)a`, false, false, false},
		{`a++`, false, false, false},
		{`a?+`, false, false, false},
		{`a{2}+`, false, false, false},
		{`a{,2}`, false, false, false},
		{`a{ 2}`, false, false, false},
		{`[[:alpha:]]`, false, false, false},
		{`[]a]`, false, false, false},
		{`[a\b]`, false, false, false},
		{`[a-z-[aeiou]]`, false, false, false},
		{`\x41`, false, false, false},
		{`\Aa`, false, false, false},
		{`a\z`, false, false, false},
		{`a\Z`, false, false, false},
		{`\Qa\E`, false, false, false},
		{`\p{L}`, false, false, false},
		{`\v`, false, false, false},
		{`\0`, false, false, false},
		{"é", false, false, false},
		{"a\x01", false, false, false},
	} {
		form, ok := pcreRE2Translate(tc.pattern, false)
		want := tc.pattern
		if want == "^\\w+\\s*=\\s*(\\d+)$" {
			want = "^\\w+[\\x09-\\x0d\\x20]*=[\\x09-\\x0d\\x20]*(\\d+)$"
		}
		if ok != tc.ok || ok && (form.contextual != tc.contextual || form.dollar != tc.dollar || form.pattern != want) {
			t.Errorf("pcreRE2Translate(%q) = %+v, %v; want ok=%v contextual=%v dollar=%v", tc.pattern, form, ok, tc.ok, tc.contextual, tc.dollar)
		}
	}
}

func TestPcreRE2TranslateLiteralBrace(t *testing.T) {
	for pattern, want := range map[string]string{
		`a{x}`: `a\{x}`, `a{`: `a\{`, `(\w||{3|)1`: `(\w||\{3|)1`, `{12a`: `\{12a`, `a{2}`: `a{2}`,
	} {
		if form, ok := pcreRE2Translate(pattern, false); !ok || form.pattern != want {
			t.Errorf("pcreRE2Translate(%q) = %q, %v; want %q", pattern, form.pattern, ok, want)
		}
	}
}

// Issue #2595: Go reads a repeat count with a leading zero as literal text,
// where PCRE2 reads it as a count, so such a pattern stays with PCRE2.
func TestPcreRE2LeadingZeroCount(t *testing.T) {
	for _, pattern := range []string{`(5*){055}`, `a{01}`, `a{1,05}`, `a{00,}`} {
		if form, ok := pcreRE2Translate(pattern, false); ok {
			t.Errorf("pcreRE2Translate(%q) = %q, want refusal", pattern, form.pattern)
		}
	}
	for pattern, want := range map[string]string{`a{0}`: `a{0}`, `a{0,}`: `a{0,}`, `a{1,0}`: `a{1,0}`, `a{10,20}`: `a{10,20}`} {
		if form, ok := pcreRE2Translate(pattern, false); !ok || form.pattern != want {
			t.Errorf("pcreRE2Translate(%q) = %q, %v; want %q", pattern, form.pattern, ok, want)
		}
	}
	ctx := newPcreIterationLimitExecution(t, types.NewInt(100))
	for _, tc := range []struct{ pattern, subject string }{
		{"({{h|^lb{|5*l555{j{|5*|5*{{{55{{{{(b)>){055}||5{55555|5(5b)", "jgJ/"},
		{"x(a){02}y", "xaay"},
		{"x(a){1,03}y", "xaaay"},
	} {
		pcreMatchBothEngines(t, ctx, tc.pattern, tc.subject, false, false)
	}
}

func TestPcreRE2PrefilterDropsLookaround(t *testing.T) {
	for pattern, want := range map[string]string{
		mongooseURLPattern:  `(?:\w+://|www\.)[^ ,.?!#%=+][^ ]*`,
		`a(?=b(c)[)])d`:     `ad`,
		`(?<=x)y(?!z)`:      `y`,
		`(?=\G)a`:           "",
		`(?=a)*b`:           "",
		`(?=a)(?<n>b)`:      "",
		`(a)(?=b)\1`:        "",
		`(?<=a)(?<!b)c$`:    `c$`,
		`^(?!.*bad).*good$`: `^.*good$`,
	} {
		form, ok := pcreRE2Translate(pattern, true)
		if want == "" {
			if ok {
				t.Errorf("pcreRE2Translate(%q, true) = %q, want refusal", pattern, form.pattern)
			}
			continue
		}
		if !ok || form.pattern != want || !form.lookaround {
			t.Errorf("pcreRE2Translate(%q, true) = %+v, %v; want %q", pattern, form, ok, want)
		}
	}
}

// The patterns of issue #1297 take the Go regexp path or prefilter.
func TestPcreRE2PathsAreTaken(t *testing.T) {
	for _, pattern := range []string{`([a-z]+) ([0-9]+)`, `END_([0-9]+)`, `^\w+$`} {
		re, err := cachedPCREPattern(pattern, false)
		if err != nil || re.re2 == nil {
			t.Errorf("%q: re2 = %v, err %v", pattern, re.re2, err)
		}
	}
	re, err := cachedPCREPattern(mongooseURLPattern, false)
	if err != nil || re.re2 != nil || re.prefilter == nil {
		t.Fatalf("url pattern: re2 = %v, prefilter = %v, err %v", re.re2, re.prefilter, err)
	}
	want := []pcreLiteral{{"://", true}, {"www.", true}}
	if !reflect.DeepEqual(re.prefilterLiterals, want) {
		t.Fatalf("url pattern literals = %+v, want %+v", re.prefilterLiterals, want)
	}
}

func TestPcreRE2RequiredLiterals(t *testing.T) {
	for pattern, want := range map[string][]pcreLiteral{
		`ab(c|d)`:            {{"ab", false}},
		`(?i)xY+z`:           {{"x", true}},
		`a(bcd|efg)h`:        {{"bcd", false}, {"efg", false}},
		`(foo|ba*)`:          {{"foo", false}, {"b", false}},
		`(foo|a*)`:           nil,
		`x*`:                 nil,
		`(?:abc){2}`:         {{"abc", false}},
		`(?:abc){0,2}`:       nil,
		`\w+://|www\.`:       {{"://", false}, {"www.", false}},
		`[ab]+cd[ef]`:        {{"cd", false}},
		`(?i)(?:\w+://|www)`: {{"://", true}, {"www", true}},
	} {
		parsed, err := syntax.Parse(pattern, syntax.Perl)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := pcreRE2RequiredLiterals(parsed)
		if ok != (want != nil) || !reflect.DeepEqual(got, want) && want != nil {
			t.Errorf("pcreRE2RequiredLiterals(%q) = %+v, %v; want %+v", pattern, got, ok, want)
		}
	}
	for _, tc := range []struct {
		text, lower string
		want        int
	}{
		{"see WWW.x", "www.", 4}, {"wwW", "www", 0}, {"ww", "www", -1},
		{"http:/x", "://", -1}, {"", "a", -1}, {"xa", "a", 1},
		{"abc_END_42", "end_", 4}, {"_END", "end_", -1}, {"aXyZb", "xyz", 1},
		{"end_1 end_2", "end_", 0}, {"a:b://c", "://", 3},
	} {
		if got := pcreIndexFoldASCII(tc.text, tc.lower); got != tc.want {
			t.Errorf("pcreIndexFoldASCII(%q, %q) = %d, want %d", tc.text, tc.lower, got, tc.want)
		}
		if got := pcreContainsFoldASCII(tc.text, tc.lower); got != (tc.want >= 0) {
			t.Errorf("pcreContainsFoldASCII(%q, %q) = %v", tc.text, tc.lower, got)
		}
	}
	for pattern, want := range map[string]pcreLiteral{
		`(?i)END_([0-9]+)`:   {s: "end_", fold: true},
		`(?i)(END)_([0-9]+)`: {s: "end_", fold: true},
		`(?i)xyz[0-9]+`:      {s: "xyz", fold: true},
		`END_([0-9]+)`:       {s: "END_", fold: false},
		`(?i)xY+z`:           {s: "xy", fold: true},
		`(?:)foo[0-9]+`:      {s: "foo", fold: false},
		`(?i)a*b`:            {},
		`(?i)a?b`:            {},
		`([a-z]+) ([0-9]+)`:  {},
		`foo|bar`:            {},
	} {
		parsed, err := syntax.Parse(pattern, syntax.Perl)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := pcreRE2LeadingLiteral(parsed)
		if ok != (len(want.s) > 0) || got != want {
			t.Errorf("pcreRE2LeadingLiteral(%q) = %+v, %v; want %+v", pattern, got, ok, want)
		}
	}
}

// pcreMatchBothEngines runs pcre_match's loop for subject with pattern's Go
// regexp forms and again with PCRE2 alone, and fails if the results differ.
// ctx should carry the lowest pass limit, 100, so empty-match loops end soon.
func pcreMatchBothEngines(t *testing.T, ctx *Execution, pattern, subject string, caseMatters, findAll bool) types.Result {
	t.Helper()
	re, ref, err := pcreBothForms(pattern, caseMatters)
	if err != nil {
		return pcreInvalid(err.Error())
	}
	sub := types.NewStr(subject)
	// Compare match semantics, including PCRE2's work limits. With two
	// independent wall clocks even identical PCRE2 searches can disagree
	// under load. TestPcreSearchHonorsElapsedBudget covers real deadlines.
	var got, want types.Result
	synctest.Test(t, func(*testing.T) {
		deadline := time.Now().Add(pcreMatchTimeout)
		got = pcreMatch(ctx, re, sub, findAll, deadline)
		want = pcreMatch(ctx, ref, sub, findAll, deadline)
	})
	return pcreSameResult(t, pattern, subject, caseMatters, findAll, got, want)
}

// pcreBothForms returns pattern as pcre_match uses it and with PCRE2 alone.
func pcreBothForms(pattern string, caseMatters bool) (re, ref *pcrePattern, err error) {
	if re, err = cachedPCREPattern(pattern, caseMatters); err != nil {
		return nil, nil, err
	}
	alone := *re
	alone.re2, alone.prefilter = nil, nil
	return re, &alone, nil
}

// pcreSameResult fails if got, with the Go regexp forms, differs from want,
// with PCRE2 alone.
func pcreSameResult(t *testing.T, pattern, subject string, caseMatters, findAll bool, got, want types.Result) types.Result {
	t.Helper()
	if want.Error == types.E_INVARG && got.Error == types.E_NONE && pcreIsASCII(subject) {
		// PCRE2 can reach its match limit on an ASCII subject.
		// The linear Go regexp path has no such backtracking limit.
		return got
	}
	if got.Error != want.Error || got.Val.String() != want.Val.String() {
		t.Fatalf("pcre_match(%q, %q, case=%v, all=%v):\n go regexp: %v %v\n PCRE2:     %v %v",
			subject, pattern, caseMatters, findAll, got.Error, got.Val, want.Error, want.Val)
	}
	return got
}

func TestPcreRE2SlowByteSearch(t *testing.T) {
	// The subject has no digit. Both searches must finish with an empty
	// list, even if the host is busy enough to exhaust a real deadline.
	const pattern = "([\x01-\xf5z]+)*([0-9])"
	const subject = "\xffhethe\xd4m$\x1e~\xb6r\x10thf\x87t\xb4\xb4\xb4"
	ctx := newPcreIterationLimitExecution(t, types.NewInt(100))
	for _, caseMatters := range []bool{true, false} {
		result := pcreMatchBothEngines(t, ctx, pattern, subject, caseMatters, true)
		if !result.IsNormal() || result.Val.Type() != types.TYPE_LIST || result.Val.Len() != 0 {
			t.Fatalf("caseMatters=%v: slow byte search = %+v, want an empty list", caseMatters, result)
		}
	}
}

func TestPcreRE2MatchesPCRE2(t *testing.T) {
	patterns := []string{
		`([a-z]+) ([0-9]+)`, `END_([0-9]+)`, `(END)_([0-9]+)`, `END_([0-9]+)$`, `^END_([0-9]+)`, `xyz[0-9]+`, `^\w+$`, `^(a|ab)(c|bcd)(d*)$`,
		`(a*)*`, `(a*)+`, `(a|b)*`, `(a|(b))+`, `(a)|b`, `(a?)((ab)?)(b?)`,
		`x*`, `^`, `$`, `a$`, `\b`, `\B`, `\ba`, `a\b`, `^a|b`, `(?:a|)+`,
		`(|a)*`, `(a|)*b`, `[^a]`, `[A-Z]+`, `[Z-a]`, `\W+`, `\s+(\S+)`,
		`(\d+)-(\d+)?`, `.+?(b)`, `(a+?)(a*)`, `a{2,3}?`, `([ab]{2})+`,
		`(foo )?bar`, `((a)|(b))*c`, mongooseURLPattern,
		`(?:\w+://|www\.)[^ ,.?!#%=+][^ ]*(?<![.,;:!?)])`, `(?<=a)b`, `a(?!b)`, `(?=\G)a`,
	}
	subjects := []string{
		"a", "ab", "abcd", "aab", "ba", "b", "abab", "aaa", " a b ", "a\n", "a\nb",
		"\n", "x", "AbC", "ZaZ[_", "foo bar", "bar", "12-34", "12-", "kKsS",
		"cab", "abc", "the quick brown fox jumps over the lazy dog 12345",
		"have a look at https://example.com/x.html, ok?", "WWW.Example.com.",
		"foo end_abc END_4242 bar end_99", "END_abc end_123",
		"I think we should head north to the market before it closes, what do you all think?",
	}
	ctx := newPcreIterationLimitExecution(t, types.NewInt(100))
	for _, p := range patterns {
		for _, s := range subjects {
			for _, cm := range []bool{false, true} {
				for _, all := range []bool{false, true} {
					pcreMatchBothEngines(t, ctx, p, s, cm, all)
				}
			}
		}
	}
}

// pcreRandomPattern builds a random pattern from syntax inside and outside the
// shared subset.
func pcreRandomPattern(r *rand.Rand, depth int) string {
	atoms := []string{"a", "b", "A", "1", " ", ".", `\d`, `\w`, `\s`, `\W`, `\S`, `\D`,
		`\b`, `\B`, "^", "$", "[ab]", "[^a]", "[a-c1]", `\.`, "[A-Z]", `\n`, "_", ""}
	quants := []string{"", "", "", "*", "+", "?", "*?", "+?", "??", "{1,2}", "{2}", "{0,}", "{0,1}?"}
	var b strings.Builder
	for n := 1 + r.Intn(3); n > 0; n-- {
		var atom string
		switch k := r.Intn(10); {
		case depth > 0 && k == 0:
			atom = "(" + pcreRandomPattern(r, depth-1) + ")"
		case depth > 0 && k == 1:
			atom = "(?:" + pcreRandomPattern(r, depth-1) + ")"
		case depth > 0 && k == 2:
			atom = "(" + pcreRandomPattern(r, depth-1) + "|" + pcreRandomPattern(r, depth-1) + ")"
		case k == 3:
			look := []string{"(?=", "(?!", "(?<=", "(?<!"}[r.Intn(4)]
			b.WriteString(look + atoms[r.Intn(4)] + ")")
			continue
		default:
			atom = atoms[r.Intn(len(atoms))]
		}
		if atom == "" || atom == "^" || atom == "$" || atom == `\b` || atom == `\B` {
			b.WriteString(atom)
			continue
		}
		b.WriteString(atom + quants[r.Intn(len(quants))])
	}
	if r.Intn(4) == 0 {
		return b.String() + "|" + pcreRandomPattern(r, depth-1)
	}
	return b.String()
}

func TestPcreRE2MatchesPCRE2Random(t *testing.T) {
	ctx := newPcreIterationLimitExecution(t, types.NewInt(100))
	r := rand.New(rand.NewSource(1297))
	alphabet := "aAbB1 _.\n-"
	n := 5000
	if testing.Short() {
		n = 500
	}
	for i := 0; i < n; i++ {
		pattern := pcreRandomPattern(r, 2)
		if pattern == "" {
			continue
		}
		var s strings.Builder
		for j := 1 + r.Intn(10); j > 0; j-- {
			s.WriteByte(alphabet[r.Intn(len(alphabet))])
		}
		pcreMatchBothEngines(t, ctx, pattern, s.String(), r.Intn(2) == 0, r.Intn(2) == 0)
	}
}

func FuzzPcreRE2MatchesRegexp2(f *testing.F) {
	f.Add(`([a-z]+) ([0-9]+)`, "the fox 12", false, true)
	f.Add(mongooseURLPattern, "see www.x.com.", false, true)
	f.Add(`(a|(b))+\b`, "ba ab", true, true)
	f.Fuzz(func(t *testing.T, pattern, subject string, caseMatters, findAll bool) {
		if pattern == "" || subject == "" || len(pattern) > 64 || len(subject) > 64 {
			return
		}
		pcreFuzzBothForms(t, pattern, subject, caseMatters, findAll)
	})
}

// pcreFuzzBothForms compares the two forms on a fuzzed input. A pattern that
// backtracks to PCRE2's limit at every start can need a minute, and Go's fuzzer
// kills an input after ten seconds. Both searches share one real deadline, and
// an input that outlives it is not compared: the two results would differ only
// in when each search was stopped.
func pcreFuzzBothForms(t *testing.T, pattern, subject string, caseMatters, findAll bool) {
	t.Helper()
	re, ref, err := pcreBothForms(pattern, caseMatters)
	if err != nil {
		return
	}
	ctx, sub := newPcreIterationLimitExecution(t, types.NewInt(100)), types.NewStr(subject)
	deadline := time.Now().Add(time.Second)
	got := pcreMatch(ctx, re, sub, findAll, deadline)
	if time.Until(deadline) <= 0 {
		return
	}
	want := pcreMatch(ctx, ref, sub, findAll, deadline)
	if time.Until(deadline) <= 0 {
		return
	}
	pcreSameResult(t, pattern, subject, caseMatters, findAll, got, want)
}

func TestPcreStopsASlowStart(t *testing.T) {
	// Issue #2620: one start of this pattern backtracks for forty seconds
	// before it reaches the full match limit, and the deadline was checked
	// only between starts, so the fuzzer killed the input after ten seconds.
	// The limit now rises in steps, with the deadline checked between them.
	const pattern = "(\x10\x10\x10\x10 {  ,776}?,||||||||776}?N+,6}?N+){  ,776}?N,b"
	const subject = "a\xeb\xf7\x80\x00d\x00\xebb"
	re, err := cachedPCREPattern(pattern, true)
	if err != nil {
		t.Fatal(err)
	}
	// Time one start under the 64000 limit. A search stops at most one
	// fourfold step past its deadline, and the full limit is 156 times this
	// one, so the bound holds under the race detector too.
	step := pcreSteppedContexts[2]
	stepBegun := time.Now()
	if rc := pcre2.Match(re.code, []byte(subject), 0, pcre2.PCRE2_ANCHORED, pcre2.NewMatchData(re.code), step); rc != pcre2.PCRE2_ERROR_MATCHLIMIT {
		t.Fatalf("one start under the third limit step = %d, want the match limit", rc)
	}
	oneStep := time.Since(stepBegun)

	begun := time.Now()
	pcreFuzzBothForms(t, pattern, subject, true, false)
	took := time.Since(begun)
	if limit := time.Second + 25*oneStep; took >= limit {
		t.Fatalf("the input ran for %v; one start under the third step takes %v, so the 1s deadline should end it within %v", took, oneStep, limit)
	}
	if !raceDetector && took >= 10*time.Second {
		t.Fatalf("the input ran for %v; the fuzzer kills it after 10s", took)
	}
}

func TestPcreFuzzStopsASlowPattern(t *testing.T) {
	// Issue #2578: the fuzzer killed this input after ten seconds.
	const pattern = "(s|(|)(|)+\\D+\\D\\b)+\xffB"
	subject := "\xed++++++\xff\xff\xff\x80\xbc" + strings.Repeat("\x8e", 32) + "\xf3U\x8fy\x8e\xe8\xce\x1a\xdcB\x84r\t\xed]ba \\b"
	begun := time.Now()
	pcreFuzzBothForms(t, pattern, subject, false, false)
	took := time.Since(begun)
	// PCRE2 cannot be stopped inside one start, so a search ends within one
	// start of its deadline. Time one start here: issue #2591 is this test
	// taking 12.7s under the race detector, where each start of this pattern
	// takes eight seconds or more. The fuzzer, which runs without the race
	// detector, is what kills an input after ten seconds.
	re, err := cachedPCREPattern(pattern, false)
	if err != nil {
		t.Fatal(err)
	}
	startBegun := time.Now()
	pcre2.Match(re.code, []byte(subject), 4, pcre2.PCRE2_ANCHORED, pcre2.NewMatchData(re.code), pcreMatchContext)
	oneStart := time.Since(startBegun)
	if limit := time.Second + 3*oneStart; took >= limit {
		t.Fatalf("the input ran for %v; one start takes %v, so the 1s deadline should end it within %v", took, oneStart, limit)
	}
	if !raceDetector && took >= 10*time.Second {
		t.Fatalf("the input ran for %v; the fuzzer kills it after 10s", took)
	}
}
