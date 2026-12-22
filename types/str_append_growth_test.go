package types

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStrAppendCapacity(t *testing.T) {
	for _, size := range []int{2, 33, 1025, 5001, 10001} {
		suffix := strings.Repeat("x", size-1)
		result := NewStr("y").StrAppend(NewStr(suffix))
		if got := cap(result.strRep().data); got != size {
			t.Errorf("length %d retained capacity %d, want %d", size, got, size)
		}
		if result.strRep().watermark != nil {
			t.Error("exact-size result allocated unused growth metadata")
		}
	}

	// A splice also has a strRep, but has no append history.
	spliced := NewStr("abc").SpliceStr(1, 2, 2, NewStr("X"))
	first := spliced.StrAppend(NewStr("d"))
	if got := cap(first.strRep().data); got != 4 {
		t.Errorf("first append after splice retained capacity %d, want 4", got)
	}
	second := first.StrAppend(NewStr("e"))
	if got := cap(second.strRep().data); got <= 5 {
		t.Fatalf("second append left no spare capacity, got %d", got)
	}
	third := second.StrAppend(NewStr("f"))
	if third.strRep().watermark != second.strRep().watermark || third.Str() != "aXcdef" || second.Str() != "aXcde" {
		t.Fatal("third append did not reuse the buffer while preserving the second result")
	}
}

func TestStrPrependGrowth(t *testing.T) {
	for _, alternate := range []bool{false, true} {
		s := NewStr("")
		y := NewStr("y")
		copied := 0
		for i := range 20000 {
			prev := s
			if alternate && i%2 == 0 {
				s = s.StrAppend(y)
			} else {
				s = y.StrAppend(s)
			}
			if i > 1 && (prev.strRep().watermark == nil || prev.strRep().watermark != s.strRep().watermark) {
				copied += i
			}
			if copied > 10*(i+1) {
				t.Fatalf("alternate=%v: copied %d prior bytes in %d steps", alternate, copied, i+1)
			}
		}
		if s.Str() != strings.Repeat("y", 20000) {
			t.Errorf("alternate=%v: incorrect bytes, length %d", alternate, s.Len())
		}
	}
}

func TestStrPrependBranches(t *testing.T) {
	middle := NewStr("ab").StrAppend(NewStr("cd")).StrAppend(NewStr("ef"))
	middle = NewStr("0").StrAppend(middle)
	left := NewStr("L").StrAppend(middle)
	right := middle.StrAppend(NewStr("R"))
	// Each branch now runs into bytes claimed by the other branch.
	if got := left.StrAppend(NewStr("!")).Str(); got != "L0abcdef!" {
		t.Fatal(got)
	}
	if got := NewStr("?").StrAppend(right).Str(); got != "?0abcdefR" {
		t.Fatal(got)
	}
	if got := right.StrAppend(left).Str(); got != "0abcdefRL0abcdef" {
		t.Fatal(got)
	}
	if left.Str() != "L0abcdef" || right.Str() != "0abcdefR" || middle.Str() != "0abcdef" {
		t.Fatal("a branch overwrote bytes visible through an alias")
	}
}

func TestStrPrependCharLen(t *testing.T) {
	for _, tc := range []struct{ prefix, suffix string }{
		{"猫", "é"}, {"\xc3", "\xa9"}, {"\xe2\x82", "\xac"}, {"\xf0", "\x9f\x98\x80"},
	} {
		s := NewStr(tc.suffix).StrAppend(NewStr("!"))
		s.StrCharLen()
		for range 32 {
			before := strings.Clone(s.Str())
			next := NewStr(tc.prefix).StrAppend(s)
			want := tc.prefix + before
			if got := next.strRep().chars; tc.prefix == "猫" && int(got) != utf8.RuneCountInString(want) {
				t.Fatalf("lost cached count on prepend: %d for %q", got, want)
			}
			if next.Str() != want || next.StrCharLen() != utf8.RuneCountInString(want) || s.Str() != before {
				t.Fatalf("prepend %q to %q produced %q, %d characters", tc.prefix, before, next.Str(), next.StrCharLen())
			}
			s = next
		}
	}
}

func BenchmarkStrAppendGrowth(b *testing.B) {
	y := NewStr("y")
	for _, count := range []int{1000, 10000, 20000, 100000} {
		b.Run("prepend/"+strconv.Itoa(count), func(b *testing.B) {
			for b.Loop() {
				s := NewStr("")
				for range count {
					s = y.StrAppend(s)
				}
			}
		})
		b.Run("append/"+strconv.Itoa(count), func(b *testing.B) {
			for b.Loop() {
				s := NewStr("")
				for range count {
					s = s.StrAppend(y)
				}
			}
		})
	}
}
