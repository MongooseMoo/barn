package builtins

import "testing"

func TestPcreBranchResetUsesLogicalSlotsForBackreferences(t *testing.T) {
	pattern := "(r)(?|(a)|(b)(c))(d)\\2"
	for _, tc := range []struct {
		subject string
		capture string
	}{
		{"rada", "a"},
		{"rbcdb", "b"},
	} {
		matches := pcreMatchList(t, tc.subject, pattern, 1, 0)
		if matches.Len() != 1 {
			t.Fatalf("pcre_match(%q, %q) = %v", tc.subject, pattern, matches)
		}
		if got, _ := pcreCapture(t, matches.Get(1), "2"); got != tc.capture {
			t.Errorf("group 2 = %q, want %q", got, tc.capture)
		}
		if got, _ := pcreCapture(t, matches.Get(1), "4"); got != "d" {
			t.Errorf("group 4 = %q, want d", got)
		}
	}
}

func TestPcreBranchResetNamedSlots(t *testing.T) {
	const pattern = "(?|(?P<x>a)|(?P<x>b))(?P=x)"
	for _, want := range []string{"a", "b"} {
		matches := pcreMatchList(t, want+want, pattern, 1, 0)
		if matches.Len() != 1 {
			t.Fatalf("pcre_match(%q, %q) = %v", want+want, pattern, matches)
		}
		if got, _ := pcreCapture(t, matches.Get(1), "x"); got != want {
			t.Errorf("group x = %q, want %q", got, want)
		}
	}
}
