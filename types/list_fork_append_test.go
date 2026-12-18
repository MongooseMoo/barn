package types

import "testing"

func TestAppendFromSharedPrefixCopiesExactlyAndKeepsGrowthAmortized(t *testing.T) {
	list := NewEmptyList()
	for i := range 100 {
		list = list.Append(NewInt(int64(i)))
	}
	first := list.Append(NewInt(100)) // claims the shared frontier in place
	fork := list.Append(NewInt(101))  // frontier taken: a branch from the prefix
	if got, want := cap(fork.sliceList().elements), 101; got != want {
		t.Fatalf("fork capacity = %d, want exact %d", got, want)
	}
	if first.Get(101).Int() != 100 || fork.Get(101).Int() != 101 || list.Len() != 100 {
		t.Fatal("branches share or modified each other's elements")
	}
	grown := fork.Append(NewInt(102))
	if got := cap(grown.sliceList().elements); got < 2*101 {
		t.Fatalf("append from the fork's own frontier grew to capacity %d, want amortized growth", got)
	}
	in := grown.Append(NewInt(103))
	if &in.sliceList().elements[0] != &grown.sliceList().elements[0] {
		t.Fatal("append after growth did not reuse the grown backing array")
	}
}
