package builtins

import (
	"testing"
)

func TestStockNumericEscape(t *testing.T) {
	for pattern, want := range map[string]string{
		"\\x{ 61 }":   "PCRE2 compile error at offset 3: non-hex character in \\x{} (closing brace missing?)",
		"\\o{ 141 }":  "PCRE2 compile error at offset 3: non-octal character in \\o{} (closing brace missing?)",
		"\\x{6 1}":    "PCRE2 compile error at offset 4: non-hex character in \\x{} (closing brace missing?)",
		"\\x{61 }":    "PCRE2 compile error at offset 5: non-hex character in \\x{} (closing brace missing?)",
		"[\\o{ 141}]": "PCRE2 compile error at offset 4: non-octal character in \\o{} (closing brace missing?)",
	} {
		_, err := cachedPCREPattern(pattern, true)
		if err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", pattern, err, want)
		}
	}
	for _, p := range []string{"\\x{61}", "[\\o{141}]", "\\Q\\x{ 61 }\\E", "\\\\x{ 61 }"} {
		if _, err := cachedPCREPattern(p, true); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
}
