package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestRegisterFallback(t *testing.T) {
	ctx := newTestExecution()
	reverse := builtinRmatch(ctx, []types.Value{types.NewStr("zab"), types.NewStr("%(%(a%)c%|ab%)")})
	if !reverse.IsNormal() || reverse.Val.Len() != 4 || reverse.Val.Get(1).Int() != 2 || reverse.Val.Get(3).Get(2).Get(1).Int() != 2 {
		t.Fatalf("rightmost capture: %v", reverse)
	}
	for _, tc := range []struct {
		subject, pattern   string
		start, end, second int64
	}{
		{"aabaab", "%(%(a%|b%)%2%|b%)*", 1, 6, 6},
		{"ab", "%(%(a%)c%|ab%)", 1, 2, 1},
		{"aba", "%(%(a%)c%|ab%)%2", 1, 3, 1},
		{"aba", "%<%(%(a%)c%|ab%)%2", 1, 3, 1},
		{"ab", "%(%(a%)c%|ab%)%>", 1, 2, 1},
		{"ab", "%(%(a%)c%|ab%)%2", 0, 0, 0},
	} {
		got := builtinMatch(ctx, []types.Value{types.NewStr(tc.subject), types.NewStr(tc.pattern)})
		if !got.IsNormal() {
			t.Fatal(got)
		}
		if tc.start == 0 {
			if got.Val.Len() != 0 {
				t.Errorf("unexpected match: %v", got.Val)
			}
			continue
		}
		m := got.Val
		if m.Len() != 4 || m.Get(1).Int() != tc.start || m.Get(2).Int() != tc.end || !m.Get(3).Get(2).Equal(types.NewList2(types.NewInt(tc.second), types.NewInt(tc.second))) {
			t.Errorf("%s: %v", tc.pattern, m)
		}
	}
}
