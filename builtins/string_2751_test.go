package builtins

import (
	"strings"
	"testing"
)

func TestURLDecodeSpans(t *testing.T) {
	for input, want := range map[string]string{"plain + text": "plain + text", "%z%41%": "%zA%", "%41%42+%00tail": "AB+", "%%25%a": "%%%a", "%fe%ff": "\xfe\xff"} {
		if got := toastURLDecode(input); got != want {
			t.Errorf("%q decoded to %q, want %q", input, got, want)
		}
	}
}

func BenchmarkURLDecodePlain(b *testing.B) {
	s := strings.Repeat("a B cD 09!", 512)
	for b.Loop() {
		toastURLDecode(s)
	}
}
