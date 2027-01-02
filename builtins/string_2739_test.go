package builtins

import "testing"

func TestStockRepeatGrammar(t *testing.T) {
	for _, tc := range []struct{ pattern, subject, want string }{
		{"a{,2}", "aabb", ""}, {"a{1, 2}", "aabb", ""},
		{"a{,2}", "a{,2}", "a{,2}"}, {"(?<=a{,2})b", "a{,2}b", "b"},
		{"a{1, 2}", "a{1, 2}", "a{1, 2}"}, {"a{01,2}", "aaa", "aa"},
		{`\Qa{,2}\E`, "a{,2}", "a{,2}"}, {`a\{,2}`, "a{,2}", "a{,2}"},
		{"[{,2}]", "\\", ""}, {`\x{61}{1,2}`, "aa", "aa"},
	} {
		got := pcreMatchList(t, tc.subject, tc.pattern, 0, 0)
		if tc.want == "" {
			if got.Len() != 0 {
				t.Errorf("%q matched", tc.pattern)
			}
			continue
		}
		if got.Len() != 1 {
			t.Fatalf("%q got %v", tc.pattern, got)
		}
		if hit, _ := pcreCapture(t, got.Get(1), "0"); hit != tc.want {
			t.Errorf("%q: %q", tc.pattern, hit)
		}
	}
	const class = "[[:alpha:]{,2}]"
	if source, _, err := compileStockPCRE(class, 0); err != nil || source != class {
		t.Errorf("POSIX class changed: %q, %v", source, err)
	}
	_, err := cachedPCREPattern("a{,2}{1, 3}(", true)
	if e, ok := err.(*pcreCompileError); !ok || e.offset != uint64(len("a{,2}{1, 3}(")) {
		t.Errorf("original offset: %v", err)
	}
}
