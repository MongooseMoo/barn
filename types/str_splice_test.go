package types

import "testing"

func TestStringSpliceCharacterCount(t *testing.T) {
	for _, tc := range []struct {
		name, input, insert, want string
		prefix, suffix, kept      int
		cached, count             int
	}{
		{"multibyte replacement", "a猫bç", "é", "aébç", 1, 4, 3, 4, 4},
		{"overlapping retained spans", "a猫b", "é", "a猫é猫b", 4, 1, 4, 5, 5},
		{"two byte halves", "\xc2X\xa2", "", "¢", 1, 2, 2, 0, 1},
		{"completed by replacement", "\xe2X\xac", "\x82", "€", 1, 2, 2, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := NewStr(tc.input)
			got := base.SpliceStr(tc.prefix, tc.suffix, tc.kept, NewStr(tc.insert))
			var cached int64
			if rep := got.strRep(); rep != nil {
				cached = rep.chars
			}
			if got.Str() != tc.want || cached != int64(tc.cached) || got.StrCharLen() != tc.count {
				t.Fatalf("splice = %q with cached/actual lengths %d/%d, want %q %d/%d",
					got.Str(), cached, got.StrCharLen(), tc.want, tc.cached, tc.count)
			}
		})
	}
	base := NewStr("a猫b")
	if got := base.SpliceStr(1, 4, 2, NewStr("猫")); got != base {
		t.Fatal("byte-identical assignment failed to reuse the original string")
	}
}
