package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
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
	g := jsonGenerator{buf: make([]byte, 0, 4096)}
	if n := testing.AllocsPerRun(10, func() {
		g.buf = g.buf[:0]
		if code := g.writeString(want[:2560]); code != types.E_NONE || len(g.buf) != 2562 {
			t.Fatal("changed plain JSON text")
		}
	}); n != 0 {
		t.Fatalf("plain JSON text allocated %.0f times", n)
	}
}
