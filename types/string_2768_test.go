package types

import (
	"testing"
)

func TestRetainedStringBranches(t *testing.T) {
	base := NewStr("abcdefghijklmnopqrstuvwxyz")
	for range 6 {
		base = base.StrAppend(base)
	}
	prefix := base.Str()
	first := base.StrAppend(NewStr("X"))
	second := base.StrAppend(NewStr("Y"))
	child := second.StrAppend(NewStr("Z"))
	if base.Str() != prefix || first.Str() != prefix+"X" || second.Str() != prefix+"Y" || child.Str() != prefix+"YZ" {
		t.Fatal("sibling append changed a retained string")
	}
	if got := cap(second.strRep().data); got != len(prefix)+1 {
		t.Fatalf("reserved %d bytes for a sibling", got)
	}
}

func BenchmarkRetainedStringAppend(b *testing.B) {
	base := NewStr("abcdefghijklmnopqrstuvwxyz")
	for range 6 {
		base = base.StrAppend(base)
	}
	x := NewStr("X")
	for b.Loop() {
		base.StrAppend(x)
	}
}
