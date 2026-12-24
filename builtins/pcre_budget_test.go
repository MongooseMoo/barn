package builtins

import (
	"regexp"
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
