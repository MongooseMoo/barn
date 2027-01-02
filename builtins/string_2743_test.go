package builtins

import (
	"testing"
)

func TestStockCaptureName(t *testing.T) {
	for pattern, want := range map[string]string{
		"(?<customer_shipping_address_zip_code>a)": "PCRE2 compile error at offset 37: subpattern name is too long (maximum 32 code units)",
		"(?P<aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa>a)": "PCRE2 compile error at offset 37: subpattern name is too long (maximum 32 code units)",
		"(?'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'a)":  "PCRE2 compile error at offset 36: subpattern name is too long (maximum 32 code units)",
	} {
		_, err := cachedPCREPattern(pattern, true)
		if err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", pattern, err, want)
		}
	}
	for _, p := range []string{"(?<aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa>a)", "(?<=a)b", "\\Q(?<aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa>a)\\E"} {
		if _, err := cachedPCREPattern(p, true); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
}
