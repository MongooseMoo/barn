package types

import (
	"strconv"
	"strings"
	"testing"
)

// Keep the returned string alive beyond the call, as callers that store
// names or serialize values do.
var strReadSink string

func TestAppendedStringReadDoesNotAllocate(t *testing.T) {
	want := strings.Repeat("x", 1023) + "!"
	value := NewStr(want[:len(want)-1]).StrAppend(NewStr("!"))
	allocs := testing.AllocsPerRun(100, func() {
		strReadSink = value.Str()
	})
	if strReadSink != want || allocs != 0 {
		t.Fatalf("Str() returned %d bytes (match %t), %g allocations per read", len(strReadSink), strReadSink == want, allocs)
	}
}

func BenchmarkAppendedStringRead(b *testing.B) {
	for _, size := range []int{32, 1024, 16384} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			value := NewStr(strings.Repeat("x", size-1)).StrAppend(NewStr("!"))
			b.ReportAllocs()
			for b.Loop() {
				strReadSink = value.Str()
			}
		})
	}
}
