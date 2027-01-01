package builtins

import (
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestPcreReplaceFallbackMiss(t *testing.T) {
	ctx := newTestExecution()
	re, err := cachedPCREPattern("(?<=a)b", true)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("cb", 512)
	got := pcreReplacePCRE2(ctx, re, source, nil, true, time.Now().Add(time.Minute))
	if !got.IsNormal() || got.Val.Str() != source || unsafe.StringData(got.Val.Str()) != unsafe.StringData(source) {
		t.Fatal("fallback miss should reuse a clean subject")
	}
}

func TestPcreConcurrentHits(t *testing.T) {
	ctx := sqliteWizardCtx()
	cache := &ctx.Session.runtime.pcre
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 1000 {
				cache.recordLookup("a", true, true)
			}
		})
	}
	wg.Wait()
	if got := pcreCacheStatsForTest(t, ctx); got != `{{"a", 7999}}` {
		t.Fatalf("concurrent insertion and hits = %s", got)
	}
}

func TestPcreReplaceFastPathText(t *testing.T) {
	for _, tc := range []struct{ subject, spec, want string }{
		{"foobar", "s/$/a/g", "foobaraa"},
		{"abc", "s/ *$/-/g", "abc--"},
		{"foo bar", `s/\b/|/g`, "|foo|| |bar||"},
		{"abc", "s/(?=b)/-/g", "a--bc"},
		{"abc", "s/a|$/-/g", "-bc--"},
		{"abc", "s/^/a/g", "aabc"},
		{"abc", "s/$/a/", "abca"},
		{"foobar", "x/o/a/", "faobar"},
		{"foobar", "m/o/a/g", "faabar"},
		{"foobar", " /o/a/", "faobar"},
		{"b ab", "s/(a)?b/[$0:$1]/g", "[b:] [ab:a]"},
		{"ab ac", "s/a(b*)/[$1]/g", "[b] []c"},
		{"ab ab", "s/(a)(b)/$2$1/g", "ba ba"},
		{"one HTTP://Example.com/a or https://host/b", `s/https?:\/\/[^ ]+/LINK/gi`, "one LINK or LINK"},
		{"same text", `s/https?:\/\/[^ ]+/LINK/gi`, "same text"},
		{"aab ab", "s/(?<=a)b/X/g", "aaX aX"},
		{"no match", "s/(?<=a)b/X/g", "no match"},
		{"ab", "s/ab//g", ""},
		{"ab", "s/x*/X/g", "XaXbX"},
		{"", "s/x*/X/g", "X"},
		{"aaa", `s/\ba/X/g`, "Xaa"},
		{"a\nb", "s/^b/X/m", "a X"},
		{"a\nb", "s/a.b/X/s", "X"},
		{"abc", "s/ a b /X/x", "Xc"},
		{"aaaa", "s/a{1,3}?/X/U", "Xa"},
		{"aaa", "s/a # comment\n +/X/xU", "Xaa"},
		{"aaaa", "s/a{1,3} ?/X/xU", "Xa"},
		{"aaa", "s/a+/X/U", "Xaa"},
		{"aaa", "s/a+/X/", "X"},
		{"abc", `s/a/\$1/`, "$1bc"},
		{"abc", `s/a/\x41\n/`, "A bc"},
		{"abc", `s/a/$1\n/T`, `$1\nbc`},
		{"abc", `s/b/\\/`, "a\\c"},
		{"abc", `s/b/X\0Y/`, "aX"},
		{"a\téb", "s/z/X/", "a   b"},
	} {
		result := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
			types.NewStr(tc.subject), types.NewStr(tc.spec),
		})
		if !result.IsNormal() || result.Val.Str() != tc.want {
			t.Errorf("pcre_replace(%q, %q) = %+v, want %q", tc.subject, tc.spec, result, tc.want)
		}
	}
}

func TestPcreReplaceExtraDelimiter(t *testing.T) {
	result := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
		types.NewStr("foobar"), types.NewStr("ssosasg"),
	})
	if !result.IsError() || result.Error != types.E_INVARG {
		t.Fatalf("four delimiters returned %+v", result)
	}
}

func TestPcreReplaceFastPathLimits(t *testing.T) {
	for _, tc := range []struct{ pattern, source, template string }{
		{"[0-9]+", "12 34", "[$0]"},
		{"link", "no match", "unused"},
		{"(?<=a)b", "no match", "unused"},
	} {
		re, err := cachedPCREPattern(tc.pattern, true)
		if err != nil {
			t.Fatal(err)
		}
		parts, ok := parsePcrsReplacement(tc.template, len(re.groups))
		if !ok {
			t.Fatalf("invalid test replacement %q", tc.template)
		}
		ctx := newTestExecution()
		for _, catchable := range []bool{false, true} {
			ctx.Session.applyServerOptionsSnapshot(&task.PendingServerOptions{MaxStringConcat: 2, MaxConcatCatchable: catchable})
			result := pcreReplace(ctx, re, tc.source, parts, true, time.Now().Add(time.Minute))
			checkPcreSpaceResult(t, result, catchable)
		}
		if r := pcreReplace(ctx, re, tc.source, parts, true, time.Now().Add(-time.Second)); !r.IsError() || r.Error != types.E_INVARG {
			t.Errorf("replace %q after deadline = %+v, want E_INVARG", tc.pattern, r)
		}
	}
}

func TestPcreMatchUsesQuotaPolicy(t *testing.T) {
	ctx := newTestExecution()
	args := []types.Value{types.NewStr("ab"), types.NewStr(".")}
	for _, catchable := range []bool{false, true} {
		ctx.Session.applyServerOptionsSnapshot(&task.PendingServerOptions{MaxListValueBytes: 8, MaxConcatCatchable: catchable})
		checkPcreSpaceResult(t, builtinPcreMatch(ctx, args), catchable)
	}
}

func checkPcreSpaceResult(t *testing.T, result types.Result, catchable bool) {
	t.Helper()
	if catchable {
		if !result.IsError() || result.Error != types.E_QUOTA {
			t.Fatalf("catchable quota yielded %+v, want E_QUOTA", result)
		}
		return
	}
	if result.Flow != types.FlowException || result.Reason != types.ExceptionReasonSecondsBudget {
		t.Fatalf("uncatchable quota yielded %+v, want seconds abort", result)
	}
}

// pcrs keeps the subject before the match ($`) and after it ($') in the two
// slots after its last group, where groups 33 and 34 would be.
func TestPcreReplaceSubjectAroundMatch(t *testing.T) {
	xs := func(n int) string { return strings.Repeat("(x)?", n) }
	letters := "ABCDEFGHIJKLMNOPQRSTUVWXYZ[]^_`abcdefgh"
	for _, tc := range []struct{ subject, spec, want string }{
		{"abc", "s/b/[$`|$']/", "a[a|c]c"},
		{"abcbd", "s/b/<$`|$'>/g", "a<a|cbd>c<abc|d>d"},
		{"abc", "s//<$`|$'>/g", "<|abc>a<a|bc>b<ab|c>c<abc|>"},
		{"abc", "s/b/$'$`$&$'/", "acabcc"},
		{"abcabc", "s/(?<=a)b/[$`|$']/g", "a[a|cabc]ca[abca|c]c"},
		{"xabcx", "s/^x/[$`|$']/g", "[|abcx]abcx"},
		{"abc", "s/b/$`/T", "a$`c"},
		{"abc", "s/b/\\$`/", "a$`c"},
		{"abbc", "s/b" + xs(33) + "/[$33]/", "a[a]bc"},
		{"abbc", "s/b" + xs(34) + "/[$34]/", "a[bc]bc"},
		{"abbc", "s/b" + xs(34) + "/[$+]/", "a[bc]bc"},
		{"abbc", "s/b" + xs(35) + "/[$35]/", "E_INVARG"},
		{"abbc", "s/b" + xs(35) + "/[$+]/", "E_INVARG"},
		{"__" + letters, "s/A" + strings.Repeat("(.)", 33) + "/[$33|$`|$+|$']/", "__[__|__|__|defgh]defgh"},
	} {
		result := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
			types.NewStr(tc.subject), types.NewStr(tc.spec),
		})
		got := types.NewErr(result.Error).String()
		if result.IsNormal() {
			got = result.Val.Str()
		}
		if got != tc.want {
			t.Errorf("pcre_replace(%q, %q) = %q, want %q", tc.subject, tc.spec, got, tc.want)
		}
	}
}
