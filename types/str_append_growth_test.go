package types

import (
	"strings"
	"testing"
)

func TestStrAppendCapacity(t *testing.T) {
	for _, size := range []int{2, 33, 1025, 5001, 10001} {
		suffix := strings.Repeat("x", size-1)
		result := NewStr("y").StrAppend(NewStr(suffix))
		if got := cap(result.strRep().data); got != size {
			t.Errorf("length %d retained capacity %d, want %d", size, got, size)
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

func BenchmarkStrAppendGrowth(b *testing.B) {
	y := NewStr("y")
	b.Run("prepend", func(b *testing.B) {
		for b.Loop() {
			s := NewStr("")
			for range 20000 {
				s = y.StrAppend(s)
			}
		}
	})
	b.Run("append", func(b *testing.B) {
		for b.Loop() {
			s := NewStr("")
			for range 20000 {
				s = s.StrAppend(y)
			}
		}
	})
}
