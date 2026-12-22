package types

import (
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

func TestStrAppendCharLenCache(t *testing.T) {
	cases := []struct {
		name, left, right   string
		coldLeft, coldRight bool
		wantCached          bool
	}{
		{name: "ASCII", left: "a", right: "b", wantCached: true},
		{name: "UTF-8", left: "é", right: "😀café", wantCached: true},
		{name: "cold ASCII suffix", left: "a", right: "b", coldRight: true, wantCached: true},
		{name: "cold UTF-8 suffix", left: "é", right: "😀", coldRight: true, wantCached: true},
		{name: "cold five-byte ASCII suffix", left: "a", right: "abcde", coldRight: true, wantCached: true},
		{name: "cold long UTF-8 suffix", left: "a", right: "café!", coldRight: true, wantCached: true},
		{name: "cold accumulator", left: "a", right: "abcde", coldLeft: true, coldRight: true},
		{name: "ASCII before continuation", left: "a", right: "\x80", wantCached: true},
		{name: "invalid lead before ASCII", left: "\xc3", right: "a", wantCached: true},
		{name: "invalid lead before UTF-8", left: "\xc3", right: "€", wantCached: true},
		{name: "join completes two-byte rune", left: "\xc3", right: "\xa9"},
		{name: "join completes three-byte rune", left: "\xe2\x82", right: "\xac"},
		{name: "join completes four-byte rune", left: "\xf0\x9f", right: "\x98\x80"},
		{name: "join stays invalid", left: "\xe0", right: "\x80\x80"},
	}
	paths := []struct {
		name          string
		newLeft       func(string) Value
		boxedLeft     bool
		wantWatermark bool
	}{
		{name: "copy string", newLeft: func(s string) Value { return NewStr("x" + s) }},
		{name: "grow buffer", newLeft: func(s string) Value {
			return NewStr(strings.Repeat("x", 16-len(s))).StrAppend(NewStr(s))
		}, boxedLeft: true},
		{name: "reuse buffer", newLeft: func(s string) Value {
			return NewStr("x").StrAppend(NewStr("x")).StrAppend(NewStr(s))
		}, boxedLeft: true, wantWatermark: true},
	}
	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					left, right := path.newLeft(tc.left), NewStr(tc.right)
					leftText := strings.Clone(left.Str())
					if !tc.coldLeft {
						left.StrCharLen()
					}
					if !tc.coldRight {
						right.StrCharLen()
					}
					joined := left.StrAppend(right)
					leftRep := left.strRep()
					if (leftRep != nil) != path.boxedLeft {
						t.Fatal("left operand did not exercise the expected representation")
					}
					if reused := leftRep != nil && leftRep.watermark != nil && joined.strRep().watermark == leftRep.watermark; reused != path.wantWatermark {
						t.Fatalf("reused backing buffer = %v, want %v", reused, path.wantWatermark)
					}
					wantText := leftText + tc.right
					if got := joined.Str(); got != wantText {
						t.Fatalf("joined bytes = %q, want %q", got, wantText)
					}
					wantCount := utf8.RuneCountInString(wantText)
					var wantCache int64
					if tc.wantCached && path.boxedLeft {
						wantCache = int64(wantCount)
					}
					if got := atomic.LoadInt64(&joined.strRep().chars); got != wantCache {
						t.Errorf("cached count before length read = %d, want %d", got, wantCache)
					}
					if tc.coldLeft && leftRep != nil {
						if got := atomic.LoadInt64(&leftRep.chars); got != 0 {
							t.Errorf("append populated the cold left count: %d", got)
						}
					}
					if got := joined.StrCharLen(); got != wantCount {
						t.Errorf("joined count = %d, want %d", got, wantCount)
					}
					if got := left.Str(); got != leftText {
						t.Errorf("left operand after append = %q, want %q", got, leftText)
					}
					if got, want := left.StrCharLen(), utf8.RuneCountInString(leftText); got != want {
						t.Errorf("left count after append = %d, want %d", got, want)
					}
				})
			}
		})
	}
}

func TestColdStrAppendDoesNotCountBoxedSuffix(t *testing.T) {
	left := NewStr("l").StrAppend(NewStr("eft"))
	right := NewStr("r").StrAppend(NewStr("ight"))
	got := left.StrAppend(right)
	if got.Str() != "leftright" || got.strRep().chars != 0 || right.strRep().chars != 0 {
		t.Fatal("appending to a cold buffer eagerly counted characters")
	}
}

func BenchmarkStrAppendThenCharLen(b *testing.B) {
	patterns := []struct {
		name   string
		chunks [2]string
		deltas [2]int
		fresh  bool
	}{
		{"ASCII", [2]string{"a", "a"}, [2]int{1, 1}, false},
		{"UTF8", [2]string{"€", "€"}, [2]int{1, 1}, false},
		{"SplitUTF8", [2]string{"\xe2\x82", "\xac"}, [2]int{2, -1}, false},
		{"ColdASCII5", [2]string{"abcde", "abcde"}, [2]int{5, 5}, true},
	}
	for _, pattern := range patterns {
		for _, count := range []int{1000, 10000} {
			b.Run(pattern.name+"/"+strconv.Itoa(count), func(b *testing.B) {
				chunks := [2]Value{NewStr(pattern.chunks[0]), NewStr(pattern.chunks[1])}
				b.ReportAllocs()
				for b.Loop() {
					accumulator := NewStr("")
					want := 0
					for i := range count {
						step := i % len(chunks)
						chunk := chunks[step]
						if pattern.fresh {
							chunk = NewStr(pattern.chunks[step])
						}
						accumulator = accumulator.StrAppend(chunk)
						want += pattern.deltas[step]
						if got := accumulator.StrCharLen(); got != want {
							b.Fatalf("length after %d appends = %d, want %d", i+1, got, want)
						}
					}
				}
			})
		}
	}
}
