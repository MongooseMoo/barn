package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func BenchmarkObjectHierarchyQueries(b *testing.B) {
	ctx := newTestExecution()
	store := dbstore.NewStore()
	ctx.Store = store
	addTxnObject(b, store, 1, 0)
	addTxnObject(b, store, 3, 0, dbstore.FlagUser)
	addTxnObject(b, store, 4, 0)
	addTxnObject(b, store, 5, 0)
	if err := store.ChangeParents(3, []types.ObjID{1}); err != types.E_NONE {
		b.Fatal(err)
	}
	for _, move := range [][2]types.ObjID{{4, 5}, {3, 4}} {
		if err := store.DirectTxn().MoveObject(move[0], move[1], 0); err != types.E_NONE {
			b.Fatal(err)
		}
	}
	ctx.StoreTxn = store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()
	parent := []types.Value{types.NewObj(1)}
	item := []types.Value{types.NewObj(3)}

	b.Run("is_player_pair", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !builtinIsPlayer(ctx, item).Val.Truthy() || builtinIsPlayer(ctx, parent).Val.Truthy() {
				b.Fatal("unexpected player flags")
			}
		}
	})
	b.Run("parents_and_children", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if builtinParents(ctx, item).Val.Len() != 1 || builtinChildren(ctx, parent).Val.Len() != 1 {
				b.Fatal("unexpected immediate hierarchy")
			}
		}
	})
	b.Run("locations_two_hops", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if builtinLocations(ctx, item).Val.Len() != 2 {
				b.Fatal("unexpected location chain")
			}
		}
	})
}
