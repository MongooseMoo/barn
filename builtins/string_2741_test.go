package builtins

import (
	"testing"
)

func TestStockBracedReference(t *testing.T) {
	for pattern, want := range map[string]string{
		"(a)\\g{ 1 }":     "PCRE2 compile error at offset 6: subpattern name expected",
		"(?<a>a)\\g{ a }": "PCRE2 compile error at offset 10: subpattern name expected",
		"(a)\\g{1 }":      "PCRE2 compile error at offset 5: \\g is not followed by a braced, angle-bracketed, or quoted name/number or by a plain number",
		"(?<a>a)\\g{a }":  "PCRE2 compile error at offset 11: syntax error in subpattern name (missing terminator?)",
		"(?<a>a)\\k{ a }": "PCRE2 compile error at offset 10: subpattern name expected",
	} {
		_, err := cachedPCREPattern(pattern, true)
		if err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", pattern, err, want)
		}
	}
	for _, p := range []string{"(a)\\g{1}", "(?<a>a)\\g{a}", "\\Q\\g{ 1 }\\E"} {
		if _, err := cachedPCREPattern(p, true); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
}
