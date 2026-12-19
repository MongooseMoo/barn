package builtins

import (
	"strconv"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// BenchmarkObjectScanBuiltins times the builtins Toast answers by walking
// its object array, on a 20000-slot database where every fourth slot is
// recycled and every hundredth object is a player.
func BenchmarkObjectScanBuiltins(b *testing.B) {
	const slots = 20000
	store := dbstore.NewStore()
	for id := types.ObjID(0); id < slots; id++ {
		if id >= 8 && id%4 == 0 {
			store.AddRecycledSlot(id)
			continue
		}
		builder := dbstore.NewObjectBuilder(id)
		builder.SetLocation(types.ObjNothing)
		owner := types.ObjID(2)
		if id%10 == 1 {
			owner = 3
		}
		builder.SetOwner(owner)
		var flags dbstore.ObjectFlags
		switch {
		case id == 3:
			flags = dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser
			builder.SetName("Wizard")
		case id%100 == 1:
			flags = dbstore.FlagUser
			builder.SetName("Player " + strconv.Itoa(int(id)))
		default:
			builder.SetName("Generic Thing " + strconv.Itoa(int(id)))
		}
		builder.SetFlags(flags)
		if err := store.Add(builder.Build()); err != nil {
			b.Fatal(err)
		}
	}
	ctx := newTestExecution()
	ctx.Store = store
	ctx.Programmer = 3
	ctx.Player = 3
	ctx.StoreTxn = store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()

	for _, bench := range []struct {
		name string
		call func() types.Result
		want int
	}{
		{"players", func() types.Result { return builtinPlayers(ctx, nil) }, 201},
		{"locate_by_name", func() types.Result {
			return builtinLocateByName(ctx, []types.Value{types.NewStr("wizard")})
		}, 1},
		{"recycled_objects", func() types.Result { return builtinRecycledObjects(ctx, nil) }, slots/4 - 2},
		{"next_recycled_object", func() types.Result { return builtinNextRecycledObject(ctx, nil) }, -1},
		{"owned_objects", func() types.Result {
			return builtinOwnedObjects(ctx, []types.Value{types.NewObj(3)})
		}, slots / 10},
	} {
		b.Run(bench.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				res := bench.call()
				if res.IsError() {
					b.Fatalf("%s: %v", bench.name, res.Val)
				}
				if bench.want >= 0 && res.Val.Len() != bench.want {
					b.Fatalf("%s: %d results, want %d", bench.name, res.Val.Len(), bench.want)
				}
			}
		})
	}
}
