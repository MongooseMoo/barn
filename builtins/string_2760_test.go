package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestReverseBufferAnchor(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		hit     bool
	}{
		{"%\\`a", false}, {"%(%\\`a%)", true}, {"%\\`a%|c", true},
	} {
		got := builtinRmatch(newTestExecution(), []types.Value{types.NewStr("ab"), types.NewStr(tc.pattern)})
		if !got.IsNormal() || (got.Val.Len() != 0) != tc.hit {
			t.Errorf("%q: %+v", tc.pattern, got)
		}
	}
}
