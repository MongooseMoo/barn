package builtins

import (
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestFoldSingleByteSearchBlocks(t *testing.T) {
	// Put every possible byte in every lane, with other matching and
	// nonmatching bytes nearby. Invalid high bytes must compare unchanged.
	needles := []string{"ACT", "aCT!", "A", "@", "`", "\xff", "\xffA"}
	for b := 0; b < 256; b++ {
		for padding := 0; padding < 8; padding++ {
			pad := strings.Repeat("x", padding)
			haystack := pad + "Ac" + string(byte(b)) + "!aCt!AXT!AC\xff\xffA" + pad
			for _, needle := range needles {
				first, last := -1, -1
				for i := 0; i+len(needle) <= len(haystack); i++ {
					if equalFoldSingleByte(haystack[i:i+len(needle)], needle) {
						if first < 0 {
							first = i
						}
						last = i
					}
				}
				if got := indexFoldSingleByte(haystack, needle); got != first {
					t.Fatalf("forward %q in %q = %d, want %d", needle, haystack, got, first)
				}
				if got := lastIndexFoldSingleByte(haystack, needle); got != last {
					t.Fatalf("reverse %q in %q = %d, want %d", needle, haystack, got, last)
				}
			}
		}
	}
}

// These cases cover both the one-byte-per-character paths of index, rindex,
// strtr and case-insensitive strsub and their character paths: an invalid high
// byte is one character that only equals itself, and a multibyte character can
// fold to ASCII (U+212A KELVIN SIGN lowercases to "k").

func strArgs(vals ...any) []types.Value {
	args := make([]types.Value, len(vals))
	for i, v := range vals {
		switch v := v.(type) {
		case string:
			args[i] = types.NewStr(v)
		case int:
			args[i] = types.NewInt(int64(v))
		}
	}
	return args
}

func TestIndexRindexSearchPaths(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*Execution, []types.Value) types.Result
		args []types.Value
		want int64
	}{
		{"index folds ascii", builtinIndex, strArgs("Hello World", "WORLD"), 7},
		{"index case matters", builtinIndex, strArgs("Hello World", "WORLD", 1), 0},
		{"index high byte matches itself", builtinIndex, strArgs("ab\xffAB", "\xffab"), 3},
		{"index high byte matches nothing else", builtinIndex, strArgs("ab\xffAB", "\xfeab"), 0},
		{"index offset", builtinIndex, strArgs("aXbxc", "x", 0, 2), 2},
		{"index needle longer than rest", builtinIndex, strArgs("abc", "bcd"), 0},
		{"index kelvin folds to k", builtinIndex, strArgs("xK", "k"), 2},
		{"index kelvin case matters", builtinIndex, strArgs("xK", "k", 1), 0},
		{"index multibyte offset", builtinIndex, strArgs("éaéa", "A", 0, 2), 2},
		{"index invalid byte in multibyte string", builtinIndex, strArgs("é\xc3é", "\xc3"), 2},
		{"index partial character is not a match", builtinIndex, strArgs("é", "\xc3"), 0},
		{"rindex folds ascii", builtinRindex, strArgs("abcABC", "abc"), 4},
		{"rindex case matters", builtinRindex, strArgs("abcABC", "abc", 1), 1},
		{"rindex offset", builtinRindex, strArgs("abcABC", "abc", 0, -1), 1},
		{"rindex empty needle", builtinRindex, strArgs("abc", ""), 4},
		{"rindex empty needle offset", builtinRindex, strArgs("abc", "", 0, -1), 3},
		{"rindex high byte", builtinRindex, strArgs("\xffa\xffA", "\xffa"), 3},
		{"rindex multibyte fold", builtinRindex, strArgs("éxÉx", "É"), 3},
		{"rindex invalid lead byte at end", builtinRindex, strArgs("x\xc3\x80\xc3z\xc3é\xc3", "\xc3"), 7},
		{"rindex invalid lead byte near end", builtinRindex, strArgs("x\xc3\x80\xc3z\xc3é\xc3", "\xc3", 0, -1), 5},
		{"rindex invalid lead byte before offset", builtinRindex, strArgs("x\xc3\x80\xc3z\xc3é\xc3", "\xc3", 0, -4), 3},
		{"rindex partial multibyte character is not a match", builtinRindex, strArgs("é", "\xc3"), 0},
		{"rindex multibyte needle folds to ASCII", builtinRindex, strArgs("ékaK", "K"), 4},
	}
	ctx := newTestExecution()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.fn(ctx, tt.args)
			if got.IsError() || got.Val.Int() != tt.want {
				t.Fatalf("got %v (error %s), want %d", got.Val, got.Error, tt.want)
			}
		})
	}
}

func TestStrtrTranslationPaths(t *testing.T) {
	tests := []struct {
		name string
		args []types.Value
		want string
	}{
		{"ascii", strArgs("Hello", "lo", "01"), "He001"},
		{"case of source kept", strArgs("HELLO", "lo", "ab"), "HEAAB"},
		{"last duplicate wins folded", strArgs("aA", "aA", "xy"), "yY"},
		{"last duplicate wins case matters", strArgs("aA", "aA", "xy", 1), "xy"},
		{"short to deletes", strArgs("abcabc", "bc", "X", 1), "aXaX"},
		{"high bytes match only themselves", strArgs("a\xffA", "\xffa", "zq"), "qzQ"},
		{"high byte replacement keeps no case", strArgs("A", "a", "\xff"), "\xff"},
		{"empty from", strArgs("abc", "", "x"), "abc"},
		{"no translated bytes", strArgs("a\xffBc", "dE", "xy"), "a\xffBc"},
		{"first translated byte after kept prefix", strArgs("prefix:B", "b", "x"), "prefix:X"},
		{"multibyte case of source kept", strArgs("Äbc", "ä", "ö"), "Öbc"},
		{"kelvin folds to k", strArgs("xK", "k", "m"), "xM"},
		{"invalid byte in multibyte string", strArgs("é\xff", "\xff", "z", 1), "éz"},
		{"invalid byte source keeps replacement", strArgs("é\xffa", "\xffA", "zq"), "ézq"},
		{"multibyte deletion", strArgs("éaéb", "éb", "E"), "eae"},
		{"multibyte deletion case matters", strArgs("éaéb", "éb", "E", 1), "EaE"},
		{"long folded map keeps last key and deletes", strArgs("Kk\xffé", "abcdefghijklmnopK\xff", "0123456789ABCDEFg"), "Ggé"},
		{"long sensitive map distinguishes unicode", strArgs("Kk\xffé", "abcdefghijklmnopK\xff", "0123456789ABCDEFg", 1), "gAé"},
	}
	ctx := newTestExecution()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := builtinStrtr(ctx, tt.args)
			if got.IsError() || got.Val.Str() != tt.want {
				t.Fatalf("got %q (error %s), want %q", got.Val.Str(), got.Error, tt.want)
			}
		})
	}
}

func TestStrsubCaseInsensitivePaths(t *testing.T) {
	tests := []struct {
		subject, old, new, want string
	}{
		{"A\xffbA\xffB", "a\xffb", "-", "--"},
		{"a\xfeb", "a\xffb", "-", "a\xfeb"},
		{"Grüße GRÜSSE", "grü", "x", "xße xSSE"},
		{"K1 k2", "k", "m", "m1 m2"},
		{"é\xc3é", "\xc3", "-", "é-é"},
		{"élan: kKK", "K", "x", "élan: xxx"},
		{"éx xé XÉ", "xÉ", "-", "éx - -"},
		{"éèé", "\xc3", "-", "éèé"},
		{"", "absent", "-", ""},
		{"aaa", "aa", "b", "ba"},
	}
	ctx := newStrsubLimitExecution(defaultMaxStringConcat)
	for _, tt := range tests {
		got := builtinStrsub(ctx, strsubArgs(tt.subject, tt.old, tt.new, false))
		if got.IsError() || got.Val.Str() != tt.want {
			t.Fatalf("strsub(%q, %q, %q) = %q (error %s), want %q", tt.subject, tt.old, tt.new, got.Val.Str(), got.Error, tt.want)
		}
	}
}

const reversePhrase = "The quick brown Fox jumps, 42; "

func BenchmarkReverseString(b *testing.B) {
	s := strings.Repeat(reversePhrase, 256)
	for _, n := range []int{78, 128, 129, len(s)} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.SetBytes(int64(n))
			benchStringBuiltin(b, builtinReverse, types.NewStr(s[:n]))
		})
	}
}

func TestReverseStringCharacterBoundaries(t *testing.T) {
	ctx := newTestExecution()
	for _, tc := range []struct{ input, want string }{
		{"", ""},
		{"\xff", "\xff"},
		{"report", "troper"},
		{"é界🙂", "🙂界é"},
		{"aé\xff\xc3z", "z\xc3\xfféa"},
		{"\x80\xc2", "\xc2\x80"},
		{strings.Repeat(reversePhrase, 256), strings.Repeat(" ;24 ,spmuj xoF nworb kciuq ehT", 256)},
		{strings.Repeat("ab", 64) + "\xff", "\xff" + strings.Repeat("ba", 64)},
		{strings.Repeat("a", 126) + "é", "é" + strings.Repeat("a", 126)},
		{strings.Repeat("a", 126) + "é\xff", "\xffé" + strings.Repeat("a", 126)},
	} {
		got, found := ctx.Session.CallByNameWithExecution("reverse", ctx, strArgs(tc.input))
		if !found || got.IsError() || got.Val.Str() != tc.want {
			t.Fatalf("reverse(%q) = %q (error %s), want %q", tc.input, got.Val.Str(), got.Error, tc.want)
		}
	}
}

func TestNaturalSortEqualDigitRuns(t *testing.T) {
	unsorted := strArgs("report12z", "report0012Z", "report2", "report12 a", "report0012a", "report12")
	want := []string{"report0012a", "report0012Z", "report2", "report12", "report12 a", "report12z"}
	got := sortCallback(types.NewList(unsorted), types.Value{}, false, true, false)
	for i, expected := range want {
		if actual := got.Get(i + 1).Str(); actual != expected {
			t.Fatalf("natural sort element %d = %q, want %q", i+1, actual, expected)
		}
	}
}

// Unused capture groups share one {0, -1} list; the result is unchanged and
// appending to a shared group leaves it intact.
func TestMatchUnusedGroupsShared(t *testing.T) {
	ctx := newTestExecution()
	got := builtinMatch(ctx, strArgs("abc", "%(b%)"))
	if got.IsError() {
		t.Fatalf("match error %s", got.Error)
	}
	want := `{2, 2, {{2, 2}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}}, "abc"}`
	if s := got.Val.String(); s != want {
		t.Fatalf("match = %s, want %s", s, want)
	}
	grown := got.Val.Get(3).Get(2).Append(types.NewInt(5))
	if grown.Len() != 3 || unusedMatchGroup.Len() != 2 || got.Val.Get(3).Get(3).Len() != 2 {
		t.Fatalf("appending to a shared unused group changed it: %v, shared %v", grown, unusedMatchGroup)
	}
	none := builtinMatch(ctx, strArgs("abc", "x"))
	if none.IsError() || none.Val.Type() != types.TYPE_LIST || none.Val.Len() != 0 {
		t.Fatalf("no-match = %v (error %s), want {}", none.Val, none.Error)
	}
}

func TestMatchResultCharacterOffsetsAndMetadata(t *testing.T) {
	subject := types.NewStr("éx1 éy2")
	args := []types.Value{subject, types.NewStr("%([xy]%)%([0-9]%)")}
	for _, test := range []struct {
		name  string
		match func(*Execution, []types.Value) types.Result
		start int64
	}{
		{"match", builtinMatch, 2},
		{"rmatch", builtinRmatch, 6},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := test.match(nil, args)
			result := got.Val
			if got.IsError() || result.Type() != types.TYPE_LIST || result.Len() != 4 {
				t.Fatalf("%s = %+v, want a match result", test.name, got)
			}
			groups := result.Get(3)
			if result.CouldHoldFinalizable() || groups.CouldHoldFinalizable() || result.Get(4) != subject {
				t.Fatalf("match result did not preserve its subject and finalization proof: %s", result)
			}
			if result.Get(1).Int() != test.start || result.Get(2).Int() != test.start+1 || groups.Len() != 9 {
				t.Fatalf("unexpected match ranges: %s", result)
			}
			for i := 1; i <= groups.Len(); i++ {
				start, end := int64(0), int64(-1)
				if i <= 2 {
					start = test.start + int64(i-1)
					end = start
				}
				group := groups.Get(i)
				if group.CouldHoldFinalizable() || !group.Equal(types.NewList2(types.NewInt(start), types.NewInt(end))) {
					t.Fatalf("capture %d = %s, want {%d, %d} without finalizable values", i, group, start, end)
				}
			}
		})
	}
}
