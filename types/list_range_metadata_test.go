package types

import "testing"

func TestListSliceKeepsCleanProofWithoutResolvingColdSource(t *testing.T) {
	base := NewList([]Value{NewInt(1), NewInt(2)})
	selected := base.Slice(1, 1)
	if base.sliceList().cachedFinalizableState() != finalizableUnknown || selected.sliceList().cachedFinalizableState() != finalizableNone {
		t.Fatal("slicing a cold list should resolve only the selected elements")
	}
	if base.MayHoldFinalizable() {
		t.Fatal("source unexpectedly holds a finalizable value")
	}
	selected = base.Slice(2, 2)
	if selected.sliceList().cachedFinalizableState() != finalizableNone || selected.Get(1).Int() != 2 {
		t.Fatal("slice failed to preserve the known clean proof or selected value")
	}
}

func TestReplaceListRangeMetadata(t *testing.T) {
	one := NewInt(1)
	two := NewInt(2)
	tainted := NewSingletonList(NewAnon(123))
	word := NewStr("three")
	for _, cached := range []bool{false, true} {
		for _, tc := range []struct {
			name            string
			prefix, suffix  int
			replacement     Value
			want            []Value
			wantFinalizable bool
		}{
			{"remove reference", 1, 2, NewSingletonList(two), []Value{one, two, word}, false},
			{"retain reference", 2, 3, NewSingletonList(two), []Value{one, tainted, two}, true},
			{"overlap", 2, 1, NewSingletonList(two), []Value{one, tainted, two, tainted, word}, true},
			{"replace all", 0, 3, NewSingletonList(tainted), []Value{tainted}, true},
			{"delete all", 0, 3, NewEmptyList(), nil, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				base := NewList([]Value{one, tainted, word})
				if cached {
					_ = base.ByteSize()
				}
				result := base.ReplaceListRange(tc.prefix, tc.suffix, tc.replacement)
				want := NewList(tc.want)
				if !result.Equal(want) || result.ByteSize() != want.ByteSize() || result.MayHoldFinalizable() != tc.wantFinalizable {
					t.Fatalf("result = %v, %d bytes, finalizable %v; want %v, %d bytes, finalizable %v",
						result, result.ByteSize(), result.MayHoldFinalizable(), want, want.ByteSize(), tc.wantFinalizable)
				}
			})
		}
	}
}
