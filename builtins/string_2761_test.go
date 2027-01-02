package builtins

import "testing"

func TestForwardedZero(t *testing.T) {
	for _, pattern := range []string{"%\\0", "%\\%0", "a%\\0"} {
		if _, _, err := translateMOOPattern(pattern, false); err == nil {
			t.Errorf("accepted %q", pattern)
		}
	}
	if got, _, err := translateMOOPattern("%0", false); err != nil || got != "0" {
		t.Fatalf("literal zero: %q, %v", got, err)
	}
}
