package builtins

import (
	"testing"
)

func TestStockInlineOptions(t *testing.T) {
	for pattern, want := range map[string]string{
		"(?r)a":   "PCRE2 compile error at offset 2: unrecognized character after (? or (?-",
		"(?aD)a":  "PCRE2 compile error at offset 2: unrecognized character after (? or (?-",
		"(?i-r)a": "PCRE2 compile error at offset 4: unrecognized character after (? or (?-",
		"(?a:a)":  "PCRE2 compile error at offset 2: unrecognized character after (? or (?-",
		"(?r:a)":  "PCRE2 compile error at offset 2: unrecognized character after (? or (?-",
	} {
		_, err := cachedPCREPattern(pattern, true)
		if err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", pattern, err, want)
		}
	}
	for _, p := range []string{"(?i:a)", "(?im-s)a", "[(?a)]", "(?#(?r)a", "\\Q(?aD)\\E"} {
		if _, err := cachedPCREPattern(p, true); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
}
