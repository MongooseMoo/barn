package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestRegisterFallback(t *testing.T) {
	// Exercise the translated form directly so this also checks that an
	// atomic repeat cannot be shortened to satisfy a later reference.
	re := compileMOORegisters(`((a)c|ab)(((?>c+))\k<4>|cc)`, false, false)
	if re == nil {
		t.Fatal("atomic group disabled register tracking")
	}
	loc, err := re.find("abcc", -1)
	if err != nil || len(loc) < 10 || loc[4] != 0 || loc[5] != 1 || loc[8] != 2 || loc[9] != 4 {
		t.Fatalf("fallback after greedy repeat: %v, %v", loc, err)
	}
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
