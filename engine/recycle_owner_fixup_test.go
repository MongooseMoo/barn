package engine

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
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
