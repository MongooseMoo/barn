package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestStockBracedReference(t *testing.T) {
	ctx := newTestExecution()
	for pattern, want := range map[string]string{
		"(a)\\g{ 1 }":     "PCRE2 compile error at offset 6: subpattern name expected",
		"(?<a>a)\\g{ a }": "PCRE2 compile error at offset 10: subpattern name expected",
		"(a)\\g{1 }":      "PCRE2 compile error at offset 5: \\g is not followed by a braced, angle-bracketed, or quoted name/number or by a plain number",
		"(?<a>a)\\g{a }":  "PCRE2 compile error at offset 11: syntax error in subpattern name (missing terminator?)",
		"(?<a>a)\\k{ a }": "PCRE2 compile error at offset 10: subpattern name expected",
	} {
		got := builtinPcreMatch(ctx, []types.Value{types.NewStr("aabb"), types.NewStr(pattern), types.NewInt(0), types.NewInt(0)})
		if got.Error != types.E_INVARG || got.ErrorMessage() != want {
			t.Errorf("%q: %v, want E_INVARG with %q", pattern, got, want)
		}
	}
	for pattern, input := range map[string]string{
		"(a)\\g{1}": "aa", "(?<a>a)\\g{a}": "aa", "\\Q\\g{ 1 }\\E": "\\g{ 1 }",
	} {
		matches := pcreMatchList(t, input, pattern, 0, 0)
		if matches.Len() == 0 {
			t.Errorf("%q did not match %q", pattern, input)
		}
	}
}
