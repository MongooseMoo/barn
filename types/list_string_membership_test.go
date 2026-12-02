package types

import (
	"strings"
	"testing"
)

func TestListIndexOfStringMatchesValueEquality(t *testing.T) {
	for _, tc := range []struct{ left, right string }{
		{"AbCdEfGh", "aBcDeFgH"},
		{"ABCDefgH", "abcDefgX"},
		{"abcdefg@", "abcdefg" + string(byte(0x60))},
		{"abcdefg[", "abcdefg{"},
		{"item_499", "item_500"},
		{"item_499", "item_1"},
		{"xxxxxxxÀ", "xxxxxxxà"},
		{"xxxxxxxK", "xxxxxxxK"},
		{"xxxxxxx~0A", "xxxxxxx\n"},
		{"xxxxxx~0A", "xxxxxx~0a"},
		{"xxxxxx~0A", "xxxxxx~0b"},
		{"xxxxxxx\xc0A", "xxxxxxx\xc0a"},
		{"xxxxxxx\xc0A", "xxxxxxx\xe0a"},
		{"xxxxxxxxxxxÀ\xff", "xxxxxxxxxxxà\xff"},
	} {
		for _, prefix := range []string{"", "ordinary", "Ordinary", strings.Repeat("Ab", 8)} {
			a, b := prefix+tc.left, strings.ToLower(prefix)+tc.right
			list := NewList2(NewInt(0), NewStr(b))
			want := 0
			if NewStr(a).Equal(NewStr(b)) {
				want = 2
			}
			if got := list.ListIndexOfString(a, false); got != want {
				t.Errorf("folded membership of %q in %q = %v, want %v", a, b, got, want)
			}
			want = 0
			if a == b {
				want = 2
			}
			if got := list.ListIndexOfString(a, true); got != want {
				t.Errorf("exact membership of %q in %q = %v, want %v", a, b, got, want)
			}
		}
	}
}
