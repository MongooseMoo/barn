package types

import (
	"runtime"
	"strings"
	"sync"
	"testing"
	"unsafe"
	"weak"
)

var inlineStringSink Value
var inlineCharacterCountSink int

func TestNewStrEscapingDoesNotAllocate(t *testing.T) {
	for _, text := range []string{"", "héllo\x00\xff"} {
		allocs := testing.AllocsPerRun(100, func() {
			inlineStringSink = NewStr(text)
		})
		if inlineStringSink.Str() != text || allocs != 0 {
			t.Errorf("NewStr(%q) = %q with %g allocations, want the same bytes and zero allocations", text, inlineStringSink.Str(), allocs)
		}
		if inlineStringSink.n != uint64(len(text)) ||
			(text == "" && inlineStringSink.ref != nil) ||
			(text != "" && inlineStringSink.ref != unsafe.Pointer(unsafe.StringData(text))) {
			t.Errorf("NewStr(%q) did not store the byte length and backing pointer inline", text)
		}
	}
}

func TestNewStrKeepsHeapSubstringAlive(t *testing.T) {
	const text = "猫\x00\xff"
	fromSubstring := func() Value {
		backing := strings.Repeat("x", 4096) + text + "suffix"
		return NewStr(backing[4096 : 4096+len(text)])
	}
	value := fromSubstring()
	runtime.GC()
	if value.Str() != text || value.Len() != len(text) || value.StrCharLen() != 3 ||
		!value.Truthy() || value.Type() != TYPE_STR || ValueBytes(value) != valueVarSize+len(text)+1 {
		t.Fatalf("substring changed contents or metadata: %v", value)
	}
	appended := NewStr("猫").StrAppend(NewStr("\x00\xff"))
	if !value.Equal(appended) || !value.Identical(appended) || !appended.Identical(value) {
		t.Fatal("ordinary and appended values with the same bytes compare differently")
	}
	escaped := NewStr("k~00")
	folded := NewStr("K").StrAppend(NewStr("\x00"))
	if !escaped.Equal(folded) || !folded.Equal(escaped) || escaped.Identical(folded) {
		t.Fatal("ordinary and appended values lost case folding or binary escape equality")
	}
}

func TestNewStrCharacterCountsForSharedPrefixes(t *testing.T) {
	text := strings.Repeat("猫", 2048)
	short := NewStr(text[:300])
	long := NewStr(text[:300+3*256])
	var workers sync.WaitGroup
	for range 16 {
		workers.Go(func() {
			for range 100 {
				if a, b := short.StrCharLen(), long.StrCharLen(); a != 100 || b != 356 {
					t.Errorf("shared prefix counts = %d, %d, want 100, 356", a, b)
					return
				}
			}
		})
	}
	workers.Wait()
}

func TestNewStrCharacterCountDoesNotRetainBacking(t *testing.T) {
	populate := func() weak.Pointer[byte] {
		text := strings.Repeat("猫", 1024)
		value := NewStr(text[3:])
		if count := value.StrCharLen(); count != 1023 {
			t.Fatalf("substring count = %d, want 1023", count)
		}
		return weak.Make(unsafe.StringData(text))
	}
	backing := populate()
	runtime.GC()
	if backing.Value() != nil {
		t.Fatal("character count retained the substring's backing allocation")
	}
}

func BenchmarkNewStrEscaping(b *testing.B) {
	text := strings.Clone("héllo\x00\xff")
	b.ReportAllocs()
	for b.Loop() {
		inlineStringSink = NewStr(text)
	}
}

func BenchmarkNewStrRepeatedCharacterCount(b *testing.B) {
	for _, text := range []struct{ name, value string }{
		{"short", "héllo"},
		{"longASCII", strings.Repeat("a", 4096)},
		{"longUTF8", strings.Repeat("猫", 1365)},
	} {
		b.Run(text.name, func(b *testing.B) {
			value := NewStr(text.value)
			inlineCharacterCountSink = value.StrCharLen()
			b.ReportAllocs()
			for b.Loop() {
				inlineCharacterCountSink = value.StrCharLen()
			}
		})
	}
}

func BenchmarkNewStrAlternatingCharacterCount(b *testing.B) {
	text := strings.Repeat("猫", 2048)
	values := [2]Value{NewStr(text[:3072]), NewStr(text[:3072+3*256])}
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		inlineCharacterCountSink = values[i].StrCharLen()
		i ^= 1
	}
}
