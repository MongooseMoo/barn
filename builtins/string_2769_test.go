package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestStringIndexWholeValue(t *testing.T) {
	for _, s := range []string{"", "x", "Åz", "\xff"} {
		v := types.NewStr(s)
		for _, sensitive := range []bool{true, false} {
			if got := StringIndex(v, v, sensitive, 0); got != 1 {
				t.Errorf("%q at origin = %d", s, got)
			}
			if got := StringIndex(v, v, sensitive, 1); got != 0 {
				t.Errorf("%q with offset = %d", s, got)
			}
		}
	}
	if StringIndex(types.NewStr("ABC"), types.NewStr("abc"), false, 0) != 1 {
		t.Fatal("lost folded match")
	}
}

func BenchmarkStringIndexSelf(b *testing.B) {
	v := types.NewStr(strings.Repeat("abcdefghijklmnopqrstuvwxyz", 64))
	for b.Loop() {
		StringIndex(v, v, false, 0)
	}
}
