package engine

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast's bf_recycle runs db_fixup_owners (objects.cc, SAFE_RECYCLE), so every
// object, verb and property slot the recycled object owned is owned by #-1
// afterwards, inside the recycling task and once it commits. Issue #2409: a
// recycled programmer kept control of the objects it owned (recycle(#0) after
// recycle(#3) succeeded instead of raising E_PERM).
func TestRecycleResetsOwnedReferencesToNothing(t *testing.T) {
	const check = `return {x.owner, property_info(x, "pp")[1], property_info(y, "pp")[1], property_info(x, "cc")[1], y.owner, verbs ? verb_info(x, "vv")[1] | #-1};`
	for _, tc := range []struct {
		name, setup, recycle string
		verbs                bool
	}{
		{
			name:    "committed references",
			setup:   `p = create(#1); x = create(#1); x.owner = p; add_property(x, "pp", 1, {p, "r"}); add_property(#1, "cc", 2, {p, "rc"}); y = create(x); #0.p = p; #0.x = x; #0.y = y;`,
			recycle: `p = #0.p; x = #0.x; y = #0.y; recycle(p);`,
		},
		{
			name:    "references made in the recycling task",
			recycle: `p = create(#1); x = create(#1); x.owner = p; add_property(x, "pp", 1, {p, "r"}); add_property(#1, "cc", 2, {p, "rc"}); y = create(x); #0.x = x; #0.y = y; recycle(p);`,
		},
		{
			name:    "a verb owned by the recycled object",
			setup:   `p = create(#1); x = create(#1); x.owner = p; add_property(x, "pp", 1, {p, "r"}); add_property(#1, "cc", 2, {p, "rc"}); add_verb(x, {p, "rx", "vv"}, {"this", "none", "this"}); y = create(x); #0.p = p; #0.x = x; #0.y = y;`,
			recycle: `p = #0.p; x = #0.x; y = #0.y; recycle(p);`,
			verbs:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := protectedRedirectStore(t)
			for _, name := range []string{"p", "x", "y"} {
				if ec := store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(types.NewObj(types.ObjNothing), 2, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			verbs := "verbs = 0; "
			if tc.verbs {
				verbs = "verbs = 1; "
			}
			addVerb := func(name, body string) {
				t.Helper()
				if _, ec := store.AddVerb(0, dbstore.NewVerb([]string{name}, 2,
					dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
					dbstore.VerbArgs{This: "this", Prep: "none", That: "none"}, []string{body})); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			addVerb("setup_probe", tc.setup+"return 0;")
			addVerb("recycle_probe", verbs+tc.recycle+check)
			addVerb("after_probe", verbs+`x = #0.x; y = #0.y; `+check)
			rt := NewRuntime(store)
			defer rt.Stop()

			nothing := types.NewObj(types.ObjNothing)
			want := types.NewList([]types.Value{nothing, nothing, nothing, nothing, types.NewObj(2), nothing})
			for _, verb := range []string{"setup_probe", "recycle_probe", "after_probe"} {
				result, err := rt.RunServerVerbTask(0, verb, nil, 2)
				if err != nil || result.Flow != types.FlowReturn {
					t.Fatalf("%s: result=%+v error=%v", verb, result, err)
				}
				if verb != "setup_probe" && !result.Val.Equal(want) {
					t.Fatalf("%s returned %s, want %s", verb, result.Val, want)
				}
			}
		})
	}
}

// Owners recycled one after another in one task each leave #-1 behind, on
// objects of either kind that outlive them.
func TestRecycleResetsOwnersThatDieInOneTask(t *testing.T) {
	store := protectedRedirectStore(t)
	if _, ec := store.AddVerb(0, dbstore.NewVerb([]string{"probe"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "none"}, []string{
			`p = create(#1); q = create(#1, p); r = create(#1, q); x = create(#1, r); a = create(#1, r, 1);`,
			`add_property(x, "pp", 1, {q, "r"}); add_verb(x, {p, "rx", "vv"}, {"this", "none", "this"});`,
			`recycle(p); one = {q.owner, verb_info(x, "vv")[1], property_info(x, "pp")[1] == q, x.owner == r, a.owner == r};`,
			`recycle(q); recycle(r);`,
			`return {one, property_info(x, "pp")[1], x.owner, a.owner};`,
		})); ec != types.E_NONE {
		t.Fatal(ec)
	}
	rt := NewRuntime(store)
	defer rt.Stop()
	result, err := rt.RunServerVerbTask(0, "probe", nil, 2)
	nothing, yes := types.NewObj(types.ObjNothing), types.NewInt(1)
	want := types.NewList([]types.Value{
		types.NewList([]types.Value{nothing, nothing, yes, yes, yes}), nothing, nothing, nothing,
	})
	if err != nil || result.Flow != types.FlowReturn || !result.Val.Equal(want) {
		t.Fatalf("result=%+v error=%v, want %s", result, err, want)
	}
}

// The collector resets ownership too, including between anonymous objects of
// the batch it is collecting.
func TestAnonymousCollectionResetsOwnersThatDieInOneBatch(t *testing.T) {
	store := protectedRedirectStore(t)
	tx := store.DirectTxn()
	var dead []types.Value
	for range 3 {
		id, ec := tx.CreateObject([]types.ObjID{1}, 2, true)
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
		dead = append(dead, types.NewAnon(id))
	}
	kept, ec := tx.CreateObject([]types.ObjID{1}, 2, true)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	for id, owner := range map[types.ObjID]types.ObjID{
		dead[1].ID(): dead[0].ID(),
		dead[0].ID(): dead[1].ID(),
		0:            dead[1].ID(),
		kept:         dead[2].ID(),
	} {
		if ec := tx.SetObjectOwner(id, owner); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	rt := NewRuntime(store)
	defer rt.Stop()
	ctx := task.NewContext()
	ctx.Player, ctx.Programmer, ctx.Store = 2, 2, store
	rt.recycleConfinedDead(ctx, dead)
	for _, value := range dead {
		if tx.Valid(value.ID()) {
			t.Fatalf("#%d survived collection", value.ID())
		}
	}
	for _, id := range []types.ObjID{0, kept} {
		if owner, ec := tx.ObjectOwner(id); ec != types.E_NONE || owner != types.ObjNothing {
			t.Fatalf("#%d is owned by #%d (%v), want #-1", id, owner, ec)
		}
	}
}
