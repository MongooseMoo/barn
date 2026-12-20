package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// objectReadBenchExecution mirrors the Test.db shapes the builtin bench corpus
// reads: #1 parents #0 and #2..#7, #3 is a player inside #2, #0 defines six
// properties, #8 defines property "p" and verb "foo", and #9 is #8's child.
func objectReadBenchExecution(b *testing.B) *Execution {
	b.Helper()
	store := dbstore.NewStore()
	for id := types.ObjID(0); id <= 9; id++ {
		addTxnObject(b, store, id, 3)
	}
	live := store.DirectTxn()
	if ec := live.SetObjectFlag(3, dbstore.FlagUser, true); ec != types.E_NONE {
		b.Fatal(ec)
	}
	for _, id := range []types.ObjID{0, 2, 3, 4, 5, 6, 7, 8} {
		if ec := store.ChangeParents(id, []types.ObjID{1}); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	if ec := store.ChangeParents(9, []types.ObjID{8}); ec != types.E_NONE {
		b.Fatal(ec)
	}
	if ec := live.MoveObject(3, 2, 0); ec != types.E_NONE {
		b.Fatal(ec)
	}
	for _, name := range []string{"nothing", "system", "object", "anonymous", "server_options", "waif"} {
		if ec := live.DefineProperty(0, name, dbstore.NewProperty(types.NewInt(0), 3, dbstore.PropRead, false, true)); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	if ec := live.DefineProperty(8, "p", dbstore.NewProperty(types.NewInt(1), 3, dbstore.PropRead|dbstore.PropChown, false, true)); ec != types.E_NONE {
		b.Fatal(ec)
	}
	verb := dbstore.NewVerb([]string{"foo"}, 3, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug, dbstore.VerbArgs{}, nil)
	if _, ec := store.AddVerb(8, verb); ec != types.E_NONE {
		b.Fatal(ec)
	}
	ctx := newTestExecution()
	ctx.Store = store
	ctx.Programmer = 3
	setProgrammerWizard(ctx.Context, true)
	// A task slice reads through a runtime snapshot, whose read sets start
	// in inline arrays.
	ctx.StoreTxn = store.BeginRuntimeSnapshot(false)
	b.Cleanup(ctx.StoreTxn.ReturnSliceSnapshot)
	return ctx
}

// BenchmarkObjectReadBuiltins times each object-reading builtin's body (not
// the shared call path) on the shapes of the builtin bench corpus.
func BenchmarkObjectReadBuiltins(b *testing.B) {
	obj := types.NewObj
	str := types.NewStr
	for _, tc := range []struct {
		name string
		fn   func(*Execution, []types.Value) types.Result
		args []types.Value
	}{
		{"properties", builtinProperties, []types.Value{obj(0)}},
		{"children", builtinChildren, []types.Value{obj(1)}},
		{"ancestors", builtinAncestors, []types.Value{obj(3)}},
		{"verbs", builtinVerbs, []types.Value{obj(8)}},
		{"descendants", builtinDescendants, []types.Value{obj(1)}},
		{"parents", builtinParents, []types.Value{obj(3)}},
		{"locations", builtinLocations, []types.Value{obj(3)}},
		{"isa", builtinIsa, []types.Value{obj(3), obj(1)}},
		{"respond_to", builtinRespondTo, []types.Value{obj(8), str("foo")}},
		{"property_info", builtinPropertyInfo, []types.Value{obj(8), str("p")}},
		{"verb_info", builtinVerbInfo, []types.Value{obj(8), str("foo")}},
		{"is_clear_property", builtinIsClearProperty, []types.Value{obj(9), str("p")}},
		{"is_player", builtinIsPlayer, []types.Value{obj(3)}},
		{"parent", builtinParent, []types.Value{obj(3)}},
		{"valid", builtinValid, []types.Value{obj(3)}},
		{"occupants", builtinOccupants, []types.Value{types.NewList([]types.Value{obj(3), obj(2)}), obj(1)}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			ctx := objectReadBenchExecution(b)
			if res := tc.fn(ctx, tc.args); res.IsError() {
				b.Fatalf("%s: %v", tc.name, res.Error)
			}
			b.ReportAllocs()
			for b.Loop() {
				tc.fn(ctx, tc.args)
			}
		})
	}
}
