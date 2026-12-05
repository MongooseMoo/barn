package types

import "testing"

func TestListPermutationKeepsCachedMetadata(t *testing.T) {
	first, last := NewInt(4), NewStr("payload")
	for _, tc := range []struct {
		name   string
		middle Value
		warm   bool
		state  int8
	}{
		{"cold nested anonymous", NewSingletonList(NewAnon(23)), false, finalizableUnknown},
		{"cached clean", NewSingletonList(NewInt(7)), true, finalizableNone},
		{"cached nested anonymous", NewSingletonList(NewAnon(23)), true, finalizableMaybe},
		{"cached waif", NewWaif(7, 8), true, finalizableMaybe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := NewList([]Value{first, tc.middle, last})
			var size int64
			if tc.warm {
				size = int64(source.ByteSize())
				_ = source.MayHoldFinalizable()
			}
			elements := []Value{last, tc.middle, first}
			result := source.WithPermutedElements(elements)
			for _, list := range []Value{source, result} {
				if got := list.sliceList().byteSize.Load(); got != size {
					t.Fatalf("cached byte size = %d, want %d", got, size)
				}
				if got := list.sliceList().cachedFinalizableState(); got != tc.state {
					t.Fatalf("cached finalizable state = %d, want %d", got, tc.state)
				}
			}
			if result.Get(1) != last || result.Get(2) != tc.middle || result.Get(3) != first || source.Get(1) != first {
				t.Fatal("permutation changed an element or mutated the source")
			}
			if result.ByteSize() != source.ByteSize() || result.MayHoldFinalizable() != tc.middle.MayHoldFinalizable() {
				t.Fatal("permuted metadata differs from the original")
			}
		})
	}
}
