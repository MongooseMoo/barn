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
	if !ctx.IsWizard() || ctx.Store.DirectTxn().IsWizard(ctx.Programmer) {
		t.Fatal("fixture published the flag, or the task transaction does not see its staged flag")
	}
	for _, check := range checks {
		if result := check.call(ctx, args); result.Error != types.E_NONE || result.Val.Type() != types.TYPE_LIST {
			t.Errorf("%s with wizard authority: %+v, want list", check.name, result)
		}
	}
}

func TestSetPropertyInfoUsesEffectiveProgrammerInWriterAndSnapshot(t *testing.T) {
	for _, direct := range []bool{false, true} {
		name := "snapshot"
		if direct {
			name = "direct writer"
		}
		t.Run(name, func(t *testing.T) {
			ctx, target, _, _ := newObjectAuthorityFixture(t, 0, 0)
			live := ctx.Store.DirectTxn()
			if ec := live.DefineProperty(target, "label", dbstore.NewProperty(types.NewInt(0), 2, dbstore.PropRead, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			ctx.Programmer = 3
			if direct {
				ctx.Programmer = 4
				ctx.StoreTxn = live
			} else {
				ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
				t.Cleanup(ctx.StoreTxn.Release)
				if ec := ctx.StoreTxn.SetObjectFlag(ctx.Programmer, dbstore.FlagWizard, true); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			args := []types.Value{types.NewObj(target), types.NewStr("label"),
				types.NewList([]types.Value{types.NewObj(3), types.NewStr("r")})}
			if got := admitTestBuiltin("set_property_info", ctx, args); got.IsError() {
				t.Fatalf("set_property_info: %v", got)
			}
			prop, ec := readTxn(ctx).FindProperty(target, "label")
			if ec != types.E_NONE || prop.Owner != 3 {
				t.Fatalf("property after change: %+v (%v)", prop, ec)
			}
		})
	}
}
