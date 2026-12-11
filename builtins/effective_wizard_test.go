package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestBuiltinAuthorityUsesEffectiveProgrammerTransaction(t *testing.T) {
	ctx, target, _, _ := newObjectAuthorityFixture(t, 0, 0)
	ctx.Programmer = 3
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	t.Cleanup(ctx.StoreTxn.Release)

	checks := []struct {
		name string
		call func(*Execution, []types.Value) types.Result
	}{
		{"properties", builtinProperties},
		{"verbs", builtinVerbs},
	}
	args := []types.Value{types.NewObj(target)}
	for _, check := range checks {
		if result := check.call(ctx, args); result.Error != types.E_PERM {
			t.Fatalf("%s with ordinary authority: %+v, want E_PERM", check.name, result)
		}
	}
	if ec := ctx.StoreTxn.SetObjectFlag(ctx.Programmer, dbstore.FlagWizard, true); ec != types.E_NONE {
		t.Fatalf("stage wizard flag: %v", ec)
	}
	if ctx.IsWizard || ctx.Store.DirectTxn().IsWizard(ctx.Programmer) {
		t.Fatal("fixture published the flag or changed the cached context")
	}
	for _, check := range checks {
		if result := check.call(ctx, args); result.Error != types.E_NONE || result.Val.Type() != types.TYPE_LIST {
			t.Errorf("%s with wizard authority: %+v, want list", check.name, result)
		}
	}
}
