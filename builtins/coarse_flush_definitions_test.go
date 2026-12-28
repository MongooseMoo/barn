package builtins

import (
	"runtime"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestRecreateRechecksParentAuthority(t *testing.T) {
	ctx, store := verbMetadataTxnTestContext(t)
	addTxnObject(t, store, 1, 1)
	addTxnObject(t, store, 2, 0, dbstore.FlagFertile)
	store.AddRecycledSlot(3)
	ctx.StoreTxn.Release()
	ctx.StoreTxn = store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()
	ctx.Programmer = 1
	if result := builtinRecreate(ctx, []types.Value{types.NewObj(3), types.NewObj(2)}); result.IsError() {
		t.Fatal(result)
	}
	if ec := store.DirectTxn().SetObjectFlag(2, dbstore.FlagFertile, false); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := ctx.StoreTxn.Commit(); ec == types.E_NONE || !ctx.StoreTxn.ValidationFailed() || store.DirectTxn().Valid(3) {
		t.Fatalf("revoked parent accepted child: %v", ec)
	}
}

func TestRecreateAfterStagedRecycleProtectsWaifSlots(t *testing.T) {
	for _, tc := range []struct {
		name         string
		class, owner types.ObjID
	}{
		{"class", 1, 0},
		{"owner", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, store := verbMetadataTxnTestContext(t)
			ctx.RuntimeOptions.ProtectWaifSlots = true
			addTxnObject(t, store, 1, 0)
			ctx.StoreTxn.Release()
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer func() { ctx.StoreTxn.Release() }()
			if handled, ec := ctx.StoreTxn.RecycleObject(1); !handled || ec != types.E_NONE {
				t.Fatal(handled, ec)
			}
			w := types.NewWaif(tc.class, tc.owner)
			store.RegisterWaif(tc.class, w)
			result := builtinRecreate(ctx, []types.Value{types.NewObj(1)})
			runtime.KeepAlive(w)
			if result.Error != types.E_INVARG || store.DirectTxn().Valid(1) {
				t.Fatalf("recreate of protected slot: %+v", result)
			}
		})
	}
}

func TestRecreateAfterStagedRecycleMarksLiveMutationBeforeMove(t *testing.T) {
	ctx, store := verbMetadataTxnTestContext(t)
	ctx.RuntimeOptions.ProtectWaifSlots = true
	addTxnObject(t, store, 1, 0)
	ctx.StoreTxn.Release()
	ctx.StoreTxn = store.BeginSnapshot(0)
	defer func() { ctx.StoreTxn.Release() }()
	if handled, ec := ctx.StoreTxn.RecycleObject(1); !handled || ec != types.E_NONE {
		t.Fatal(handled, ec)
	}

	obj, destination := types.NewObj(1), types.NewObj(0)
	if result := builtinRecreate(ctx, []types.Value{obj}); result.IsError() {
		t.Fatalf("recreate: %+v", result)
	}
	if !ctx.LiveStoreMutated {
		t.Error("recreate did not mark the task live-mutated")
	}
	if _, errCode := ApplyMoveLifecycle(ctx, obj, destination, 0); errCode != types.E_NONE {
		t.Fatalf("move: %s", errCode)
	}
	if location, errCode := store.DirectTxn().Location(obj.ID()); errCode != types.E_NONE || location != destination.ID() {
		t.Errorf("live location before the next coarse builtin = #%d, %v; want %v, E_NONE", location, errCode, destination)
	}
	if result := builtinAddVerb(ctx, []types.Value{
		obj,
		types.NewList([]types.Value{destination, types.NewStr("rxd"), types.NewStr("probe")}),
		types.NewList([]types.Value{types.NewStr("none"), types.NewStr("none"), types.NewStr("none")}),
	}); result.IsError() {
		t.Fatalf("add_verb: %+v", result)
	}
}

// A coarse create reads its parent's slot names from the live store, so a
// property definition staged earlier in the task must reach the live store
// first, or the child is created without a slot for it.
func TestCoarseCreateSeesStagedPropertyDefinition(t *testing.T) {
	ctx, _ := verbMetadataTxnTestContext(t)

	parent := builtinCreate(ctx, []types.Value{types.NewObj(types.ObjNothing)})
	if parent.IsError() {
		t.Fatalf("create parent: %+v", parent)
	}
	// An anonymous create is coarse; the task is live-mutated after it.
	if anon := builtinCreate(ctx, []types.Value{types.NewObj(0), types.NewInt(1)}); anon.IsError() {
		t.Fatalf("create anonymous: %+v", anon)
	}
	if !ctx.LiveStoreMutated {
		t.Fatal("anonymous create did not take the coarse path")
	}
	if result := builtinAddProperty(ctx, []types.Value{
		parent.Val, types.NewStr("x"), types.NewInt(7),
		types.NewList([]types.Value{types.NewObj(0), types.NewStr("rw")}),
	}); result.IsError() {
		t.Fatalf("add_property: %+v", result)
	}
	child := builtinCreate(ctx, []types.Value{parent.Val})
	if child.IsError() {
		t.Fatalf("create child: %+v", child)
	}

	count := 0
	errCode := ctx.StoreTxn.VisitPropertyValues(child.Val.ID(), func(types.Value) { count++ })
	if errCode != types.E_NONE {
		t.Fatalf("VisitPropertyValues: %v", errCode)
	}
	if count != 1 {
		t.Fatalf("child has %d property slots, want 1 (the inherited x)", count)
	}
}
