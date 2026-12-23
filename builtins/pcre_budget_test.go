package builtins

import (
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/go-regexp/pcre2"
)

func TestPcrePrefilterMissHonorsExpiredDeadline(t *testing.T) {
	re := pcrePattern{prefilter: regexp.MustCompile("b")}
	ctx := newTestExecution()
	subject := types.NewStr("a")
	expired := time.Now().Add(-time.Second)
	for _, literals := range [][]pcreLiteral{nil, {{s: "b"}}} {
		re.prefilterLiterals = literals
		result := pcreMatch(ctx, &re, subject, true, expired)
		if !result.IsError() || result.Error != types.E_INVARG {
			t.Errorf("prefilter miss with expired deadline = %+v, want E_INVARG", result)
		}
		result = pcreMatch(ctx, &re, subject, true, time.Now().Add(time.Minute))
		if !result.IsNormal() || result.Val.Type() != types.TYPE_LIST || result.Val.Len() != 0 {
			t.Errorf("prefilter miss within deadline = %+v, want an empty list", result)
		}
	}
}

func TestPcreMatchChecksResultListBudget(t *testing.T) {
	for _, mode := range []struct {
		name string
		all  int64
	}{
		{"first match", 0},
		{"all matches", 1},
	} {
		t.Run(mode.name, func(t *testing.T) {
			const subject, pattern = "a a", "(a)"
			want := pcreMatchList(t, subject, pattern, 1, mode.all)
			args := []types.Value{types.NewStr(subject), types.NewStr(pattern), types.NewInt(1), types.NewInt(mode.all)}
			ctx := newTestExecution()
			limits := &task.PendingServerOptions{MaxListValueBytes: types.ValueBytes(want), MaxConcatCatchable: true}
			ctx.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectServerOptions, ServerOptions: limits}}
			if result := admitTestBuiltin("pcre_match", ctx, args); !result.IsNormal() || !result.Val.Equal(want) {
				t.Fatalf("pcre_match at budget = %+v, want %v", result, want)
			}
			limits.MaxListValueBytes--
			assertQuota(t, "pcre_match below list size", admitTestBuiltin("pcre_match", ctx, args))
		})
	}
}

func TestPcreSearchHonorsElapsedBudget(t *testing.T) {
	const subject = "a a"
	re, err := cachedPCREPattern("(a)", true)
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	expired := time.Now().Add(-time.Second)
	for _, global := range []bool{false, true} {
		if result := pcreMatch(ctx, re, types.NewStr(subject), global, expired); !result.IsError() || result.Error != types.E_INVARG {
			t.Errorf("match with expired budget (global %v) = %+v, want E_INVARG", global, result)
		}
		parts := []pcrsPart{{text: "x", group: -1}}
		if result := pcreReplace(ctx, re, subject, parts, global, expired); !result.IsError() || result.Error != types.E_INVARG {
			t.Errorf("replace with expired budget (global %v) = %+v, want E_INVARG", global, result)
		}
		want := "x a"
		if global {
			want = "x x"
		}
		if result := pcreReplace(ctx, re, subject, parts, global, time.Now().Add(time.Minute)); !result.IsNormal() || result.Val.Str() != want {
			t.Errorf("replace with available budget (global %v) = %+v, want %q", global, result, want)
		}
	}
}

func TestPcreReplaceLiteralAndEscapedTemplates(t *testing.T) {
	ctx := newTestExecution()
	for _, tc := range []struct{ spec, want string }{
		{"s/b/plain/g", "aplainc"},
		{"s/b//g", "ac"},
		{"s/(b)/[$1]/g", "a[b]c"},
		{"s/b/\\x41/g", "aAc"},
		{"s/(b)/$1/T", "a$1c"},
	} {
		if result := pcreReplaceSpec(ctx, "abc", tc.spec, time.Now().Add(time.Minute)); !result.IsNormal() || result.Val.Str() != tc.want {
			t.Errorf("replace %q = %+v, want %q", tc.spec, result, tc.want)
		}
	}
}

func TestPcreReplaceDoesNotCompileAfterDeadline(t *testing.T) {
	const subject = "pcre preparation fixture"
	const spec = "s/pcre preparation fixture/x/m"
	key := regexpCacheKey{pattern: subject, caseSensitive: true, rawPCRE: true, pcreOptions: pcre2.PCRE2_MULTILINE}
	resetRegexpCacheForTest()
	t.Cleanup(resetRegexpCacheForTest)
	ctx := newTestExecution()
	result := pcreReplaceSpec(ctx, subject, spec, time.Now().Add(-time.Second))
	if !result.IsError() || result.Error != types.E_INVARG {
		t.Fatalf("expired replacement = %+v, want E_INVARG", result)
	}
	_, compiled := loadRegexpCacheEntry(key)
	if compiled {
		t.Fatal("expired replacement compiled a pattern")
	}
	result = pcreReplaceSpec(ctx, subject, spec, time.Now().Add(time.Minute))
	if !result.IsNormal() || result.Val.Str() != "x" {
		t.Fatalf("replacement within the budget = %+v, want x", result)
	}
}

// Issue #2472: one pcre2.Match tried 77 starts of this pattern, each within
// PCRE2's per-start match limit, for 3.4 s with the 2 s deadline unchecked.
const (
	pcreSlowSubject = "a\xd5ca\x10RRR\xd5caaRAn:\xf3ض\xf2'cg\x95\xa6\xa0+\xfd\xb5\x04GG\b7qeuuGGGGGGGGuuuuuus2\xf0\x14f\xe5ea\u05cf\x8f\x8f\x8fOOOOOOOO\x8f\x8f\xfc\xd5caa11111\xfd\xfcy"
	pcreSlowPattern = `(\w(\w||{3|){13})1`
)

func TestPcreSearchChecksDeadlineAtEachStart(t *testing.T) {
	re, err := cachedPCREPatternWithOptions(pcreSlowPattern, true, pcreTextOptions(pcreSlowSubject))
	if err != nil {
		t.Fatal(err)
	}
	if re.timed == nil {
		t.Fatal("no timed form of the pattern")
	}
	search := pcreSearch{deadline: time.Now().Add(-time.Second)}
	if loc, rc := search.find(re, pcreSlowSubject, 0); !search.expired() || rc >= 0 {
		t.Fatalf("search with expired deadline = %v, rc %d, expired %v; want it stopped at the first start", loc, rc, search.expired())
	}
}

func TestPcreSlowSearchesStopNearDeadline(t *testing.T) {
	re, err := cachedPCREPatternWithOptions(pcreSlowPattern, true, pcreTextOptions(pcreSlowSubject))
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	parts := []pcrsPart{{text: "x", group: -1}}
	// Each start costs tens of milliseconds; unchecked, a search runs for
	// seconds. Repeat the failing call and its replacement counterpart.
	for i := range 3 {
		for _, op := range []struct {
			name string
			run  func(time.Time) types.Result
		}{
			{"pcre_match", func(d time.Time) types.Result {
				return pcreMatch(ctx, re, types.NewStr(pcreSlowSubject), true, d)
			}},
			{"pcre_replace", func(d time.Time) types.Result {
				return pcreReplacePCRE2(ctx, re, pcreSlowSubject, parts, true, d)
			}},
		} {
			start := time.Now()
			result := op.run(start.Add(50 * time.Millisecond))
			elapsed := time.Since(start)
			if !result.IsError() || result.Error != types.E_INVARG {
				t.Errorf("%s pass %d = %+v, want E_INVARG", op.name, i, result)
			}
			if elapsed > 2*time.Second {
				t.Errorf("%s pass %d took %v after a 50ms deadline", op.name, i, elapsed)
			}
		}
	}
}

func TestPcreTimedPatternMatchesOriginal(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		options uint32
		subject string
	}{
		{`a|b|`, 0, "xxb"},
		{`(*UTF)(*LIMIT_MATCH=100)(*CRLF)(?<n>.)\k<n>`, 0, "xyyé"},
		{`(*LIMIT_DEPTH=5)(a)(?1)`, 0, "baa"},
		{`x\Qa)b`, 0, "zxa)b"},
		{`(?x) a b # trailing comment`, 0, "zab"},
		{`a b # comment`, pcre2.PCRE2_EXTENDED, "zab"},
		{`a#b`, 0, "xa#b"},
		{`^b|c$`, pcre2.PCRE2_MULTILINE, "a\nb\nc"},
		{`\Gb`, 0, "ab"},
		{`a(*COMMIT)b|ac`, 0, "xacab"},
		{`aa(*SKIP)b|a`, 0, "aaxa"},
		{`\((?:[^()]|(?R))*\)`, 0, "x(a(b)c)"},
		{`(?|(a)|(b))(?C1)\1`, 0, "xbb"},
		{`.*X`, pcre2.PCRE2_DOTALL, "abX"},
		{`(?i)A(?-i)b`, 0, "xaB ab"},
		{`(*F)|a`, 0, "ba"},
	} {
		cc := pcre2.NewCompileContext()
		cc.SetMaxVarlookbehind(0)
		code, rc, _ := pcre2.Compile([]byte(tc.pattern), tc.options, cc)
		if code == nil {
			t.Fatalf("%q: compile error %d", tc.pattern, rc)
		}
		timed := compilePCRETimed(tc.pattern, tc.options, cc)
		if timed == nil {
			t.Errorf("%q: no timed form (%q)", tc.pattern, pcreTimedPattern(tc.pattern))
			continue
		}
		for start := 0; start <= len(tc.subject); start++ {
			want := pcre2.NewMatchData(code)
			wantRC := pcre2.Match(code, []byte(tc.subject), uint64(start), 0, want, pcreMatchContext)
			got := pcre2.NewMatchData(timed)
			context := pcreMatchContext.Copy()
			context.SetCallout(pcreDeadlineCallout, &pcreClock{deadline: time.Now().Add(time.Minute)})
			gotRC := pcre2.Match(timed, []byte(tc.subject), uint64(start), 0, got, context)
			if gotRC != wantRC || wantRC >= 0 && !slices.Equal(got.Ovector(), want.Ovector()) {
				t.Errorf("%q at %d: timed %d %v, original %d %v", tc.pattern, start, gotRC, got.Ovector(), wantRC, want.Ovector())
			}
		}
	}
}
