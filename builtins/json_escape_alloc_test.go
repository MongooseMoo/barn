package builtins

import (
	"strings"
	"testing"
)

func TestJSONEscapeAllocation(t *testing.T) {
	raw := []byte(strings.Repeat("field", 512) + `\t\n\u00ff`)
	want := strings.Repeat("field", 512) + "\t~0A~C3~BF"
	allocs := testing.AllocsPerRun(10, func() {
		if got, ok := decodeMOOJSONString(raw, len(want)); !ok || got != want {
			t.Fatalf("escaped string at quota: %q, %t", got, ok)
		}
	})
	t.Logf("escaped JSON string: %.0f allocations", allocs)
	if allocs > 1 {
		t.Fatal("expected a single output buffer for a size-preserving escape mix")
	}
	if _, ok := decodeMOOJSONString(raw, len(want)-1); ok {
		t.Fatal("accepted escaped string over quota")
	}
	if n := testing.AllocsPerRun(10, func() {
		if got, tabs, ok := decodeBinaryEscapes(want[:2560], false, 2560); !ok || got != want[:2560] || len(tabs) != 0 {
			t.Fatal("changed plain JSON text")
		}
	}); n != 0 {
		t.Fatalf("plain JSON text allocated %.0f times", n)
	}
}
