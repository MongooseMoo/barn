package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestLastMoveMemoBuildsEachSecondAndSource(t *testing.T) {
	var st txnStagedWrites
	want := func(at int64, source types.ObjID) types.Value {
		return types.NewMap([][2]types.Value{
			{types.NewStr("time"), types.NewInt(at)},
			{types.NewStr("source"), types.NewObj(source)},
		})
	}
	cases := []struct {
		at     int64
		source types.ObjID
	}{{100, 2}, {100, types.ObjNothing}, {100, 2}, {101, 2}, {101, types.ObjNothing}, {100, 2}}
	for _, c := range cases {
		got := st.lastMove(c.at, c.source)
		if !got.Equal(want(c.at, c.source)) {
			t.Fatalf("lastMove(%d, #%d) = %v", c.at, c.source, got)
		}
	}
}
