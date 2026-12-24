package builtins

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/types"
	"github.com/go-regexp/pcre2"
)

// The input of issue #2472 and Toast's answer to its ASCII form. PCRE2 alone
// fails at 74 starts, for seconds, before the one that matches.
const (
	pcreManyStartsPattern = `(\w(\w||{3|){13})1`
	pcreManyStartsBytes   = "a\xd5ca\x10RRR\xd5caaRAn:\xf3ض\xf2'cg\x95\xa6\xa0+\xfd\xb5\x04GG\b7qeuuGGGGGGGGuuuuuus2\xf0\x14f\xe5ea\u05cf\x8f\x8f\x8fOOOOOOOO\x8f\x8f\xfc\xd5caa11111\xfd\xfcy"
	pcreManyStartsASCII   = "a.ca.RRR.caaRAn:...'cg...+...GG.7qeuuGGGGGGGGuuuuuus2..f.ea....OOOOOOOO....caa11111..y"
)

func TestPcreManyFailedStarts(t *testing.T) {
	ctx := newTestExecution()
	match := func(subject string, all bool) types.Result {
		re, err := cachedPCREPatternWithOptions(pcreManyStartsPattern, true, pcreTextOptions(subject))
		if err != nil {
			t.Fatal(err)
		}
		return pcreMatch(ctx, re, types.NewStr(subject), all, time.Now().Add(pcreMatchTimeout))
	}
	const want = `{["0" -> ["match" -> "caa11111", "position" -> {76, 83}], "1" -> ["match" -> "caa1111", "position" -> {76, 82}], "2" -> ["match" -> "", "position" -> {83, 82}]]}`
	if got := match(pcreManyStartsASCII, true); !got.IsNormal() || got.Val.String() != want {
		t.Errorf("ASCII subject = %+v, want %s", got, want)
	}
	for _, subject := range []string{pcreManyStartsBytes, strings.ReplaceAll(pcreManyStartsASCII, ".", "é")} {
		got := match(subject, false)
		if !got.IsNormal() || !strings.Contains(got.Val.String(), `"match" -> "caa11111"`) {
			t.Errorf("subject %q = %+v, want a match of caa11111", subject, got)
		}
	}
	got := pcreReplaceSpec(ctx, pcreManyStartsASCII, "s/"+pcreManyStartsPattern+"/<$1>/g", time.Now().Add(pcreMatchTimeout))
	if want := strings.Replace(pcreManyStartsASCII, "caa11111", "<caa1111>", 1); !got.IsNormal() || got.Val.Str() != want {
		t.Errorf("replace = %+v, want %q", got, want)
	}
}

// A backreference has no Go form, so every start is tried, and the deadline is
// checked before each. The first alternative backtracks past pcreQuickLimit
// before the second matches at the same start.
func TestPcreDeadlineBetweenStarts(t *testing.T) {
	re, err := cachedPCREPattern(`(a|a)+\1c|a+b`, true)
	if err != nil {
		t.Fatal(err)
	}
	if re.starts() != nil {
		t.Fatal("backreference pattern has a Go form")
	}
	subject := strings.Repeat("a", 12) + "b"
	if rc := pcre2.Match(re.code, []byte(subject), 0, 0, pcre2.NewMatchData(re.code), pcreQuickContext); rc != pcre2.PCRE2_ERROR_MATCHLIMIT {
		t.Fatalf("quick search = %d, want the match limit", rc)
	}
	var unlimited pcreSearch
	if loc, rc := unlimited.find(re, subject, 0); rc < 0 || loc[0] != 0 || loc[1] != len(subject) {
		t.Errorf("search without a deadline = %v, rc %d, want the whole subject", loc, rc)
	}
	expired := pcreSearch{deadline: time.Now().Add(-time.Second)}
	if loc, rc := expired.find(re, subject, 0); rc != pcre2.PCRE2_ERROR_NOMATCH {
		t.Errorf("search past its deadline = %v, rc %d, want it stopped", loc, rc)
	}
	result := pcreMatch(newTestExecution(), re, types.NewStr(subject), true, time.Now().Add(-time.Second))
	if !result.IsError() || result.Error != types.E_INVARG {
		t.Errorf("pcre_match past its deadline = %+v, want E_INVARG", result)
	}
}

func TestPcreStartsNext(t *testing.T) {
	for _, tc := range []struct {
		pattern, subject string
		options          uint32
		from, want       int
	}{
		{`b`, "abab", 0, 2, 3},
		{`^b`, "bb", 0, 0, 0},
		{`^b`, "bb", 0, 1, -1},
		{`^b`, "b\nb", pcre2.PCRE2_MULTILINE, 1, 2},
		{`\bb`, "abb b", 0, 1, 4},
		{`\Bb`, "abb b", 0, 1, 1},
		{`\bb`, "éb éb b", pcre2.PCRE2_UTF, 2, 2},
		{`B`, "ab", pcre2.PCRE2_CASELESS, 0, 1},
		{`a.b`, "a\nb", 0, 0, -1},
		{`a.b`, "a\nb", pcre2.PCRE2_DOTALL, 0, 0},
		{`$`, "ab", 0, 1, 2},
	} {
		starts := newPcreStarts(tc.pattern, tc.options)
		if starts == nil {
			t.Fatalf("%q has no Go form", tc.pattern)
		}
		if got := starts.next([]byte(tc.subject), tc.from); got != tc.want {
			t.Errorf("%q in %q from %d = %d, want %d", tc.pattern, tc.subject, tc.from, got, tc.want)
		}
	}
	if newPcreStarts(`a b`, pcre2.PCRE2_EXTENDED) != nil {
		t.Error("extended pattern has a Go form")
	}
}

// findByStart must give exactly what one PCRE2 search gives, from any offset,
// for every combination of options pcre_match and pcre_replace can set.
func TestPcreFindByStartMatchesPCRE2(t *testing.T) {
	alphabet := []string{"a", "A", "b", "B", "1", " ", "_", ".", "\n", "{", "k", "\u212a", "\u017f", "é", "ض", "\xff", "\xd5", "\xc3"}
	extra := []string{`(a|b||)*`, `(\w||{3|){2}1`, `(a)\1`, `(?>a|ab)b`, `{3`, `[^b]k`, `(b?)*\1$`, `a++b`, `é`, `(?<!a)\w`, `x\K1|b\K1`}
	n := 40000
	if testing.Short() {
		n = 4000
	}
	limits := pcreMatchContext.Copy()
	limits.SetMatchLimit(20000)
	r := rand.New(rand.NewSource(2472))
	compared, goForms := 0, 0
	for range n {
		pattern := pcreRandomPattern(r, 2)
		if r.Intn(3) == 0 {
			pattern += extra[r.Intn(len(extra))]
		}
		var b strings.Builder
		for range r.Intn(10) {
			b.WriteString(alphabet[r.Intn(len(alphabet))])
		}
		subject := b.String()
		options := pcreTextOptions(subject)
		for _, option := range []uint32{pcre2.PCRE2_MULTILINE, pcre2.PCRE2_DOTALL, pcre2.PCRE2_UNGREEDY, pcre2.PCRE2_EXTENDED} {
			if r.Intn(4) == 0 {
				options |= option
			}
		}
		re, err := cachedPCREPatternWithOptions(pattern, r.Intn(2) == 0, options)
		if err != nil || !re.startsIndependent {
			continue
		}
		if re.starts() != nil {
			goForms++
		}
		for start := 0; start <= len(subject); start++ {
			if options&pcre2.PCRE2_UTF != 0 && start < len(subject) && !utf8.RuneStart(subject[start]) {
				continue
			}
			want := pcre2.NewMatchData(re.code)
			wantRC := pcre2.Match(re.code, []byte(subject), uint64(start), 0, want, limits)
			if wantRC < 0 && wantRC != pcre2.PCRE2_ERROR_NOMATCH {
				continue
			}
			search := pcreSearch{text: subject, subject: []byte(subject), data: pcre2.NewMatchData(re.code)}
			rc := search.findByStart(re, start)
			compared++
			if rc != wantRC || rc >= 0 && !slices.Equal(search.data.Ovector(), want.Ovector()) {
				t.Fatalf("%q options %#x on %q from %d: by start %d %v, one search %d %v",
					pattern, re.options, subject, start, rc, search.data.Ovector(), wantRC, want.Ovector())
			}
		}
	}
	t.Logf("compared %d searches; %d of the patterns had a Go form", compared, goForms)
	if goForms == 0 || compared == 0 {
		t.Fatal("nothing compared")
	}
}
