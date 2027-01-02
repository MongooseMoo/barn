package builtins

import (
	"strings"
	"testing"
)

func TestStockCaptureName(t *testing.T) {
	for open, closeName := range map[string]string{"(?<": ">", "(?P<": ">", "(?'": "'"} {
		for _, name := range []string{strings.Repeat("a", 32), strings.Repeat("a", 33), "customer_shipping_address_zip_code"} {
			pattern := open + name + closeName + "a)"
			_, err := cachedPCREPattern(pattern, true)
			if len(name) <= 32 {
				if err != nil {
					t.Errorf("%q: %v", pattern, err)
				}
				continue
			}
			e, ok := err.(*pcreCompileError)
			if !ok || e.offset != uint64(len(open)+len(name)) || e.text() != "subpattern name is too long (maximum 32 code units)" {
				t.Errorf("%q: expected a length error at the end of the name, got %v", pattern, err)
			}
		}
	}
	for _, literal := range []string{"(?<=a)b", "\\Q(?<aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa>a)\\E", "[[:alpha:](?<aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa>a)]"} {
		if _, err := cachedPCREPattern(literal, true); err != nil {
			t.Errorf("%q: %v", literal, err)
		}
	}
}
