package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// chparents() gives the object a slot with the owner and permissions that this
// task gave the parent's property, and that the object's owner decides.
func TestChparentsCopiesPermissionsSetInTheTask(t *testing.T) {
	ctx, _, _ := coarseValidationContext(t)
	defer func() { ctx.StoreTxn.Release() }()
	ctx.Programmer = 0
	if ec := ctx.Store.DirectTxn().DefineProperty(0, "q", dbstore.NewProperty(types.NewInt(1), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	ctx.StoreTxn.Release()
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	owner, perms := types.ObjID(1), dbstore.PropRead
	if ec := ctx.StoreTxn.SetPropertyInfo(0, "q", &owner, &perms); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if result := builtinChparents(ctx, []types.Value{types.NewObj(2), types.NewList([]types.Value{types.NewObj(0)})}); result.IsError() {
		t.Fatalf("chparents = %v", result.Error)
	}
	prop, ec := ctx.StoreTxn.FindProperty(2, "q")
	if ec != types.E_NONE || prop.Owner != owner || prop.Perms != perms {
		t.Fatalf("#2.q = owner %v perms %v (%s), want owner %v perms %v", prop.Owner, prop.Perms, ec, owner, perms)
	}
}
