package builtins

import "testing"

func TestStockInlineOptions(t *testing.T) {
	for pattern, offset := range map[string]uint64{
		"(?r)a": 2, "(?aD)a": 2, "(?i-r)a": 4, "(?a:a)": 2, "(?r:a)": 2,
	} {
		_, err := cachedPCREPattern(pattern, true)
		e, ok := err.(*pcreCompileError)
		if !ok || e.offset != offset || e.text() != "unrecognized character after (? or (?-" {
			t.Errorf("%q: %v, want unknown modifier at %d", pattern, err, offset)
		}
	}
	for pattern, subject := range map[string]string{
		"(?i:a)": "A", "(?im-s)a": "A", "[(?a)]": "a", "(?#(?r)a": "a",
		"\\Q(?aD)\\E": "(?aD)", "[[:digit:](?a)]": "a",
	} {
		if pcreMatchList(t, subject, pattern, 1, 0).Len() != 1 {
			t.Errorf("%q did not match %q", pattern, subject)
		}
	}
}
