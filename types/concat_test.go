package types

import (
	"strings"
	"testing"
)

func TestConcatFrontierPreservesAliases(t *testing.T) {
	one, two, three := NewInt(1), NewInt(2), NewInt(3)
	base := NewList([]Value{one, one, one, one, one, one, one, one})
	branch := base.Concat(NewList([]Value{two}))
	chunk := NewList([]Value{NewList([]Value{NewAnon(9), NewWaif(1, 2)})})
	long := branch.Concat(chunk)
	clean := branch.Concat(NewList([]Value{one}))
	sibling := branch.Append(three)
	if clean.sliceList().watermark == nil || clean.sliceList().watermark != branch.sliceList().watermark ||
		long.sliceList().watermark == branch.sliceList().watermark ||
		sibling.sliceList().watermark == branch.sliceList().watermark {
		t.Fatal("concat must claim the available frontier once and isolate a finalizable suffix")
	}
	for _, tc := range []struct {
		value       Value
		length      int
		last        Value
		finalizable bool
	}{
		{base, 8, one, false},
		{branch, 9, two, false},
		{long, 10, chunk.Elements()[0], true},
		{sibling, 10, three, false},
	} {
		size := listVarOverhead
		for _, element := range tc.value.Elements() {
			size += ValueBytes(element)
		}
		if tc.value.Len() != tc.length || tc.value.Elements()[tc.length-1] != tc.last ||
			tc.value.ByteSize() != size || tc.value.MayHoldFinalizable() != tc.finalizable {
			t.Fatalf("unexpected list content or metadata at length %d: %v", tc.length, tc.value)
		}
	}
}

func TestConcatConcurrentBranches(t *testing.T) {
	one, two, three := NewInt(1), NewInt(2), NewInt(3)
	base := NewList([]Value{one, one, one, one, one, one, one, one}).Append(two)
	start := make(chan struct{})
	results := make(chan Value, 2)
	go func() {
		<-start
		results <- base.Concat(NewList([]Value{one, two, three}))
	}()
	go func() {
		<-start
		results <- base.Concat(NewList([]Value{three, two, one}))
	}()
	close(start)
	first, second := <-results, <-results
	if base.Len() != 9 || base.Elements()[8] != two || first.Len() != 12 || second.Len() != 12 ||
		first.Elements()[9] != second.Elements()[11] || second.Elements()[9] != first.Elements()[11] ||
		first.Elements()[9] == second.Elements()[9] {
		t.Fatalf("concat branches have incorrect contents: %v, %v, %v", base, first, second)
	}
}

func TestStrAppendEmptyPreservesAliases(t *testing.T) {
	empty := NewStr("")
	base := NewStr(strings.Repeat("é", 8)).StrAppend(NewStr("a"))
	for _, result := range []Value{empty.StrAppend(base), base.StrAppend(empty)} {
		if result.strRep() != base.strRep() {
			t.Fatal("concatenating with an empty string must reuse the populated representation")
		}
		if got := result.StrAppend(NewStr("b")).Str(); got != strings.Repeat("é", 8)+"ab" {
			t.Fatalf("unexpected concatenated string: %q", got)
		}
	}
	if got := base.Str(); got != strings.Repeat("é", 8)+"a" {
		t.Fatalf("unexpected original string: %q", got)
	}
}

func BenchmarkConcatReportedShapes(b *testing.B) {
	b.Run("list_extend", func(b *testing.B) {
		chunk := NewList([]Value{NewInt(1), NewInt(2), NewInt(3), NewInt(4)})
		b.ReportAllocs()
		for b.Loop() {
			acc := NewList(nil)
			for range 2000 {
				acc = acc.Concat(chunk)
			}
			if acc.Len() != 8000 {
				b.Fatal(acc.Len())
			}
		}
	})
	b.Run("empty_string_prefix", func(b *testing.B) {
		empty, source := NewStr(""), NewStr(strings.Repeat("a", 16384))
		b.ReportAllocs()
		for b.Loop() {
			for range 2000 {
				if result := empty.StrAppend(source); result.strRep().byteLen() != 16384 {
					b.Fatal(result)
				}
			}
		}
	})
}
