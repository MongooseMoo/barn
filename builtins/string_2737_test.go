package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestGreedyReference(t *testing.T) {
	ctx := newTestExecution()
	for _, tc := range []struct {
		subject, pattern string
		start, end       int64
	}{
		{"aabaab", "%(a+%)%1", 0, 0},
		{"aabaab", "%([ab]+%)%1", 0, 0},
		{"abababab", "%(%(ab%)+%)%1", 0, 0},
		{"aaaa", "%(a*%)%1", 5, 4},
		{"aaaa", "%(a+%)a", 1, 4},
		{"aaaa", "%(a?%)%1", 1, 2},
	} {
		got := builtinMatch(ctx, []types.Value{types.NewStr(tc.subject), types.NewStr(tc.pattern)})
		if !got.IsNormal() {
			t.Fatal(got)
		}
		if tc.start == 0 {
			if got.Val.Len() != 0 {
				t.Errorf("%s shortened its capture: %v", tc.pattern, got.Val)
			}
		} else if got.Val.Len() != 4 || got.Val.Get(1).Int() != tc.start || got.Val.Get(2).Int() != tc.end {
			t.Errorf("%s: %v", tc.pattern, got.Val)
		}
	}
}
