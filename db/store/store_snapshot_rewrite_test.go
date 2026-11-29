package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestRewriteValueRemapsAnonymousRefsAndKeepsPlainValues(t *testing.T) {
	plan := &anonSerializationPlan{
		rewrite:     map[types.ObjID]types.ObjID{5: 100, 6: types.ObjNothing},
		waifRewrite: make(map[types.WaifIdentity]types.Value),
	}

	plain := types.NewMap([][2]types.Value{{types.NewStr("b"), types.NewInt(1)}, {types.NewStr("a"), types.NewList([]types.Value{types.NewObj(5)})}})
	if got, changed := plan.rewriteValue(plain); changed || !types.SameMapValue(got, plain) {
		t.Fatalf("plain map rewritten: changed=%v", changed)
	}
	plainList := types.NewList([]types.Value{types.NewObj(6), plain})
	if _, changed := plan.rewriteValue(plainList); changed {
		t.Fatal("plain list rewritten")
	}

	// Insertion order z, anon key, y must survive; the map with no anonymous
	// reference stays the same payload inside the rewritten list.
	source := types.NewMap([][2]types.Value{
		{types.NewStr("z"), types.NewInt(1)},
		{types.NewAnon(5), types.NewStr("key")},
		{types.NewStr("y"), types.NewList([]types.Value{types.NewAnon(6), types.NewAnon(8)})},
	})
	got, changed := plan.rewriteValue(types.NewList([]types.Value{plain, source}))
	if !changed {
		t.Fatal("map with anonymous refs not rewritten")
	}
	if !types.SameMapValue(got.Get(1), plain) {
		t.Fatal("plain map inside a rewritten list was copied")
	}
	want := [][2]types.Value{
		{types.NewStr("z"), types.NewInt(1)},
		{types.NewAnon(100), types.NewStr("key")},
		{types.NewStr("y"), types.NewList([]types.Value{types.NewAnon(types.ObjNothing), types.NewAnon(8)})},
	}
	pairs := got.Get(2).PairsInInsertionOrder()
	if len(pairs) != len(want) {
		t.Fatalf("got %d pairs, want %d", len(pairs), len(want))
	}
	for i := range want {
		if pairs[i][0].String() != want[i][0].String() || pairs[i][1].String() != want[i][1].String() {
			t.Fatalf("pair %d = %v, want %v", i, pairs[i], want[i])
		}
	}
	if value, ok := source.MapGet(types.NewAnon(5)); !ok || value.String() != `"key"` {
		t.Fatal("rewrite changed the source map")
	}
}
