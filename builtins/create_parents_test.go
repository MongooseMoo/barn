package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestCreateParentChecks(t *testing.T) {
	zero, one := types.NewObj(0), types.NewObj(1)
	nothing := types.NewObj(types.ObjNothing)
	for _, tc := range []struct {
		name   string
		parent types.Value
		want   types.ErrorCode
	}{
		{"scalar", zero, types.E_NONE},
		{"singleton", types.NewList([]types.Value{zero}), types.E_NONE},
		{"none", nothing, types.E_NONE},
		{"empty", types.NewList(nil), types.E_NONE},
		{"invalid", types.NewList([]types.Value{nothing}), types.E_INVARG},
		{"repeat", types.NewList([]types.Value{zero, zero}), types.E_INVARG},
		{"duplicate definition", types.NewList([]types.Value{zero, one}), types.E_INVARG},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, s := verbMetadataTxnTestContext(t)
			ctx.StoreTxn.Release()
			addTxnObject(t, s, 1, 0)
			if ec := s.DirectTxn().DefineProperty(1, "Marker", dbstore.NewProperty(types.NewInt(1), 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			ctx.StoreTxn = s.BeginSnapshot(0)
			defer ctx.StoreTxn.Release()
			got := builtinCreate(ctx, []types.Value{tc.parent})
			if got.Error != tc.want || got.IsError() != (tc.want != types.E_NONE) {
				t.Fatalf("create = %+v, want %v", got, tc.want)
			}
		})
	}
}
