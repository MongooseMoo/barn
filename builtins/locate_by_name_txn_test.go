package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestLocateByNameSeesStagedObjectChanges(t *testing.T) {
	for _, operation := range []string{"create", "rename", "recycle"} {
		t.Run(operation, func(t *testing.T) {
			ctx := newTestExecution()
			store := dbstore.NewStore()
			ctx.Store = store
			ctx.IsWizard = true
			addTxnObject(t, store, 0, 0, dbstore.FlagWizard)
			addTxnObject(t, store, 1, 0)
			if err := store.DirectTxn().SetObjectName(1, "Original"); err != types.E_NONE {
				t.Fatal(err)
			}
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer func() { ctx.StoreTxn.Release() }()
			boundaries := 0
			ctx.BeforeIrreversibleEffect = func(name string) bool {
				if name != "locate_by_name" {
					t.Errorf("boundary name = %q", name)
				}
				boundaries++
				return false
			}

			var want types.Value
			needle := types.NewStr("needle")
			switch operation {
			case "create":
				id, err := ctx.StoreTxn.CreateObject(nil, 0)
				if err != types.E_NONE {
					t.Fatal(err)
				}
				if err := ctx.StoreTxn.SetObjectName(id, "Needle"); err != types.E_NONE {
					t.Fatal(err)
				}
				want = types.NewList([]types.Value{types.NewObj(id)})
			case "rename":
				if err := ctx.StoreTxn.SetObjectName(1, "Needle"); err != types.E_NONE {
					t.Fatal(err)
				}
				want = types.NewList([]types.Value{types.NewObj(1)})
			case "recycle":
				handled, err := ctx.StoreTxn.RecycleObject(1)
				if !handled || err != types.E_NONE {
					t.Fatalf("stage recycle = %v, %v", handled, err)
				}
				needle = types.NewStr("original")
				want = types.NewList(nil)
			}

			got := builtinLocateByName(ctx, []types.Value{needle})
			if got.IsError() || !got.Val.Equal(want) {
				t.Errorf("locate_by_name = %+v, want %v", got, want)
			}
			if boundaries != 1 {
				t.Errorf("coarse boundary crossings = %d, want 1", boundaries)
			}
			if operation == "rename" {
				if name, err := store.DirectTxn().ObjectName(1); err != types.E_NONE || name != "Original" {
					t.Errorf("staged name was published by the scan: %q, %v", name, err)
				}
			}
		})
	}
}

func TestLocateByNameChecksPermissionBeforeCoarseBoundary(t *testing.T) {
	ctx, _, crossings := coarseValidationContext(t)
	defer func() { ctx.StoreTxn.Release() }()
	result := builtinLocateByName(ctx, []types.Value{types.NewStr("visible")})
	if !result.IsError() || result.Error != types.E_PERM {
		t.Fatalf("nonwizard locate_by_name = %+v, want E_PERM", result)
	}
	if *crossings != 0 || !ctx.StoreTxn.HasStagedTopology() {
		t.Fatal("denied name scan crossed the boundary or flushed a staged create")
	}
}
