package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSnapshotSharesClearMetadataAndOwnsStoredSlots(t *testing.T) {
	s := NewStore()
	obj := NewObject(0, 0)
	pool := newPropSharePool()
	if err := s.Add(NewObject(1, 0)); err != nil {
		t.Fatal(err)
	}
	mustDefine(t, s.DirectTxn(), 1, ":n", 0)
	waif := types.NewWaif(1, 0).SetProperty("n", types.NewInt(17))
	obj.properties = pool.tableFromLayout(pool.Layout([]string{"Inherited", "Local", "Removed"}), loadedSlots([]Property{
		placeholder(7, PropRead|PropChown),
		NewProperty(waif, 0, PropRead, false, true),
		placeholder(7, PropRead),
	}))
	obj.properties.remove("removed")
	obj.properties.put("extra", NewProperty(types.NewInt(47), 2, PropWrite, false, true))
	if err := s.Add(obj); err != nil {
		t.Fatal(err)
	}

	snapshot, rewrite := s.SnapshotWithRoots([]types.Value{waif})
	saved := snapshot.Objects[0]
	if saved.properties.s.base != obj.properties.s.base || saved.properties.privateCount() != 2 {
		t.Fatal("checkpoint expanded the compact property table")
	}
	if inherited, ok := saved.Property("Inherited"); !ok || !inherited.Clear || inherited.Owner != 7 || inherited.Perms != PropRead|PropChown {
		t.Fatalf("checkpoint clear slot = %+v, present %v", inherited, ok)
	}
	if _, ok := saved.Property("Removed"); ok {
		t.Fatal("checkpoint kept a removed base slot")
	}
	if ec := s.DirectTxn().SetWaifProperty(waif, "n", types.NewInt(18)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := s.DirectTxn().SetPropertyValue(0, "Local", types.NewInt(27)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	local, ok := saved.Property("LOCAL")
	if !ok || local.Clear || !local.Defined || local.Value != rewrite.Rewrite(waif) {
		t.Fatalf("checkpoint local slot = %+v, present %v", local, ok)
	}
	if n, ok := local.Value.GetProperty("n"); !ok || n != types.NewInt(17) {
		t.Fatalf("frozen WAIF value = %v, present %v", n, ok)
	}
	saved.SetProperty("Extra", NewProperty(types.NewInt(48), 2, PropWrite, false, true))
	if extra, ec := s.DirectTxn().PropertyValue(0, "Extra"); ec != types.E_NONE || extra != types.NewInt(47) {
		t.Fatalf("live extra slot = %v, error %v", extra, ec)
	}
}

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
