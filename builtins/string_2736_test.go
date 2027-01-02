package builtins

import "testing"

func TestLineAnchorPrecedence(t *testing.T) {
	for _, op := range []string{"?", "*", "+", "*?+"} {
		for _, prefix := range []string{"", "%(", "a%|"} {
			tail := "b"
			if prefix == "%(" {
				tail += "%)"
			}
			got, _, err := translateMOOPattern(prefix+"^"+op+tail, false)
			want, _, _ := translateMOOPattern(prefix+"^"+tail, false)
			if err != nil || got != want {
				t.Errorf("%q %q: %q, %v, want %q", prefix, op, got, err, want)
			}
		}
	}
}
