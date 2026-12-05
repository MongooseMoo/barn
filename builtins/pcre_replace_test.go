package builtins

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestPcreReplaceFastPathText(t *testing.T) {
	for _, tc := range []struct{ subject, spec, want string }{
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
	} {
		result := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
			types.NewStr(tc.subject), types.NewStr(tc.spec),
		})
		if !result.IsNormal() || result.Val.Str() != tc.want {
			t.Errorf("pcre_replace(%q, %q) = %+v, want %q", tc.subject, tc.spec, result, tc.want)
		}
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
		ctx.Session.applyServerOptionsSnapshot(&task.PendingServerOptions{MaxStringConcat: 2})
		if r := pcreReplace(ctx, re, tc.source, parts, true, time.Now().Add(time.Minute)); !r.IsError() || r.Error != types.E_QUOTA {
			t.Errorf("replace %q under string limit = %+v, want E_QUOTA", tc.pattern, r)
		}
		if r := pcreReplace(ctx, re, tc.source, parts, true, time.Now().Add(-time.Second)); !r.IsError() || r.Error != types.E_INVARG {
			t.Errorf("replace %q after deadline = %+v, want E_INVARG", tc.pattern, r)
		}
	}
}
