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
	if again := base.StrAppend(NewStr("X")); again.strRep() != first.strRep() {
		t.Fatal("identical branch did not reuse its published window")
	}
	// Concurrent writers can reserve the same end, but must never
	// observe bytes between another writer's reservation and its copy.
	results := make(chan string, 32)
	for i := range 32 {
		go func() {
			s := string(rune('A' + i))
			v := first.StrAppend(NewStr(s))
			if v.Str() != prefix+"X"+s {
				results <- s
			} else {
				results <- ""
			}
		}()
	}
	for range 32 {
		if s := <-results; s != "" {
			t.Errorf("wrong branch for %q", s)
		}
	}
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
