package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSubstituteMarkerWidth(t *testing.T) {
	const high = 1 << 32
	ctx := newTestExecution()
	pair := func(a, b int64) types.Value { return types.NewList2(types.NewInt(a), types.NewInt(b)) }
	var groups [9]types.Value
	for i := range groups {
		groups[i] = pair(high, high-1)
	}
	groups[0] = pair(2-high, high+2)
	run := func() types.Result {
		m := types.NewList4(types.NewInt(high+1), types.NewInt(high+1), types.NewList9(groups), types.NewStr("ab"))
		return builtinSubstitute(ctx, []types.Value{types.NewStr("%0%1%2"), m})
	}
	if got := run(); !got.IsNormal() || got.Val.Str() != "ab" {
		t.Fatalf("markers: %+v", got)
	}
	groups[8] = pair(high+1, high+3)
	if got := run(); got.Error != types.E_INVARG {
		t.Fatalf("unchecked unused group: %+v", got)
	}
}
