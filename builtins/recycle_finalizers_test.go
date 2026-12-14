package builtins

import (
	"slices"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestRecycleReleasesOnlyStoredReferences(t *testing.T) {
	ctx, _ := verbMetadataTxnTestContext(t)
	tx := ctx.StoreTxn
	defer tx.Release()
	if ec := tx.SetPropertyValue(0, "marker", types.NewAnon(120)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	child, ec := tx.CreateObject([]types.ObjID{0}, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	own := types.NewWaif(0, 0)
	if ec := tx.DefineProperty(child, "own", dbstore.NewProperty(own, 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	var released []types.Value
	ctx.ReleaseFinalizable = func(v types.Value) { released = append(released, v) }
	req := RecycleLifecycleRequest{Object: types.NewObj(child), OldLocation: types.ObjNothing}
	if result := FinishRecycleLifecycle(ctx, req, types.Ok(types.NewInt(0))); result.IsError() {
		t.Fatalf("recycle: %+v", result)
	}
	if !slices.Equal(released, []types.Value{own}) {
		t.Fatalf("released %v, want only the child's WAIF", released)
	}
}
